// Copyright 2026 Magnobit, Inc. All rights reserved.

package bench

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "embed"

	"github.com/magnobit/quell/compile"
	"github.com/magnobit/quell/internal/cudaq"
	"github.com/magnobit/quell/internal/ir"
	"github.com/magnobit/quell/internal/optimizer"
	"github.com/magnobit/quell/internal/topology"
	"github.com/magnobit/quell/simulate"
)

//go:embed qiskit_suite.py
var qiskitScript string

const SchemaV2 = "quell-benchmark-v2"

// Row is one measured, skipped, or failed workload.
// A skipped row has status "skipped" and does not carry a measured time.
type Row struct {
	SemanticHash          string            `json:"semantic_hash,omitempty"`
	RuntimeHash           string            `json:"runtime_hash,omitempty"`
	BuildHash             string            `json:"build_hash,omitempty"`
	SourceHash            string            `json:"source_hash,omitempty"`
	ResourceEstimateBytes uint64            `json:"resource_estimate_bytes,omitempty"`
	Objective             *float64          `json:"objective,omitempty"`
	PeakRSSBytes          uint64            `json:"peak_rss_bytes,omitempty"`
	SchemaVersion         string            `json:"schema_version"`
	Workload              string            `json:"workload"`
	Framework             string            `json:"framework"`
	FrameworkVersion      string            `json:"framework_version"`
	Engine                string            `json:"engine"`
	Device                string            `json:"device"`
	Shots                 int               `json:"shots,omitempty"`
	WarmupRuns            int               `json:"warmup_runs,omitempty"`
	MeasuredRuns          int               `json:"measured_runs,omitempty"`
	CompileMS             float64           `json:"compile_ms,omitempty"`
	InitMedianMS          float64           `json:"init_median_ms,omitempty"`
	SampleMedianMS        float64           `json:"sample_median_ms,omitempty"`
	IterationsPerSample   int               `json:"iterations_per_sample,omitempty"`
	ExecuteMedianMS       float64           `json:"execute_median_ms,omitempty"`
	ExecuteMinMS          float64           `json:"execute_min_ms,omitempty"`
	ExecuteMaxMS          float64           `json:"execute_max_ms,omitempty"`
	ExecuteStdMS          float64           `json:"execute_std_ms,omitempty"`
	AllocatedBytes        int64             `json:"allocated_bytes,omitempty"`
	Depth                 int               `json:"depth,omitempty"`
	SwapCount             int               `json:"swap_count,omitempty"`
	Correctness           string            `json:"correctness"`
	Status                string            `json:"status"`
	Detail                string            `json:"detail,omitempty"`
	Phases                map[string]timing `json:"phases,omitempty"`
	Qubits                int               `json:"qubits,omitempty"`
	Evaluations           int               `json:"evaluations,omitempty"`
	State                 [][2]float64      `json:"state,omitempty"`
	PythonPeakBytes       int64             `json:"python_peak_bytes,omitempty"`
}

// Report is the versioned artifact written by quell bench.
type Report struct {
	Protocol string       `json:"protocol,omitempty"`
	Prior    string       `json:"prior_measured_at,omitempty"`
	Changes  []Regression `json:"regressions,omitempty"`
	Schema   string       `json:"schema_version"`
	Python   string       `json:"python,omitempty"`
	Go       string       `json:"go"`
	OS       string       `json:"os"`
	Arch     string       `json:"arch"`
	CPUs     int          `json:"cpus"`
	Hardware string       `json:"hardware,omitempty"`
	Timing   string       `json:"timing_note"`
	GPU      string       `json:"cudaq_gpu"`
	Measured string       `json:"measured_at"`
	Rows     []Row        `json:"rows"`
}

type pyOut struct {
	Python      string `json:"python"`
	Qiskit      string `json:"qiskit"`
	ImportError string `json:"import_error"`
	Rows        []Row  `json:"rows"`
	Routing     *struct {
		Swaps  int    `json:"swaps"`
		Depth  int    `json:"depth"`
		Timing timing `json:"timing"`
		Error  string `json:"error"`
		Seed   int    `json:"seed"`
	} `json:"routing"`
}

// RunSuite measures the local suite and any competitor whose runner executes.
// The shared fixtures are passed to the Qiskit runner.
func RunSuite() Report { return runSuite(workloads()) }

