package qec

// Analytical resources are separate from executable logical/syndrome plans.
import (
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/magnobit/quell/assurance"
	"github.com/magnobit/quell/compile"
)

const ResourceSchema = "quell-ft-resource-request-v1"
const safeQuantity uint64 = 1<<53 - 1

type ResourceOperation struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Qubits    []int    `json:"qubits"`
	DependsOn []string `json:"depends_on,omitempty"`
}
type ResourceArchitecture struct {
	Model               string            `json:"model"` // algebraic-data-only-v1 or operational-patches-v1
	RoutingPatches      uint64            `json:"routing_patches"`
	StoragePatches      uint64            `json:"storage_patches"`
	ExtraPhysicalQubits uint64            `json:"extra_physical_qubits"`
	CycleNS             uint64            `json:"cycle_ns"`
	GateSteps           map[string]uint64 `json:"gate_steps"` // each step is d syndrome cycles
	Source              string            `json:"source"`
}
type ResourceErrorModel struct {
	Model         string   `json:"model"`
	PerPatchCycle *float64 `json:"per_patch_cycle,omitempty"`
	Source        string   `json:"source"`
	PhysicalError *float64 `json:"physical_error,omitempty"` // provenance only, never converted to logical error
}
type ResourceFactory struct {
	Protocol         string   `json:"protocol"`
	Count            uint64   `json:"count"`
	PatchesEach      uint64   `json:"patches_each"`
	CadenceCycles    uint64   `json:"cadence_cycles"`
	StartupCycles    *uint64  `json:"startup_cycles"`
	InputError       *float64 `json:"input_error"`
	OutputErrorBound *float64 `json:"output_error_bound,omitempty"`
	Source           string   `json:"source"`
}
type ResourceRequest struct {
	Schema        string               `json:"schema"`
	LogicalQubits int                  `json:"logical_qubits"`
	Operations    []ResourceOperation  `json:"operations"`
	Scheduling    string               `json:"scheduling"`
	TargetFailure float64              `json:"target_failure"`
	CodeFamily    string               `json:"code_family"`
	Distance      int                  `json:"distance"`
	Architecture  ResourceArchitecture `json:"architecture"`
	ErrorModel    *ResourceErrorModel  `json:"error_model,omitempty"`
	Factory       *ResourceFactory     `json:"factory,omitempty"`
}
type ResourceCounts struct {
	ByKind                 map[string]uint64 `json:"by_kind"`
	Clifford               uint64            `json:"clifford"`
	T                      uint64            `json:"t"`
	TDepth                 uint64            `json:"t_depth"`
	Measurements           uint64            `json:"measurements"`
	Resets                 uint64            `json:"resets"`
	CriticalPathOperations uint64            `json:"critical_path_operations"`
}
type ResourceScheduledOperation struct {
	ID                string   `json:"id"`
	Dependencies      []string `json:"dependencies"`
	StartCycle        uint64   `json:"start_cycle"`
	EndCycle          uint64   `json:"end_cycle"`
	DurationCycles    uint64   `json:"duration_cycles"`
	FactoryWaitCycles uint64   `json:"factory_wait_cycles"`
	ActivePatchCycles uint64   `json:"active_patch_cycles"`
}
type ResourcePhysical struct {
	DataPerPatch          uint64 `json:"data_per_patch"`
	AncillasPerPatch      uint64 `json:"ancillas_per_patch"`
	WorkloadPatches       uint64 `json:"workload_patches"`
	RoutingPatches        uint64 `json:"routing_patches"`
	StoragePatches        uint64 `json:"storage_patches"`
	FactoryPatches        uint64 `json:"factory_patches"`
	TotalPatches          uint64 `json:"total_patches"`
	DataQubits            uint64 `json:"data_qubits"`
	MeasurementAncillas   uint64 `json:"measurement_ancillas"`
	ExtraPhysicalQubits   uint64 `json:"extra_physical_qubits"`
	FactoryPhysicalQubits uint64 `json:"factory_physical_qubits"`
	TotalPhysicalQubits   uint64 `json:"total_physical_qubits"`
}
type ResourceMagic struct {
	Demand                  uint64   `json:"demand"`
	Supplied                uint64   `json:"supplied"`
	InputStates             uint64   `json:"input_states"`
	LeadingOrderOutputError *float64 `json:"leading_order_output_error,omitempty"`
	TotalWaitCycles         uint64   `json:"total_wait_cycles"`
	Status                  string   `json:"status"`
}
type ResourceBudget struct {
	Status                   string   `json:"status"`
	Reason                   string   `json:"reason"`
	ConditionalUnionEstimate *float64 `json:"conditional_union_estimate,omitempty"`
	PatchCycleOpportunities  uint64   `json:"patch_cycle_opportunities"`
}
type ResourceEstimate struct {
	Compiler           string                       `json:"compiler"`
	Language           string                       `json:"language"`
	PhysicalIR         string                       `json:"physical_ir"`
	FormulaReferences  []string                     `json:"formula_references"`
	Schema             string                       `json:"schema"`
	Status             string                       `json:"status"`
	Request            ResourceRequest              `json:"request"`
	Counts             ResourceCounts               `json:"counts"`
	Physical           *ResourcePhysical            `json:"physical,omitempty"`
	Schedule           []ResourceScheduledOperation `json:"schedule"`
	SyndromeCycles     uint64                       `json:"syndrome_cycles"`
	CriticalPathCycles uint64                       `json:"critical_path_cycles"`
	DurationNS         *uint64                      `json:"duration_ns,omitempty"`
	Magic              ResourceMagic                `json:"magic"`
	Budget             ResourceBudget               `json:"budget"`
	Assumptions        []string                     `json:"assumptions"`
	Identity           assurance.ExecutionIdentity  `json:"identity"`
	Checksum           string                       `json:"checksum"`
}

