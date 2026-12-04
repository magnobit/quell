package qec

import (
	"context"
	"fmt"
	"github.com/magnobit/quell/assurance"
	"github.com/magnobit/quell/compile"
	"math"
)

type AssuranceRequest struct {
	Schema              string           `json:"schema"`
	Sweep               SweepRequest     `json:"sweep"`
	Resources           *ResourceRequest `json:"resources,omitempty"`
	PreparationEvidence bool             `json:"preparation_evidence"`
}
type AssuranceArtifact struct {
	Schema       string                      `json:"schema"`
	Status       string                      `json:"status"`
	Request      AssuranceRequest            `json:"request"`
	Compiler     string                      `json:"compiler"`
	Identity     assurance.ExecutionIdentity `json:"identity"`
	Sweep        SweepReport                 `json:"sweep"`
	Checks       []EvidenceCheck             `json:"checks"`
	Experiments  []Experiment                `json:"experiments"`
	Resources    *ResourceEstimate           `json:"resources,omitempty"`
	SemanticHash string                      `json:"semantic_hash"`
	Checksum     string                      `json:"checksum"`
}

func resourceAudit(ctx context.Context) ([]EvidenceCheck, error) {
	c := resourceHandFixture()
	r, e := EstimateResources(ctx, c)
	if e != nil {
		return nil, e
	}
	if r.Counts.Clifford != 3 || r.Counts.T != 2 || r.Counts.TDepth != 1 || r.Counts.CriticalPathOperations != 5 || r.Physical.TotalPhysicalQubits != 102 || r.SyndromeCycles != 28 || *r.DurationNS != 28000 || r.CriticalPathCycles != 18 || r.Magic.TotalWaitCycles != 15 || math.Abs(*r.Budget.ConditionalUnionEstimate-.000170) > 1e-15 {
		return nil, fmt.Errorf("independent 102-qubit/28-cycle hand fixture mismatch")
	}
	c.Factory.Count = 2
	r, e = EstimateResources(ctx, c)
	if e != nil {
		return nil, e
	}
	if r.Physical.TotalPhysicalQubits != 136 || r.SyndromeCycles != 23 {
		return nil, fmt.Errorf("two-factory supply hand fixture mismatch")
	}
	c = resourceHandFixture()
	c.Operations[3].DependsOn = []string{"t0"}
	r, e = EstimateResources(ctx, c)
	if e != nil || r.Counts.TDepth != 2 {
		return nil, fmt.Errorf("T dependency hand fixture mismatch")
	}
	return []EvidenceCheck{{"modeled-calculation-reference", "FT resource hand calculations", "TESTED", 3, "hypothetical 102 physical qubits/28 cycles/28000ns, 2T/T-depth1, .000170 conditional union; two factories136/23; explicit T edge depth2; no architecture feasibility or hardware guarantee"}}, nil
}