func runSuite(jobs []workload) Report {
	rep := Report{
		Schema: SchemaV2, Protocol: "shared-fixtures-v2", Go: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH,
		CPUs: runtime.NumCPU(), Hardware: os.Getenv("PROCESSOR_IDENTIFIER"),
		Timing: "Both runners use 1 warmup and 5 wall-time samples, each with at least 8 calls and 5 ms (cap 200000 calls). Compilation includes each frontend, evolution includes a fresh state, end-to-end runs from source to the workload output without process startup. Memory counters are framework-specific.",
		GPU:    "not validated", Measured: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if cudaq.Probe().GPU {
		rep.GPU = "verified by NVIDIA Bell sampling probe"
	}
	for _, job := range jobs {
		rep.Rows = append(rep.Rows, measureQuell(job))
	}
	states := map[string][][2]float64{}
	for i := range rep.Rows {
		r := &rep.Rows[i]
		states[r.Workload] = r.State
		r.State = nil
	}
	rep.Rows = append(rep.Rows, quellRouting()...)
	rep.Rows = append(rep.Rows, competitor("cirq"), competitor("pennylane"), competitor("cudaq"))
	py := runQiskit(jobs)
	rep.Python = py.Python
	if py.ImportError != "" {
		rep.Rows = append(rep.Rows, Row{SchemaVersion: SchemaV2, Workload: "suite", Framework: "qiskit", Status: "skipped", Correctness: "not-run", Detail: "SKIPPED - " + py.ImportError})
		return rep
	}
	for _, row := range py.Rows {
		row.SchemaVersion = SchemaV2
		if row.Status == "measured" && len(states[row.Workload]) > 0 {
			err := stateInfidelity(states[row.Workload], row.State)
			row.Detail = "state infidelity vs Quell " + formatFloat(err)
			if math.IsNaN(err) || err > 1e-8 {
				row.Correctness = "fail"
			}
		}
		row.State = nil
		rep.Rows = append(rep.Rows, row)
	}
	if py.Routing != nil {
		if py.Routing.Error != "" {
			rep.Rows = append(rep.Rows, Row{SchemaVersion: SchemaV2, Workload: "route_line5", Framework: "qiskit", Engine: "sabre", Status: "error", Correctness: "not-run", Detail: py.Routing.Error})
		} else {
			rep.Rows = append(rep.Rows, Row{SchemaVersion: SchemaV2, Workload: "route_line5", Framework: "qiskit", FrameworkVersion: py.Qiskit, Engine: "sabre", Device: "line-5", SwapCount: py.Routing.Swaps, Depth: py.Routing.Depth, ExecuteMedianMS: py.Routing.Timing.Median, Phases: map[string]timing{"route": py.Routing.Timing}, Status: "measured", Correctness: "pass", Detail: "SabreSwap seed 1 on CX 0 3 then CX 0 1"})
		}
	}
	return rep
}

func quellRouting() []Row {
	m := topology.Linear(5)
	p := &ir.Program{NumQubits: 5, Ops: []ir.Op{
		{Kind: ir.OpCNOT, Qubits: []int{0, 3}},
		{Kind: ir.OpCNOT, Qubits: []int{0, 1}},
	}}
	var rows []Row
	for _, name := range []string{"shortest-path", "lookahead", "sabre"} {
		row := Row{SchemaVersion: SchemaV2, Workload: "route_line5", Framework: "quell", FrameworkVersion: compile.BuildIdentity().PinnedCompiler(), Engine: name, Device: "line-5", WarmupRuns: 1, MeasuredRuns: 5, Status: "measured", Correctness: "pass"}
		var out *ir.Program
		route := func() error {
			switch name {
			case "shortest-path":
				out, _ = optimizer.RouteShortestPath(p, m)
			case "lookahead":
				out, _ = optimizer.RouteLookahead(p, m)
			case "sabre":
				got, err := optimizer.RouteSABRE(p, m, 1)
				out = got.Program
				return err
			}
			return nil
		}
		med, lo, hi, std, n, err := timeIt(route)
		if err != nil {
			rows = append(rows, fail(row, err))
			continue
		}
		row.ExecuteMedianMS = med
		row.Phases = map[string]timing{"route": {med, lo, hi, std, n}}
		row.Depth = optimizer.DepthLayers(out)
		layout := []int{0, 1, 2, 3, 4}
		for _, op := range out.Ops {
			a, b := op.Qubits[0], op.Qubits[1]
			if !m.Connected(a, b) {
				row.Correctness = "fail"
			}
			if op.Kind == ir.OpSWAP {
				row.SwapCount++
				for q, phys := range layout {
					if phys == a {
						layout[q] = b
					} else if phys == b {
						layout[q] = a
					}
				}
			}
		}
		for basis := range 32 {
			state := simulate.New(5)
			for q := range 5 {
				if basis&(1<<q) != 0 {
					state.X(q)
				}
			}
			if err := state.ApplyUnitaryPrefix(out); err != nil {
				return append(rows, fail(row, err))
			}
			want := basis
			if basis&1 != 0 {
				want ^= (1 << 3) | (1 << 1)
			}
			physical := 0
			for q, phys := range layout {
				if want&(1<<q) != 0 {
					physical |= 1 << phys
				}
			}
			if state.Amplitudes()[physical] != 1 {
				row.Correctness = "fail"
			}
		}
		row.Detail = "all 32 basis inputs checked after undoing the final layout"
		rows = append(rows, row)
	}
	return rows
}

func competitor(name string) Row {
	detail := "SKIPPED - dependency unavailable"
	if name == "cudaq" {
		detail = "BLOCKED_EXTERNAL - CUDA-Q is not installed and GPU execution was not run"
	}
	row := Row{SchemaVersion: SchemaV2, Workload: "suite", Framework: name, Status: "skipped", Correctness: "not-run", Detail: detail}
	py, err := exec.LookPath("python")
	if err != nil {
		return row
	}
	if exec.Command(py, "-c", "import "+name).Run() != nil {
		return row
	}
	if name == "cudaq" {
		row.Detail = "SKIPPED - CUDA-Q imports; no CUDA-Q performance timings were collected"
		return row
	}
	row.Detail = "SKIPPED - import succeeded and this suite has no validated runner"
	return row
}

func runQiskit(jobs []workload) pyOut {
	var out pyOut
	py, err := exec.LookPath("python")
	if err != nil {
		out.ImportError = "python is not on PATH"
		return out
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, py, "-")
	input, err := json.Marshal(jobs)
	if err != nil {
		out.ImportError = err.Error()
		return out
	}
	cmd.Stdin = strings.NewReader(qiskitScript + "\nrun(" + strconv.Quote(string(input)) + ")\n")
	raw, err := cmd.Output()
	if err != nil {
		out.ImportError = err.Error()
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		out.ImportError = err.Error()
	}
	return out
}

type timedSample struct {
	per float64
	n   int
}

func timeIt(fn func() error) (median, lo, hi, std float64, iterations int, err error) {
	if err = fn(); err != nil {
		return 0, 0, 0, 0, 0, err
	}
	samples := make([]timedSample, 5)
	for i := range samples {
		n := 0
		start := time.Now()
		for {
			if err = fn(); err != nil {
				return 0, 0, 0, 0, 0, err
			}
			n++
			if n >= 8 && time.Since(start) >= 5*time.Millisecond {
				break
			}
			if n >= 200000 {
				break
			}
		}
		samples[i] = timedSample{per: ms(time.Since(start)) / float64(n), n: n}
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i].per < samples[j].per })
	mean := 0.0
	for _, v := range samples {
		mean += v.per
	}
	mean /= float64(len(samples))
	variance := 0.0
	for _, v := range samples {
		d := v.per - mean
		variance += d * d
	}
	variance /= float64(len(samples) - 1)
	mid := samples[2]
	return mid.per, samples[0].per, samples[4].per, math.Sqrt(variance), mid.n, nil
}