func quantityAdd(a, b uint64) (uint64, error) {
	if a > safeQuantity || b > safeQuantity-a {
		return 0, fmt.Errorf("resource quantity overflow/limit (maximum 2^53-1)")
	}
	return a + b, nil
}
func quantityMul(a, b uint64) (uint64, error) {
	if a > safeQuantity || b > safeQuantity || a != 0 && b > safeQuantity/a {
		return 0, fmt.Errorf("resource quantity overflow/limit (maximum 2^53-1)")
	}
	return a * b, nil
}
func resourceProbability(p float64) bool {
	return !math.IsNaN(p) && !math.IsInf(p, 0) && p >= 0 && p <= 1
}

// EstimateResources checks a bounded ordered DAG; wire-order edges are explicit
// in the output. Physical values are calculations conditional on user assumptions.
func EstimateResources(ctx context.Context, req ResourceRequest) (*ResourceEstimate, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if req.Schema != ResourceSchema || req.LogicalQubits < 1 || req.LogicalQubits > 128 || len(req.Operations) < 1 || len(req.Operations) > 2048 || req.Scheduling != "wire-order-list-v1" || req.CodeFamily != "rotated-surface" || !resourceProbability(req.TargetFailure) || req.TargetFailure <= 0 || req.TargetFailure >= 1 {
		return nil, fmt.Errorf("unsupported resource schema/workload: require 1..128 qubits, 1..2048 operations, rotated-surface, wire-order-list-v1, and target in (0,1)")
	}
	if req.Distance != 0 && (req.Distance < 3 || req.Distance > 99 || req.Distance%2 == 0) {
		return nil, fmt.Errorf("resource distance must be explicit odd 3..99, or 0 for NOT_ESTABLISHED selection")
	}
	a := req.Architecture
	if (a.Model != "operational-patches-v1" && a.Model != "algebraic-data-only-v1") || a.Source == "" || a.RoutingPatches > 1_000_000 || a.StoragePatches > 1_000_000 || a.ExtraPhysicalQubits > 1_000_000_000 {
		return nil, fmt.Errorf("unsupported architecture or unbounded/missing architecture assumptions")
	}
	if a.Model == "operational-patches-v1" && (a.CycleNS < 1 || a.CycleNS > 1_000_000_000) {
		return nil, fmt.Errorf("operational model requires cycle_ns in 1..1000000000")
	}
	if len(a.Source) > 4096 || len(a.GateSteps) > 13 {
		return nil, fmt.Errorf("architecture metadata exceeds bounds")
	}
	if a.Model == "algebraic-data-only-v1" && (a.CycleNS != 0 || len(a.GateSteps) != 0) {
		return nil, fmt.Errorf("algebraic data-only model has no syndrome timing; omit cycle_ns/gate_steps")
	}
	arities := map[string]int{"H": 1, "S": 1, "SDG": 1, "X": 1, "Y": 1, "Z": 1, "CX": 2, "CZ": 2, "SWAP": 2, "T": 1, "TDG": 1, "MEASURE": 1, "RESET": 1}
	for kind, steps := range a.GateSteps {
		if arities[kind] == 0 || steps < 1 || steps > 1_000_000 {
			return nil, fmt.Errorf("invalid gate_steps assumption %s", kind)
		}
	}
	if req.ErrorModel != nil {
		m := req.ErrorModel
		if m.Model != "assumed-per-patch-cycle-v1" || m.PerPatchCycle == nil || !resourceProbability(*m.PerPatchCycle) || m.Source == "" || len(m.Source) > 4096 || m.PhysicalError != nil && !resourceProbability(*m.PhysicalError) {
			return nil, fmt.Errorf("logical-error model requires an explicitly sourced assumed per-patch-cycle probability")
		}
	}
	f := req.Factory
	if f != nil {
		if a.Model != "operational-patches-v1" || f.Protocol != "15-to-1-leading-order-v1" || f.Count < 1 || f.Count > 64 || f.PatchesEach < 1 || f.PatchesEach > 1_000_000 || f.CadenceCycles < 1 || f.CadenceCycles > 1_000_000_000 || f.StartupCycles == nil || *f.StartupCycles > 1_000_000_000 || f.InputError == nil || !resourceProbability(*f.InputError) || *f.InputError > .01 || f.Source == "" || len(f.Source) > 4096 || f.OutputErrorBound != nil && (!resourceProbability(*f.OutputErrorBound) || *f.OutputErrorBound < 35*math.Pow(*f.InputError, 3)) {
			return nil, fmt.Errorf("unsupported factory assumptions: bounded 15-to-1 leading-order model, input<=.01, explicit cadence/footprint/source, and output bound >= leading term required")
		}
	}
	r := &ResourceEstimate{Compiler: compile.BuildIdentity().PinnedCompiler(), Language: compile.LanguageVersion, PhysicalIR: "quell-ir-v1", FormulaReferences: []string{"https://doi.org/10.22331/q-2019-03-05-128", "https://arxiv.org/abs/1905.06903"}, Schema: "quell-ft-resource-estimate-v1", Status: "MODEL_ESTIMATE", Request: req, Counts: ResourceCounts{ByKind: map[string]uint64{}}, Budget: ResourceBudget{Status: "NOT_ESTABLISHED", Reason: "no physical-to-logical calibration or validated distance recommendation; explicit assumed logical-error model required"}, Magic: ResourceMagic{Status: "not required"}, Assumptions: []string{
		"Analytical artifact, not executable fault-tolerant procedures; language " + compile.LanguageVersion + " and quell-ir-v1 unchanged.",
		"Counts/DAG accounting exact for input; physical quantities conditional on declared layout, timing and operation-step assumptions.",
		"Input-order list schedule with serial order on each wire plus explicit backward DAG edges; no routing optimization, classical feed-forward latency or congestion inferred.",
		"All allocated patches retained throughout makespan; operational d*d data and d*d-1 dedicated measurement ancillas per patch; not shared-single-ancilla simulation layout.",
		"Each declared gate step costs d syndrome cycles, including measurement/reset; these are user assumptions, not verified surgery procedures.",
		"No empirical error curve fitted from decoder trials. Error estimates are conditional union sums of user-assumed probabilities, not hardware guarantees.",
		"Empirical hardware evidence: NONE. TDG consumes one T state; any Clifford/feed-forward correction cost must be included in declared gate_steps, not inferred as an extra executable procedure.",
	}}
	ids := map[string]int{}
	last := make([]int, req.LogicalQubits)
	for i := range last {
		last[i] = -1
	}
	depth := make([]uint64, len(req.Operations))
	td := make([]uint64, len(req.Operations))
	baseEnd := make([]uint64, len(req.Operations))
	end := make([]uint64, len(req.Operations))
	free := []uint64{}
	if f != nil {
		free = make([]uint64, int(f.Count))
		for i := range free {
			free[i] = *f.StartupCycles
		}
		p := 35 * math.Pow(*f.InputError, 3)
		r.Magic.LeadingOrderOutputError = &p
		r.Magic.Status = "assumed accepted on-demand outputs; no rejection or stochastic yield simulated"
		r.Assumptions = append(r.Assumptions, "15-to-1 leading output infidelity 35*p_in^3 is asymptotic, not an error bound. Footprint/cadence/startup/output bound are user assumptions. On-demand factories have no prefetched inventory; accepted-output cadence ignores rejection. Input demand 15 per accepted output excludes retries.")
	}
	for i, op := range req.Operations {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		arity := arities[op.Kind]
		if len(op.ID) < 1 || len(op.ID) > 128 || arity == 0 || len(op.Qubits) != arity || len(op.DependsOn) > 128 {
			return nil, fmt.Errorf("invalid operation %d identity/kind/arity/dependency bound", i)
		}
		if _, ok := ids[op.ID]; ok {
			return nil, fmt.Errorf("duplicate operation id %s", op.ID)
		}
		deps := map[int]bool{}
		for _, name := range op.DependsOn {
			j, ok := ids[name]
			if !ok {
				return nil, fmt.Errorf("dependency %s must refer to an earlier operation; cycles/forward references unsupported", name)
			}
			deps[j] = true
		}
		seen := map[int]bool{}
		for _, q := range op.Qubits {
			if q < 0 || q >= req.LogicalQubits || seen[q] {
				return nil, fmt.Errorf("invalid/duplicate logical operand in %s", op.ID)
			}
			seen[q] = true
			if last[q] >= 0 {
				deps[last[q]] = true
			}
			last[q] = i
		}
		ordered := []int{}
		for j := range deps {
			ordered = append(ordered, j)
		}
		sort.Ints(ordered)
		var ready, baseReady, d, t uint64
		names := []string{}
		for _, j := range ordered {
			ready = max(ready, end[j])
			baseReady = max(baseReady, baseEnd[j])
			d = max(d, depth[j])
			t = max(t, td[j])
			names = append(names, req.Operations[j].ID)
		}
		depth[i] = d + 1
		if op.Kind == "T" || op.Kind == "TDG" {
			t++
			r.Counts.T++
		} else if op.Kind == "MEASURE" {
			r.Counts.Measurements++
		} else if op.Kind == "RESET" {
			r.Counts.Resets++
		} else {
			r.Counts.Clifford++
		}
		td[i] = t
		r.Counts.ByKind[op.Kind]++
		r.Counts.CriticalPathOperations = max(r.Counts.CriticalPathOperations, depth[i])
		r.Counts.TDepth = max(r.Counts.TDepth, t)
		steps := a.GateSteps[op.Kind]
		if a.Model == "operational-patches-v1" && steps == 0 {
			return nil, fmt.Errorf("explicit gate_steps missing for %s", op.Kind)
		}
		cost, e := quantityMul(steps, uint64(req.Distance))
		if e != nil {
			return nil, e
		}
		baseEnd[i], e = quantityAdd(baseReady, cost)
		if e != nil {
			return nil, e
		}
		r.CriticalPathCycles = max(r.CriticalPathCycles, baseEnd[i])
		var wait uint64
		if (op.Kind == "T" || op.Kind == "TDG") && f != nil {
			k := 0
			for j := range free {
				if free[j] < free[k] {
					k = j
				}
			}
			out, e := quantityAdd(max(ready, free[k]), f.CadenceCycles)
			if e != nil {
				return nil, e
			}
			free[k] = out
			wait = out - ready
			ready = out
			r.Magic.Supplied++
			r.Magic.TotalWaitCycles, e = quantityAdd(r.Magic.TotalWaitCycles, wait)
			if e != nil {
				return nil, e
			}
		}
		end[i], e = quantityAdd(ready, cost)
		if e != nil {
			return nil, e
		}
		active, e := quantityMul(cost, uint64(arity))
		if e != nil {
			return nil, e
		}
		r.Schedule = append(r.Schedule, ResourceScheduledOperation{op.ID, names, ready, end[i], cost, wait, active})
		r.SyndromeCycles = max(r.SyndromeCycles, end[i])
		ids[op.ID] = i
	}
	r.Magic.Demand = r.Counts.T
	r.Magic.InputStates = r.Magic.Supplied * 15
	if req.Distance == 0 {
		r.Status = "NOT_ESTABLISHED"
		r.Budget.Reason = "distance selection NOT_ESTABLISHED: supply an explicit distance and justified logical-error assumptions; no recommendation inferred"
		return sealResource(ctx, r)
	}
	d2 := uint64(req.Distance * req.Distance)
	p := &ResourcePhysical{DataPerPatch: d2, WorkloadPatches: uint64(req.LogicalQubits), RoutingPatches: a.RoutingPatches, StoragePatches: a.StoragePatches, ExtraPhysicalQubits: a.ExtraPhysicalQubits}
	if a.Model == "operational-patches-v1" {
		p.AncillasPerPatch = d2 - 1
	}
	if f != nil {
		p.FactoryPatches = f.Count * f.PatchesEach
	}
	p.TotalPatches = p.WorkloadPatches + p.RoutingPatches + p.StoragePatches + p.FactoryPatches
	p.DataQubits = p.TotalPatches * p.DataPerPatch
	p.MeasurementAncillas = p.TotalPatches * p.AncillasPerPatch
	p.FactoryPhysicalQubits = p.FactoryPatches * (p.DataPerPatch + p.AncillasPerPatch)
	p.TotalPhysicalQubits = p.DataQubits + p.MeasurementAncillas + p.ExtraPhysicalQubits
	r.Physical = p
	if a.Model == "algebraic-data-only-v1" {
		r.Status = "NOT_ESTABLISHED"
		r.Assumptions = append(r.Assumptions, "Algebraic data-only layout: dedicated readout ancillas, FT syndrome schedule and duration NOT_ESTABLISHED; qubit value is structural data storage only.")
	} else if r.Counts.T > 0 && f == nil {
		r.Status = "NOT_ESTABLISHED"
		r.Magic.Status = "NOT_ESTABLISHED: T demand has no factory supply model"
	} else {
		duration, e := quantityMul(r.SyndromeCycles, a.CycleNS)
		if e != nil {
			return nil, e
		}
		r.DurationNS = &duration
	}
	if r.DurationNS != nil && req.ErrorModel != nil && (r.Counts.T == 0 || f != nil && f.OutputErrorBound != nil) {
		opportunities, e := quantityMul(p.TotalPatches, r.SyndromeCycles)
		if e != nil {
			return nil, e
		}
		r.Budget.PatchCycleOpportunities = opportunities
		v := float64(opportunities) * *req.ErrorModel.PerPatchCycle
		if r.Counts.T > 0 {
			v += float64(r.Counts.T) * *f.OutputErrorBound
		}
		v = math.Min(1, v)
		r.Budget.ConditionalUnionEstimate = &v
		r.Budget.Status = "ASSUMED_WITHIN_TARGET"
		if v > req.TargetFailure {
			r.Budget.Status = "ASSUMED_EXCEEDS_TARGET"
		}
		r.Budget.Reason = "conditional union sum from user-assumed per-patch-cycle and per-output probabilities; not a validated physical bound or distance recommendation; extra unencoded qubit failure contribution unknown"
		if a.ExtraPhysicalQubits > 0 {
			r.Budget.Status = "NOT_ESTABLISHED"
			r.Budget.Reason = "extra physical qubits have no failure model; conditional subtotal is incomplete"
		}
	}
	return sealResource(ctx, r)
}
func sealResource(ctx context.Context, r *ResourceEstimate) (*ResourceEstimate, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	identity, e := assurance.CurrentExecutionIdentity()
	if e != nil {
		return nil, e
	}
	r.Identity = identity
	r.Checksum, e = hash(r)
	if e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	return r, nil
}
func ReplayResources(ctx context.Context, artifact ResourceEstimate) (*ResourceEstimate, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	saved := artifact.Checksum
	artifact.Checksum = ""
	h, e := hash(artifact)
	if e != nil || h != saved {
		return nil, fmt.Errorf("resource artifact checksum mismatch")
	}
	r, e := EstimateResources(ctx, artifact.Request)
	if e != nil {
		return nil, e
	}
	if r.Checksum != saved {
		return nil, fmt.Errorf("resource replay differs: source identity, assumptions or calculated values changed")
	}
	return r, nil
}
