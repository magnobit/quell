package qec

func resourceHandFixture() ResourceRequest {
	p, b, input := 1e-6, 1e-6, .001
	startup := uint64(2)
	return ResourceRequest{Schema: ResourceSchema, LogicalQubits: 2, Scheduling: "wire-order-list-v1", CodeFamily: "rotated-surface", Distance: 3, TargetFailure: .001,
		Operations:   []ResourceOperation{{ID: "h0", Kind: "H", Qubits: []int{0}}, {ID: "h1", Kind: "H", Qubits: []int{1}}, {ID: "t0", Kind: "T", Qubits: []int{0}}, {ID: "t1", Kind: "T", Qubits: []int{1}}, {ID: "cx", Kind: "CX", Qubits: []int{0, 1}}, {ID: "m", Kind: "MEASURE", Qubits: []int{0}}, {ID: "r", Kind: "RESET", Qubits: []int{0}}},
		Architecture: ResourceArchitecture{Model: "operational-patches-v1", RoutingPatches: 1, StoragePatches: 1, CycleNS: 1000, GateSteps: map[string]uint64{"H": 1, "T": 1, "CX": 2, "MEASURE": 1, "RESET": 1}, Source: "hand fixture, uncalibrated timing/area assumptions"},
		ErrorModel:   &ResourceErrorModel{Model: "assumed-per-patch-cycle-v1", PerPatchCycle: &p, Source: "assumed, not fitted"},
		Factory:      &ResourceFactory{Protocol: "15-to-1-leading-order-v1", Count: 1, PatchesEach: 2, CadenceCycles: 5, StartupCycles: &startup, InputError: &input, OutputErrorBound: &b, Source: "hypothetical hand fixture, not Litinski factory geometry"}}
}
