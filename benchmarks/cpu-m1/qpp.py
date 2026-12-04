"""Explicit CUDA-Q qpp-cpu exact-state comparison for frozen static CPU fixtures."""
import argparse
import json
from pathlib import Path
import resource
from time import perf_counter_ns, process_time_ns

import cudaq
import numpy as np
from qiskit.quantum_info import Statevector
from bench import exact_state, reference


def build(width, gates, binding):
    kernel = cudaq.make_kernel()
    wires = kernel.qalloc(width)
    for gate, *args in gates:
        if gate in ("H", "X"):
            getattr(kernel, gate.lower())(wires[args[0]])
        elif gate in ("RX", "RY", "P"):
            angle = binding[args[1]] if isinstance(args[1], str) else args[1]
            getattr(kernel, "r1" if gate == "P" else gate.lower())(angle, wires[args[0]])
        elif gate in ("CNOT", "SWAP"):
            getattr(kernel, "cx" if gate == "CNOT" else "swap")(wires[args[0]], wires[args[1]])
        else:
            raise ValueError(gate)
    return kernel


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path)
    args = parser.parse_args()
    cudaq.set_target("qpp-cpu")
    assert cudaq.get_target().name == "qpp-cpu"
    probe = np.asarray(cudaq.get_state(build(3, [("X", 0)], {})))
    assert probe.dtype == np.complex128, probe.dtype
    index = int(np.argmax(abs(probe)))
    assert index in (1, 4), index
    rows = []
    for case in json.loads(Path(__file__).with_name("fixtures.v1.json").read_bytes())["cases"]:
        if not case["static"]:
            rows.append(dict(id=case["id"], status="UNSUPPORTED_COMPARISON", reason="joint measurement/RESET/feed-forward trajectory output outside exact-state lane"))
            continue
        for binding in case["bindings"]:
            expected = Statevector.from_instruction(reference(case,binding)).data
            start = perf_counter_ns()
            kernel = build(case["qubits"], case["gates"], binding)
            build_ns = perf_counter_ns()-start
            order = None
            if index == 4:
                width = case["qubits"]
                order = [int(f"{i:0{width}b}"[::-1], 2) for i in range(1 << width)]
            samples = []
            for _ in range(6):
                start, cpu = perf_counter_ns(), process_time_ns()
                state = np.asarray(cudaq.get_state(kernel))
                elapsed, consumed = perf_counter_ns()-start, process_time_ns()-cpu
                assert state.dtype == np.complex128
                error = exact_state(expected, state if order is None else state[order])
                samples.append(dict(get_state_wall_ns=elapsed, process_cpu_ns=consumed, exact_state_l2=error))
            rows.append(dict(id=case["id"], status="VERIFIED", bindings=binding, build_ns=build_ns,
                             first_call=samples[0], warm_samples=samples[1:]))
        print(case["id"], "PASS", flush=True)
    args.output.write_text(json.dumps(dict(schema="quell-cpu-m1-cudaq-v1", target="qpp-cpu",
        version=cudaq.__version__, precision="complex128", q0_basis_index_probe=index,
        python_peak_rss_bytes=resource.getrusage(resource.RUSAGE_SELF).ru_maxrss*1024, rows=rows),
        indent=2)+"\n", encoding="utf-8")


if __name__ == "__main__":
    main()
