package bench

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
)

type Finding struct {
	Workload string `json:"workload"`
	Kind     string `json:"kind"`
	Detail   string `json:"detail"`
}

type Sentinel struct {
	Incomplete    bool      `json:"incomplete"`
	Compared      int       `json:"compared"`
	Schema        string    `json:"schema_version"`
	Baseline      string    `json:"baseline"`
	Candidate     string    `json:"candidate"`
	Comparability string    `json:"comparability"`
	Failed        bool      `json:"failed"`
	Findings      []Finding `json:"findings"`
}

func ReadReport(r io.Reader) (Report, error) {
	const limit = 4 << 20
	var report Report
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return report, err
	}
	if len(raw) > limit {
		return report, fmt.Errorf("benchmark artifact exceeds 4 MiB")
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return report, err
	}
	if report.Schema != SchemaV2 || report.Protocol == "" || len(report.Rows) == 0 || len(report.Rows) > 2000 {
		return report, fmt.Errorf("invalid or unsupported benchmark artifact")
	}
	return report, nil
}

type rowKey struct {
	workload, framework, engine, device string
	qubits, shots                       int
}

func indexReport(report Report) (map[rowKey]Row, error) {
	rows := make(map[rowKey]Row, len(report.Rows))
	for _, r := range report.Rows {
		key := rowKey{r.Workload, r.Framework, r.Engine, r.Device, r.Qubits, r.Shots}
		if _, ok := rows[key]; ok {
			return nil, fmt.Errorf("duplicate workload %s", r.Workload)
		}
		if r.Workload == "" || r.Framework == "" || r.ExecuteMedianMS < 0 || r.ExecuteStdMS < 0 || r.Qubits < 0 || r.Shots < 0 {
			return nil, fmt.Errorf("invalid benchmark row")
		}
		if math.IsNaN(r.ExecuteMedianMS) || math.IsInf(r.ExecuteMedianMS, 0) || math.IsNaN(r.ExecuteStdMS) || math.IsInf(r.ExecuteStdMS, 0) || (r.Objective != nil && (math.IsNaN(*r.Objective) || math.IsInf(*r.Objective, 0))) {
			return nil, fmt.Errorf("non-finite benchmark metric")
		}
		for _, phase := range r.Phases {
			if phase.Median < 0 || phase.Std < 0 || math.IsNaN(phase.Median) || math.IsInf(phase.Median, 0) || math.IsNaN(phase.Std) || math.IsInf(phase.Std, 0) {
				return nil, fmt.Errorf("invalid benchmark phase")
			}
		}
		switch r.Status {
		case "measured", "error", "skipped":
		default:
			return nil, fmt.Errorf("invalid status for %s", r.Workload)
		}
		rows[key] = r
	}
	return rows, nil
}

