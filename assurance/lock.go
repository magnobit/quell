package assurance

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/magnobit/quell/internal/engine"
	"github.com/magnobit/quell/portable"
	"os"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
)

type Experiment struct {
	PythonEnvironment map[string]string  `json:"python_environment,omitempty"`
	Project           *ProjectIdentity   `json:"project,omitempty"`
	Schema            string             `json:"schema"`
	Source            string             `json:"source"`
	Plan              portable.Plan      `json:"plan"`
	Execution         portable.Execution `json:"execution"`
	Dependencies      []string           `json:"dependencies"`
	BinaryHash        string             `json:"binary_hash"`
	Precision         string             `json:"precision"`
	NoiseAssumption   string             `json:"noise_assumption"`
	ReplayContract    string             `json:"replay_contract"`
	Verification      Verification       `json:"verification"`
	OutputHash        string             `json:"output_hash"`
	Checksum          string             `json:"checksum"`
}

var binaryOnce sync.Once
var binaryDigest string
var binaryError error

// ExecutionIdentity is shared by independently versioned experiment artifacts.
// It provides unsigned integrity identity, not signing or authenticity.
type ExecutionIdentity struct {
	BinaryHash   string   `json:"binary_hash"`
	Dependencies []string `json:"dependencies"`
}

func CurrentExecutionIdentity() (ExecutionIdentity, error) {
	h, e := binaryHash()
	return ExecutionIdentity{h, dependencies()}, e
}

func binaryHash() (string, error) {
	binaryOnce.Do(func() {
		name, e := os.Executable()
		if e != nil {
			binaryError = e
			return
		}
		data, e := os.ReadFile(name)
		if e != nil {
			binaryError = e
			return
		}
		binaryDigest = fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	})
	return binaryDigest, binaryError
}
func dependencies() []string {
	out := []string{}
	if b, ok := debug.ReadBuildInfo(); ok {
		out = append(out, "go="+b.GoVersion, b.Main.Path+"@"+b.Main.Version)
		for _, m := range b.Deps {
			s := m.Path + "@" + m.Version + "#" + m.Sum
			if m.Replace != nil {
				s += "=>" + m.Replace.Path + "@" + m.Replace.Version + "#" + m.Replace.Sum
			}
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
func outputHash(e portable.Execution) (string, error) {
	// Optional empty outputs disappear under Execution's omitempty JSON tags.
	// Hash their canonical absent form so serialized locks replay identically.
	if len(e.Probabilities) == 0 {
		e.Probabilities = nil
	}
	if len(e.Expectations) == 0 {
		e.Expectations = nil
	}
	if len(e.ClassicalReadouts) == 0 {
		e.ClassicalReadouts = nil
	}
	if len(e.JointReadoutCounts) == 0 {
		e.JointReadoutCounts = nil
	}
	return digest(struct {
		Engine, Target, Version, Device string
		Seed                            int64
		Counts                          map[string]int
		Probabilities                   []float64
		Expectations                    map[string]float64
		Classical                       map[string]map[string]int
		Joint                           map[string]int
	}{e.ActualEngine, e.ActualTarget, e.BackendVersion, e.BackendDevice, e.Seed, e.Counts, e.Probabilities, e.Expectations, e.ClassicalReadouts, e.JointReadoutCounts})
}
func LockExperiment(ctx context.Context, source string, target portable.Target) (*Experiment, error) {
	// Bare imports are rejected by the compiler's source-string API; callers
	// with dependencies supply a closed snapshot to LockProject instead.
	if target.Seed == 0 {
		target.Seed = 42
	}
	plan, e := portable.Build(ctx, source, []portable.Target{target})
	if e != nil {
		return nil, e
	}
	run, e := portable.RunPlan(ctx, source, *plan, 0)
	if e != nil {
		return nil, e
	}
	binary, e := binaryHash()
	if e != nil {
		return nil, e
	}
	verification, e := verifyPlanTransformation(ctx, source, plan.Variants[0])
	if e != nil {
		return nil, e
	}
	out := &Experiment{Schema: "quell-experiment-lock-v1", Source: source, Plan: *plan, Execution: *run, Dependencies: dependencies(), BinaryHash: binary, Precision: "complex128/float64; external engine precision follows recorded adapter contract", NoiseAssumption: "source noise channels only; no physical calibration claim", ReplayContract: "same-binary deterministic simulation; physical repeatability not established", Verification: verification}
	if run.ActualEngine != "local-statevector" {
		out.Precision = "external/tableau arithmetic precision NOT_ESTABLISHED by this lock; see the recorded implementation and version"
	}
	if run.ActualEngine == "density-matrix" || run.ActualEngine == "tensor-network" || run.ActualEngine == "cudaq" {
		out.PythonEnvironment, e = engine.CPUEnvironment(ctx, run.ActualEngine)
		if e != nil {
			return nil, e
		}
	}
	out.OutputHash, e = outputHash(*run)
	if e != nil {
		return nil, e
	}
	out.Checksum, e = digest(out)
	return out, e
}

type ReplayReport struct {
	Status     Status `json:"status"`
	OutputHash string `json:"output_hash"`
	Detail     string `json:"detail"`
}

func ReplayExperiment(ctx context.Context, lock Experiment) (ReplayReport, error) {
	fail := ReplayReport{Status: Failed}
	if lock.Schema != "quell-experiment-lock-v1" {
		return fail, fmt.Errorf("unsupported lock schema")
	}
	expected := lock.Checksum
	lock.Checksum = ""
	sum, e := digest(lock)
	if e != nil || expected != sum {
		return fail, fmt.Errorf("experiment artifact checksum mismatch")
	}
	binary, e := binaryHash()
	if e != nil {
		return fail, e
	}
	deps, _ := digest(dependencies())
	locked, _ := digest(lock.Dependencies)
	if binary != lock.BinaryHash || deps != locked {
		return fail, fmt.Errorf("binary or dependency identity mismatch")
	}
	if lock.PythonEnvironment != nil {
		current, e := engine.CPUEnvironment(ctx, lock.Execution.ActualEngine)
		if e != nil {
			return fail, e
		}
		want, _ := digest(lock.PythonEnvironment)
		got, _ := digest(current)
		if want != got {
			return fail, fmt.Errorf("Python dependency environment mismatch")
		}
	}
	if lock.Project != nil {
		expanded, identity, e := expandProject(ctx, lock.Project.Snapshot)
		if e != nil {
			return fail, e
		}
		want, _ := digest(lock.Project)
		got, _ := digest(identity)
		if expanded != lock.Source || want != got {
			return fail, fmt.Errorf("project source/package closure identity mismatch")
		}
	}
	saved, e := outputHash(lock.Execution)
	if e != nil || saved != lock.OutputHash {
		return fail, fmt.Errorf("recorded output checksum mismatch")
	}
	if strings.Contains(lock.Execution.ActualEngine, "gpu") || lock.Execution.ActualEngine == "cuquantum" {
		return ReplayReport{Status: NotEstablished, Detail: "physical/GPU deterministic replay is not certified"}, nil
	}
	out, e := portable.RunPlan(ctx, lock.Source, lock.Plan, 0)
	if e != nil {
		return fail, e
	}
	hash, e := outputHash(*out)
	if e != nil {
		return fail, e
	}
	if hash != lock.OutputHash {
		return fail, fmt.Errorf("replay output differs")
	}
	return ReplayReport{Status: Tested, OutputHash: hash, Detail: "exact recorded outputs match; timings excluded; unkeyed integrity hash is not an authenticity signature"}, ctx.Err()
}