func fail(row Row, err error) Row {
	row.Status = "error"
	row.Correctness = "fail"
	row.Detail = err.Error()
	row.ExecuteMedianMS = 0
	return row
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func formatFloat(v float64) string {
	return strconv.FormatFloat(v, 'g', 6, 64)
}

// WriteArtifact stores the report. The UI reads this file through quell serve.
func WriteArtifact(dir string, rep Report) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "latest.json")
	var previous Report
	if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &previous) == nil && previous.Schema == SchemaV2 {
		if err := archive(dir, previous, raw); err != nil {
			return "", err
		}
		rep.compare(previous)
	}
	body, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	body = append(body, '\n')
	if err := archive(dir, rep, body); err != nil {
		return "", err
	}
	return path, os.WriteFile(path, body, 0o644)
}

type Regression struct {
	Workload   string  `json:"workload"`
	Framework  string  `json:"framework"`
	Engine     string  `json:"engine"`
	PreviousMS float64 `json:"previous_ms"`
	CurrentMS  float64 `json:"current_ms"`
}

func (r *Report) compare(prev Report) {
	if r.Protocol == "" || r.Protocol != prev.Protocol || r.Timing != prev.Timing || r.Hardware != prev.Hardware || r.OS != prev.OS || r.Arch != prev.Arch || r.CPUs != prev.CPUs || r.Go != prev.Go || r.Python != prev.Python {
		return
	}
	r.Prior = prev.Measured
	for _, cur := range r.Rows {
		if cur.Status != "measured" || cur.Correctness != "pass" || cur.ExecuteMedianMS <= 0 {
			continue
		}
		for _, old := range prev.Rows {
			if old.Framework == cur.Framework && old.Workload == cur.Workload && old.Engine == cur.Engine &&
				old.Device == cur.Device && old.Shots == cur.Shots && old.Qubits == cur.Qubits &&
				old.MeasuredRuns == cur.MeasuredRuns && old.WarmupRuns == cur.WarmupRuns && old.Status == "measured" &&
				old.Correctness == "pass" && old.ExecuteMedianMS > 0 && (cur.Framework == "quell" || cur.FrameworkVersion == old.FrameworkVersion) {
				r.Changes = append(r.Changes, Regression{cur.Workload, cur.Framework, cur.Engine, old.ExecuteMedianMS, cur.ExecuteMedianMS})
				break
			}
		}
	}
}

func archive(dir string, rep Report, body []byte) error {
	when, err := time.Parse(time.RFC3339Nano, rep.Measured)
	if err != nil {
		return nil
	}
	name := when.UTC().Format("20060102T150405.000000000Z") + ".json"
	return os.WriteFile(filepath.Join(dir, name), body, 0o644)
}

// History returns the newest twelve local report names.
func History(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var reports = []string{}
	for i := len(entries) - 1; i >= 0 && len(reports) < 12; i-- {
		e := entries[i]
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if _, err := time.Parse("20060102T150405.000000000Z.json", e.Name()); err == nil {
			reports = append(reports, e.Name())
		}
	}
	return reports, nil
}
