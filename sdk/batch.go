package sdk

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"

	"github.com/magnobit/quell/internal/cudaq"
	"github.com/magnobit/quell/internal/parser"
)

// Batch limits keep one request bounded in memory and time.
const (
	MaxBatch        = 100_000
	MaxKernelPoints = 4_000
	MaxKernelQubits = 20
)

// BatchOptions configures ObserveBatch.
type BatchOptions struct {
	// Gradient also returns d<observable>/d(parameter) for every entry.
	Gradient bool
	// Method is the gradient rule, as for Gradient (empty means auto).
	Method string
	// Wrt limits the gradient to these parameters (default: all).
	Wrt []string
	// Workers bounds the parallelism (default: GOMAXPROCS).
	Workers int
	// Engine selects where the batch runs. Empty is Quell's own exact CPU
	// engine. "cudaq:<target>" runs it through CUDA-Q (targets: qpp-cpu,
	// nvidia, nvidia-fp64, nvidia-mgpu, tensornet); GPU targets need an
	// NVIDIA GPU and CUDA-Q installed, and never fall back. CUDA-Q gradients
	// use the parameter-shift rule (Method must be empty or parameter-shift).
	Engine string
}

// BatchTarget reports where a CUDA-Q batch ran.
type BatchTarget struct {
	Target  string
	Version string
	Device  any
}

// BatchResult holds ObserveBatch's output, indexed [entry][observable].
type BatchResult struct {
	Values    [][]float64
	Gradients [][]map[string]float64 // nil unless BatchOptions.Gradient
	CUDAQ     *BatchTarget           // set when Engine is cudaq:<target>
}

// ObserveBatch evaluates exact noiseless expectation values of several
// observables for many parameter sets, in parallel on the CPU. Each entry
// runs the circuit once for all observables. With Gradient set it also
// returns the Jacobian, which is what a machine-learning layer needs for
// its backward pass.
func (p *Program) ObserveBatch(ctx context.Context, observables []string, batch []map[string]float64, opt BatchOptions) (*BatchResult, error) {
	if len(observables) == 0 {
		return nil, fmt.Errorf("sdk: observe_batch needs at least one observable")
	}
	if len(batch) == 0 || len(batch) > MaxBatch {
		return nil, fmt.Errorf("sdk: observe_batch needs 1..%d parameter sets", MaxBatch)
	}
	if opt.Engine != "" {
		return p.observeBatchCUDAQ(ctx, observables, batch, opt)
	}
	m, err := p.analysisModel()
	if err != nil {
		return nil, err
	}
	res := &BatchResult{Values: make([][]float64, len(batch))}
	if opt.Gradient {
		res.Gradients = make([][]map[string]float64, len(batch))
	}
	err = parallel(ctx, len(batch), opt.Workers, func(i int) error {
		v, err := m.ExpectationsContext(ctx, observables, batch[i])
		if err != nil {
			return fmt.Errorf("sdk: entry %d: %w", i, err)
		}
		res.Values[i] = v
		if opt.Gradient {
			g := make([]map[string]float64, len(observables))
			for k, name := range observables {
				d, err := m.DifferentiateContext(ctx, opt.Method, name, batch[i], opt.Wrt, 1)
				if err != nil {
					return fmt.Errorf("sdk: entry %d: %w", i, err)
				}
				g[k] = d.Gradient
			}
			res.Gradients[i] = g
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func (p *Program) observeBatchCUDAQ(ctx context.Context, observables []string, batch []map[string]float64, opt BatchOptions) (*BatchResult, error) {
	target, ok := strings.CutPrefix(opt.Engine, "cudaq:")
	if !ok {
		return nil, fmt.Errorf("sdk: unknown batch engine %q (use cudaq:<target>)", opt.Engine)
	}
	if opt.Gradient && opt.Method != "" && opt.Method != "auto" && opt.Method != "parameter-shift" {
		return nil, fmt.Errorf("sdk: CUDA-Q batches compute gradients by parameter-shift only")
	}
	if opt.Gradient && len(opt.Wrt) > 0 {
		return nil, fmt.Errorf("sdk: CUDA-Q batches return gradients for all parameters; Wrt is not supported")
	}
	byName := map[string]parser.ObservableDecl{}
	for _, o := range p.circ.Observables {
		byName[o.Name] = o
	}
	var decls []parser.ObservableDecl
	for _, name := range observables {
		o, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("sdk: unknown observable %q", name)
		}
		decls = append(decls, o)
	}
	r, err := cudaq.ObserveBatch(ctx, p.prog, decls, batch, target, opt.Gradient)
	if err != nil {
		return nil, err
	}
	return &BatchResult{Values: r.Values, Gradients: r.Gradients, CUDAQ: &BatchTarget{Target: r.Target, Version: r.Version, Device: r.Device}}, nil
}

// Kernel returns the fidelity quantum kernel K[i][j] = |<psi(x_i)|psi(x_j)>|^2,
// where psi(x) is the program's noiseless state with parameters x bound
// (the feature map). ys == nil computes the symmetric Gram matrix of xs.
// Each state is simulated once.
func (p *Program) Kernel(ctx context.Context, xs, ys []map[string]float64) ([][]float64, error) {
	sym := ys == nil
	if sym {
		ys = xs
	}
	if len(xs) == 0 || len(ys) == 0 || len(xs) > MaxKernelPoints || len(ys) > MaxKernelPoints {
		return nil, fmt.Errorf("sdk: kernel needs 1..%d points on each side", MaxKernelPoints)
	}
	if p.NumQubits() > MaxKernelQubits {
		return nil, fmt.Errorf("sdk: kernel supports at most %d qubits", MaxKernelQubits)
	}
	m, err := p.analysisModel()
	if err != nil {
		return nil, err
	}
	states := func(pts []map[string]float64) ([][]complex128, error) {
		out := make([][]complex128, len(pts))
		err := parallel(ctx, len(pts), 0, func(i int) error {
			sv, err := m.StateContext(ctx, pts[i])
			if err != nil {
				return fmt.Errorf("sdk: point %d: %w", i, err)
			}
			out[i] = sv.Amplitudes()
			return nil
		})
		return out, err
	}
	a, err := states(xs)
	if err != nil {
		return nil, err
	}
	b := a
	if !sym {
		if b, err = states(ys); err != nil {
			return nil, err
		}
	}
	k := make([][]float64, len(a))
	for i := range k {
		k[i] = make([]float64, len(b))
	}
	err = parallel(ctx, len(a), 0, func(i int) error {
		j0 := 0
		if sym {
			j0 = i
		}
		for j := j0; j < len(b); j++ {
			var dot complex128
			for t, u := range a[i] {
				dot += complex(real(u), -imag(u)) * b[j][t]
			}
			f := real(dot)*real(dot) + imag(dot)*imag(dot)
			k[i][j] = f
			if sym {
				k[j][i] = f
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return k, nil
}

// parallel runs fn(0..n-1) on up to workers goroutines and returns the
// first error.
func parallel(ctx context.Context, n, workers int, fn func(int) error) error {
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	workers = min(workers, n)
	next := make(chan int)
	var mu sync.Mutex
	var first error
	failed := func() bool { mu.Lock(); defer mu.Unlock(); return first != nil }
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				if err := fn(i); err != nil {
					mu.Lock()
					if first == nil {
						first = err
					}
					mu.Unlock()
				}
			}
		}()
	}
	for i := 0; i < n; i++ {
		if ctx.Err() != nil || failed() {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}
