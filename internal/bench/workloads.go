package bench

import (
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"strings"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/parser"
	"github.com/magnobit/quell/simulate"
)

type workload struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Kind   string `json:"kind"`
	Qubits int    `json:"qubits"`
	Shots  int    `json:"shots"`
}

func catSource(n int) string {
	var src strings.Builder
	src.WriteString("H 0\n")
	for q := 1; q < n; q++ {
		fmt.Fprintf(&src, "CNOT 0 %d\n", q)
	}
	return src.String()
}

func workloads() []workload {
	jobs := []workload{{"bell_2", catSource(2), "cat", 2, 200}}
	for _, n := range []int{4, 8, 12} {
		jobs = append(jobs, workload{fmt.Sprintf("ghz_%d", n), catSource(n), "cat", n, 200})
		var qft, random, ansatz strings.Builder
		qft.WriteString("X 0\n")
		rng := rand.New(rand.NewSource(41))
		for q := n - 1; q >= 0; q-- {
			fmt.Fprintf(&qft, "H %d\n", q)
			for k := q - 1; k >= 0; k-- {
				theta := math.Pi / math.Pow(2, float64(q-k))
				fmt.Fprintf(&qft, "P %.17g %d\nCRZ %.17g %d %d\n", theta/2, k, theta, k, q)
			}
		}
		for q := 0; q < n/2; q++ {
			fmt.Fprintf(&qft, "SWAP %d %d\n", q, n-1-q)
		}
		for layer := 0; layer < 3; layer++ {
			for q := 0; q < n; q++ {
				fmt.Fprintf(&random, "RY %.17g %d\nRZ %.17g %d\n", rng.Float64()*6, q, rng.Float64()*6, q)
			}
			for q := 1; q < n; q++ {
				fmt.Fprintf(&random, "CNOT %d %d\n", q-1, q)
			}
		}
		ansatz.WriteString("observable energy = Z(0)\nRY 0.4 0\n")
		for q := 1; q < n; q++ {
			fmt.Fprintf(&ansatz, "H %d\nCNOT 0 %d\n", q, q)
		}
		jobs = append(jobs, workload{fmt.Sprintf("qft_%d", n), qft.String(), "state", n, 0},
			workload{fmt.Sprintf("random_%d", n), random.String(), "state", n, 0},
			workload{fmt.Sprintf("vqe_objective_%d", n), ansatz.String(), "energy", n, 0},
			workload{fmt.Sprintf("gradient_fd_%d", n), ansatz.String(), "gradient", n, 0})
	}
	for _, n := range []int{16, 20} {
		jobs = append(jobs, workload{fmt.Sprintf("ghz_%d", n), catSource(n), "cat", n, 200})
	}
	return jobs
}

type timing struct {
	Median     float64 `json:"median_ms"`
	Min        float64 `json:"min_ms"`
	Max        float64 `json:"max_ms"`
	Std        float64 `json:"std_ms"`
	Iterations int     `json:"iterations_per_sample"`
}