// CompareSentinel fails correctness regressions. Performance changes are
// warnings and require five samples and low relative variation on both sides.
func CompareSentinel(base, candidate Report, threshold float64) (Sentinel, error) {
	out := Sentinel{Schema: "quell-regression-v1", Baseline: base.Measured, Candidate: candidate.Measured, Comparability: "COMPARABLE", Findings: []Finding{}}
	if math.IsNaN(threshold) || math.IsInf(threshold, 0) || threshold <= 0 {
		return out, fmt.Errorf("threshold must be positive and finite")
	}
	if base.Schema != SchemaV2 || candidate.Schema != SchemaV2 || base.Protocol == "" || base.Protocol != candidate.Protocol ||
		base.Timing == "" || base.Timing != candidate.Timing || base.OS != candidate.OS || base.Arch != candidate.Arch ||
		base.CPUs != candidate.CPUs || base.Hardware == "" || base.Hardware != candidate.Hardware || base.Go != candidate.Go || base.Python != candidate.Python {
		return out, fmt.Errorf("incomparable benchmark protocol, host or runtime")
	}
	_, err := indexReport(base)
	if err != nil {
		return out, err
	}
	current, err := indexReport(candidate)
	if err != nil {
		return out, err
	}
	matches := 0
	for _, before := range base.Rows {
		key := rowKey{before.Workload, before.Framework, before.Engine, before.Device, before.Qubits, before.Shots}
		after, ok := current[key]
		if before.Status != "measured" || before.Correctness != "pass" {
			continue
		}
		if !ok || after.Status == "skipped" {
			out.Incomplete = true
			out.Findings = append(out.Findings, Finding{before.Workload, "coverage", "passing baseline workload is missing or skipped"})
			continue
		}
		matches++
		out.Compared++
		if after.Status != "measured" || after.Correctness != "pass" {
			out.Failed = true
			out.Findings = append(out.Findings, Finding{before.Workload, "correctness", "passing baseline workload failed"})
			continue
		}
		if before.SwapCount < after.SwapCount || before.Depth > 0 && after.Depth > before.Depth {
			out.Findings = append(out.Findings, Finding{before.Workload, "compiler-quality", "SWAP count or depth increased"})
		}
		if before.SourceHash != "" && before.SourceHash != after.SourceHash {
			return out, fmt.Errorf("incomparable workload source identity")
		}
		if before.BuildHash != "" && after.BuildHash != "" && before.BuildHash != after.BuildHash {
			out.Findings = append(out.Findings, Finding{before.Workload, "build-identity", "compiler executable identity changed"})
		}
		for _, metric := range []struct {
			name          string
			before, after uint64
		}{
			{"peak-rss", before.PeakRSSBytes, after.PeakRSSBytes},
			{"resource-estimate", before.ResourceEstimateBytes, after.ResourceEstimateBytes},
		} {
			if metric.before > 0 && float64(metric.after)/float64(metric.before)-1 > threshold {
				out.Findings = append(out.Findings, Finding{before.Workload, metric.name, fmt.Sprintf("increased %d to %d bytes", metric.before, metric.after)})
			}
		}
		if before.Objective != nil && after.Objective != nil && *after.Objective > *before.Objective+threshold {
			out.Findings = append(out.Findings, Finding{before.Workload, "convergence", "minimization objective worsened; objective conventions must match"})
		}
		if before.WarmupRuns != after.WarmupRuns || before.MeasuredRuns != after.MeasuredRuns || before.MeasuredRuns < 5 ||
			before.ExecuteMedianMS <= 0 || after.ExecuteMedianMS <= 0 ||
			before.Framework != "quell" && before.FrameworkVersion != after.FrameworkVersion {
			continue
		}
		for name, prior := range before.Phases {
			current, ok := after.Phases[name]
			if !ok || prior.Median <= 0 || current.Median <= 0 || prior.Iterations < 1 || current.Iterations < 1 {
				continue
			}
			delta := current.Median/prior.Median - 1
			if delta > threshold {
				kind := "phase-performance"
				if prior.Std/prior.Median > .2 || current.Std/current.Median > .2 {
					kind = "phase-unstable"
				}
				out.Findings = append(out.Findings, Finding{before.Workload, kind, fmt.Sprintf("%s median increased %.1f%%", name, delta*100)})
			}
		}
		delta := after.ExecuteMedianMS/before.ExecuteMedianMS - 1
		if delta < threshold {
			continue
		}
		kind := "performance"
		if before.ExecuteStdMS/before.ExecuteMedianMS > 0.2 || after.ExecuteStdMS/after.ExecuteMedianMS > 0.2 {
			kind = "unstable"
		}
		out.Findings = append(out.Findings, Finding{before.Workload, kind, fmt.Sprintf("median increased %.1f%% (%.6g to %.6g ms)", delta*100, before.ExecuteMedianMS, after.ExecuteMedianMS)})
	}
	if matches == 0 {
		return out, fmt.Errorf("no comparable passing baseline workloads")
	}
	return out, nil
}
