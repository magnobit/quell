// Copyright 2026 Magnobit, Inc. All rights reserved.

package compile

// Published identifiers that are not the language version.
// The in-tree binary string and the published wrapper tag are different
// on purpose until a release unifies them.
const (
	ModuleTag        = "v1.1.9"
	PublishedWrapper = "v0.0.6"
	InTreeBinary     = "0.0.9"
)

// FeatureStatus matches capabilities.yaml. The test fails if they diverge.
func FeatureStatus() map[string]string {
	return map[string]string{
		"gates":                      "stable",
		"named_qubits":               "stable",
		"param":                      "stable",
		"host_let_var":               "stable",
		"host_fn":                    "stable",
		"host_if_for_while":          "stable",
		"arrays":                     "stable",
		"qubit_registers":            "stable",
		"quantum_fn":                 "stable",
		"gate_macros":                "stable",
		"dynamic_if_while_switch":    "stable",
		"mid_circuit_measure_reset":  "stable",
		"observables":                "stable",
		"local_expectation":          "stable",
		"finite_difference_gradient": "stable",
		"vqe_nelder_mead":            "supported",
		"bit_flip_noise":             "stable",
		"depolarizing_noise":         "supported",
		"amplitude_phase_damping":    "supported",
		"readout_error":              "supported",
		"density_matrix_noise":       "supported",
		"openqasm3_export":           "supported",
		"openqasm_import":            "partial",
		"qiskit_cirq_qsharp_export":  "supported",
		"qir":                        "partial",
		"qir_runner":                 "unsupported",
		"cudaq_gpu":                  "experimental",
		"parameter_shift":            "supported",
		"spsa":                       "supported",
		"adjoint_gradient":           "supported",
		"qaoa_maxcut":                "supported",
		"phase_flip_noise":           "supported",
		"explain_json":               "supported",
		"target_profiles":            "supported",
		"package_lock":               "partial",
		"lsp":                        "partial",
		"provenance_record":          "partial",
		"reverse_adjoint":            "supported",
		"routing_undirected":         "supported",
		"routing_directed":           "supported",
		"routing_dynamic":            "unsupported",
		"local_statevector":          "stable",
		"benchmark_lab":              "supported",
		"cuquantum":                  "roadmap",
		"native_gpu_kernels":         "roadmap",
		"multi_gpu":                  "roadmap",
		"distributed_simulation":     "roadmap",
		"hybrid_cpu_gpu_qpu":         "roadmap",
		"broad_qec":                  "roadmap",
		"logical_qubits":             "roadmap",
		"qec_foundation":             "experimental",
		"advanced_algorithm_parity":  "roadmap",
		"prepared_cpu_program":       "supported",
		"cpu_parameter_sweep":        "supported",
		"preparation_cache":          "supported",
		"regression_sentinel":        "supported",
	}
}