func measureQuell(job workload) Row {
	row := Row{SchemaVersion: SchemaV2, Workload: job.Name, Framework: "quell", FrameworkVersion: compile.BuildIdentity().PinnedCompiler(), Engine: "local-statevector", Device: "cpu", Shots: job.Shots, Qubits: job.Qubits, WarmupRuns: 1, MeasuredRuns: 5, Status: "measured", Correctness: "pass", Phases: map[string]timing{}}
	build := func(src string) (*parser.Circuit, *ir.Program, error) {
		c, err := parser.Parse(src)
		if err != nil {
			return nil, nil, err
		}
		p, _ := optimizer.Optimize(ir.Lower(c))
		return c, p, nil
	}
	c, p, err := build(job.Source)
	if err != nil {
		return fail(row, err)
	}
	rng := rand.New(rand.NewSource(1))
	evolve := func(p *ir.Program) (*simulate.StateVector, error) { return simulate.EvolveUnitary(p) }
	sv, err := evolve(p)
	if err != nil {
		return fail(row, err)
	}
	phases := []struct {
		name string
		run  func() error
	}{
		{"compile", func() error { _, _, err := build(job.Source); return err }},
		{"prepare", func() error { runtime.KeepAlive(simulate.New(job.Qubits)); return nil }},
		{"evolve", func() error { _, err := evolve(p); return err }},
	}
	// Evolution includes producing a fresh output state in both frameworks.
	output := func(c *parser.Circuit, sv *simulate.StateVector) error {
		switch job.Kind {
		case "cat":
			sv.Sample(job.Shots, rng)
		case "gradient", "energy":
			_, err := simulate.ExpectationFromState(sv, c, "energy")
			return err
		}
		return nil
	}
	if job.Kind == "cat" {
		phases = append(phases, struct {
			name string
			run  func() error
		}{"sample", func() error { return output(c, sv) }})
	}
	if job.Kind == "energy" || job.Kind == "gradient" {
		phases = append(phases, struct {
			name string
			run  func() error
		}{"observable", func() error { return output(c, sv) }})
	}
	end := func() error {
		c, p, err := build(job.Source)
		if err != nil {
			return err
		}
		sv, err := evolve(p)
		if err != nil {
			return err
		}
		return output(c, sv)
	}
	value := func(src string) (float64, error) {
		c, p, err := build(src)
		if err != nil {
			return 0, err
		}
		sv, err := evolve(p)
		if err != nil {
			return 0, err
		}
		return simulate.ExpectationFromState(sv, c, "energy")
	}
	if job.Kind == "gradient" {
		gradient := func() (float64, error) {
			a, err := value(shiftSource(job.Source, 0.4+1e-5))
			if err != nil {
				return 0, err
			}
			b, err := value(shiftSource(job.Source, 0.4-1e-5))
			return (a - b) / 2e-5, err
		}
		end = func() error { _, err := gradient(); return err }
		got, err := gradient()
		if err != nil {
			return fail(row, err)
		}
		row.Evaluations = 2
		row.checkNumber(got, -math.Sin(0.4), 1e-7)
	} else {
		switch job.Kind {
		case "cat":
			counts := sv.Sample(job.Shots, rand.New(rand.NewSource(1)))
			if counts[strings.Repeat("0", job.Qubits)]+counts[strings.Repeat("1", job.Qubits)] != job.Shots {
				row.Correctness = "fail"
			}
		case "state":
			amps := sv.Amplitudes()
			row.State = make([][2]float64, len(amps))
			norm := 0.0
			for i, a := range amps {
				row.State[i] = [2]float64{real(a), imag(a)}
				norm += real(a)*real(a) + imag(a)*imag(a)
			}
			if math.Abs(norm-1) > 1e-8 {
				row.Correctness = "fail"
			}
		case "energy":
			got, err := simulate.ExpectationFromState(sv, c, "energy")
			if err != nil {
				return fail(row, err)
			}
			row.checkNumber(got, math.Cos(0.4), 1e-8)
		}
	}
	phases = append(phases, struct {
		name string
		run  func() error
	}{"end_to_end", end})
	for _, phase := range phases {
		med, lo, hi, std, n, err := timeIt(phase.run)
		if err != nil {
			return fail(row, err)
		}
		row.Phases[phase.name] = timing{med, lo, hi, std, n}
	}
	t := row.Phases["end_to_end"]
	row.ExecuteMedianMS, row.ExecuteMinMS, row.ExecuteMaxMS, row.ExecuteStdMS, row.IterationsPerSample = t.Median, t.Min, t.Max, t.Std, t.Iterations
	row.CompileMS = row.Phases["compile"].Median
	row.InitMedianMS = row.Phases["prepare"].Median
	row.SampleMedianMS = row.Phases["sample"].Median
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if err := end(); err != nil {
		return fail(row, err)
	}
	runtime.ReadMemStats(&after)
	row.AllocatedBytes = int64(after.TotalAlloc - before.TotalAlloc)
	return row
}

func shiftSource(src string, angle float64) string {
	return strings.Replace(src, "RY 0.4 0", fmt.Sprintf("RY %.17g 0", angle), 1)
}

func (r *Row) checkNumber(got, want, tol float64) {
	r.Detail = fmt.Sprintf("observed %.10g; expected %.10g", got, want)
	if math.IsNaN(got) || math.Abs(got-want) > tol {
		r.Correctness = "fail"
	}
}

func stateInfidelity(a, b [][2]float64) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 1
	}
	var re, im float64
	for i, x := range a {
		y := b[i]
		re += x[0]*y[0] + x[1]*y[1]
		im += x[0]*y[1] - x[1]*y[0]
	}
	return math.Max(0, 1-re*re-im*im)
}