func assuranceSemantic(a AssuranceArtifact) (string, error) {
	outputs := []string{}
	for _, ex := range a.Experiments {
		// Normalize only observational metrics. Every semantic field, including
		// preparation evidence presence and explanatory claims, must recompute.
		ex.Checksum = ""
		ex.Result.ElapsedNS = 0
		ex.Result.ProcessAllocatedBytes = 0
		ex.Result.DecoderMetrics = nil
		ex.Result.Shots = append([]Shot(nil), ex.Result.Shots...)
		for i := range ex.Result.Shots {
			if ex.Result.Shots[i].Decoded != nil {
				d := *ex.Result.Shots[i].Decoded
				d.ElapsedNS = 0
				d.ProcessAllocatedBytes = 0
				ex.Result.Shots[i].Decoded = &d
			}
		}
		if ex.PhysicalPreparation != nil {
			physical := *ex.PhysicalPreparation
			physical.Checksum = ""
			physical.Execution.TimingsNS = nil
			physical.Execution.BackendPeakRSSBytes = 0
			ex.PhysicalPreparation = &physical
		}
		h, e := hash(ex)
		if e != nil {
			return "", e
		}
		outputs = append(outputs, h)
	}
	resource := ""
	if a.Resources != nil {
		resource = a.Resources.Checksum
	}
	return hash(struct {
		Schema, Status, Compiler string
		Request                  AssuranceRequest
		Identity                 assurance.ExecutionIdentity
		Sweep                    string
		Checks                   []EvidenceCheck
		Outputs                  []string
		Resource                 string
	}{a.Schema, a.Status, a.Compiler, a.Request, a.Identity, a.Sweep.Checksum, a.Checks, outputs, resource})
}
func Assure(ctx context.Context, req AssuranceRequest) (*AssuranceArtifact, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if req.Schema != "quell-qec-assurance-request-v1" {
		return nil, fmt.Errorf("versioned QEC assurance request required")
	}
	// Validate aggregate bounds before expensive fixed reference/preparation work.
	sweep, experiments, e := sweepCases(ctx, req.Sweep, true)
	if e != nil {
		return nil, e
	}
	checks, e := ReferenceAudit(ctx)
	if e != nil {
		return nil, e
	}
	resources, e := resourceAudit(ctx)
	if e != nil {
		return nil, e
	}
	checks = append(checks, resources...)
	a := &AssuranceArtifact{Schema: "quell-qec-assurance-v1", Status: sweep.Status, Request: req, Compiler: compile.BuildIdentity().PinnedCompiler(), Identity: sweep.Identity, Sweep: *sweep, Checks: checks, Experiments: experiments}
	if req.Resources != nil {
		a.Resources, e = EstimateResources(ctx, *req.Resources)
		if e != nil {
			return nil, e
		}
		a.Checks = append(a.Checks, EvidenceCheck{"modeled-estimate", "requested FT resource calculation", a.Resources.Status, 1, a.Resources.Budget.Status + ": " + a.Resources.Budget.Reason})
	}
	if req.PreparationEvidence {
		for i, ex := range experiments {
			ref, e := CheckPreparation(ctx, ex.Plan)
			if e != nil {
				return nil, e
			}
			detail := fmt.Sprintf("case%d max error %.17g; dense:%s; VerifyIR:%s; PerfAdvisor/ErrorBudget available only for eligible dense preparations; ideal preparation, not noisy QEC verification", i, ref.MaximumError, ref.DenseStatus, ref.PhysicalIdentity.Status)
			a.Checks = append(a.Checks, EvidenceCheck{"numerical-preparation", "encoded-state reference", string(ref.Status), 1, detail})
			diff, e := DifferentialPreparation(ctx, ex.Plan)
			if e != nil {
				return nil, e
			}
			a.Checks = append(a.Checks, EvidenceCheck{"numerical-preparation", "existing DifferentialLab", string(diff.Status), 1, fmt.Sprintf("case%d; ideal preparation only; existing <=8-qubit limit, not decoder or hardware comparison", i)})
			if ref.Status != assurance.Tested {
				a.Status = "NOT_ESTABLISHED"
			}
		}
	} else {
		a.Checks = append(a.Checks, EvidenceCheck{"numerical-preparation", "optional preparation evidence", "NOT_REQUESTED", 0, "enable preparation_evidence to run existing VerifyIR/tableau/dense/DifferentialLab/PerfAdvisor/ErrorBudget where supported"})
	}
	a.Checks = append(a.Checks, EvidenceCheck{"statistical", "seeded logical-failure sweeps", sweep.Status, len(sweep.Cases), "actual post-correction X/Z components with per-case nominal confidence intervals; exploratory, not simultaneous bands or threshold evidence"}, EvidenceCheck{"hardware-observation", "physical FT certification", "NOT_ESTABLISHED", 0, "no device execution/calibration, circuit-level FT procedure, GPU or hardware threshold claim"})
	a.SemanticHash, e = assuranceSemantic(*a)
	if e != nil {
		return nil, e
	}
	a.Checksum, e = hash(a)
	if e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	return a, nil
}
func ReplayAssurance(ctx context.Context, a AssuranceArtifact) (*AssuranceArtifact, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	saved := a.Checksum
	a.Checksum = ""
	h, e := hash(a)
	if e != nil || saved != h {
		return nil, fmt.Errorf("QEC assurance checksum mismatch")
	}
	if a.Schema != "quell-qec-assurance-v1" || len(a.Experiments) < 1 || len(a.Experiments) > 16 || len(a.Experiments) != len(a.Request.Sweep.Cases) || len(a.Checks) > 64 {
		return nil, fmt.Errorf("invalid/oversized QEC assurance evidence")
	}
	for _, ex := range a.Experiments {
		if _, e := Replay(ctx, ex); e != nil {
			return nil, e
		}
	}
	if a.Resources != nil {
		if _, e := ReplayResources(ctx, *a.Resources); e != nil {
			return nil, e
		}
	}
	if _, e := ReplaySweep(ctx, a.Sweep); e != nil {
		return nil, e
	}
	semantic, e := assuranceSemantic(a)
	if e != nil || semantic != a.SemanticHash {
		return nil, fmt.Errorf("assurance semantic evidence differs")
	}
	fresh, e := Assure(ctx, a.Request)
	if e != nil {
		return nil, e
	}
	if fresh.SemanticHash != a.SemanticHash {
		return nil, fmt.Errorf("QEC assurance recomputation differs")
	}
	return fresh, nil
}
