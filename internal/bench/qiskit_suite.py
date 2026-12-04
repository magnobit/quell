"""Measure the shared Quell fixtures through Qiskit's statevector APIs."""
import json
import math
import statistics
import sys
import time
import tracemalloc


def samples(fn):
    fn()
    times = []
    for _ in range(5):
        start = time.perf_counter_ns()
        calls = 0
        while True:
            fn()
            calls += 1
            elapsed = time.perf_counter_ns() - start
            if (calls >= 8 and elapsed >= 5_000_000) or calls >= 200_000:
                break
        times.append((elapsed / calls / 1e6, calls))
    times.sort()
    return dict(median_ms=times[2][0], min_ms=times[0][0], max_ms=times[-1][0],
                std_ms=statistics.stdev(x[0] for x in times), iterations_per_sample=times[2][1])


def measure(job):
    n, shots, kind, src = (job[k] for k in ("qubits", "shots", "kind", "source"))
    row = dict(workload=job["name"], framework="qiskit", framework_version=qiskit.__version__,
               engine="statevector", device="cpu", shots=shots, qubits=n, warmup_runs=1,
               measured_runs=5, status="measured", correctness="pass")

    def compile_job(source):
        qc = QuantumCircuit(n)
        obs = None
        for line in source.splitlines():
            gate, *args = line.split()
            if gate == "observable":
                if args != ["energy", "=", "Z(0)"]:
                    raise ValueError("unknown fixture observable")
                obs = SparsePauliOp("I" * (n - 1) + "Z")
                continue
            if gate in ("RY", "RZ", "P", "CRZ"):
                angle, *qubits = args
                getattr(qc, gate.lower())(float(angle), *map(int, qubits))
            else:
                getattr(qc, {"CNOT": "cx"}.get(gate, gate.lower()))(*map(int, args))
        return transpile(qc, optimization_level=1, seed_transpiler=1), obs

    # Both public evolution APIs produce a fresh output state.
    def prepare():
        return Statevector.from_int(0, 2 ** n)

    qc, obs = compile_job(src)

    def evolve(circuit=qc):
        return prepare().evolve(circuit)

    sv = evolve()
    sv.seed(1)

    def read(out, operator):
        if kind == "cat":
            return out.sample_counts(shots)
        if operator is not None:
            return float(out.expectation_value(operator).real)
        return out

    def execute(source=src):
        circuit, operator = compile_job(source)
        out = evolve(circuit)
        out.seed(rng)
        return read(out, operator)

    def gradient():
        return (execute(plus) - execute(minus)) / 2e-5

    rng = np.random.default_rng(1)
    end = execute
    phases = {"compile": lambda: compile_job(src), "prepare": prepare, "evolve": evolve}
    if kind == "cat":
        phases["sample"] = lambda: read(sv, obs)
        counts = read(sv, obs)
        ok = (counts.get("0" * n, 0) + counts.get("1" * n, 0)) == shots
    elif kind == "state":
        row["state"] = [[float(x.real), float(x.imag)] for x in sv.data]
        ok = abs(float(np.vdot(sv.data, sv.data).real) - 1) < 1e-8
    else:
        phases["observable"] = lambda: read(sv, obs)
        if kind == "gradient":
            plus = src.replace("RY 0.4 0", f"RY {0.4 + 1e-5:.17g} 0", 1)
            minus = src.replace("RY 0.4 0", f"RY {0.4 - 1e-5:.17g} 0", 1)
            end = gradient
            got, want, tol = gradient(), -math.sin(0.4), 1e-7
            row["evaluations"] = 2
        else:
            got, want, tol = read(sv, obs), math.cos(0.4), 1e-8
        row["detail"] = f"observed {got:.10g}; expected {want:.10g}"
        ok = abs(got - want) <= tol
    phases["end_to_end"] = end
    row["correctness"] = "pass" if ok else "fail"
    row["phases"] = {name: samples(fn) for name, fn in phases.items()}
    stats = row["phases"]["end_to_end"]
    row.update({f"execute_{key}": stats[key] for key in ("median_ms", "min_ms", "max_ms", "std_ms")})
    row["iterations_per_sample"] = stats["iterations_per_sample"]
    row["compile_ms"] = row["phases"]["compile"]["median_ms"]
    row["init_median_ms"] = row["phases"]["prepare"]["median_ms"]
    row["sample_median_ms"] = row["phases"].get("sample", {}).get("median_ms", 0)
    # Python-traced peak is a separate, untimed diagnostic, not native RSS.
    tracemalloc.start()
    try:
        end()
        row["python_peak_bytes"] = tracemalloc.get_traced_memory()[1]
    finally:
        tracemalloc.stop()
    return row


def route():
    from qiskit.transpiler import CouplingMap, PassManager
    from qiskit.transpiler.passes import SabreSwap

    circuit = QuantumCircuit(5)
    circuit.cx(0, 3)
    circuit.cx(0, 1)
    coupling = CouplingMap.from_line(5)
    manager = PassManager([SabreSwap(coupling, seed=1, trials=1)])
    out = manager.run(circuit)
    assert all(tuple(out.find_bit(q).index for q in inst.qubits) in coupling.get_edges()
               for inst in out.data)
    # Check the entire permutation on computational basis inputs (CX/SWAP only).
    layout = manager.property_set["final_layout"]
    for basis in range(32):
        initial = Statevector.from_int(basis, 32)
        expected = int(np.argmax(abs(initial.evolve(circuit).data)))
        actual = int(np.argmax(abs(initial.evolve(out).data)))
        logical = sum(((actual >> layout[out.qubits[q]]) & 1) << q for q in range(5))
        assert logical == expected
    return {"swaps": int(out.count_ops().get("swap", 0)), "seed": 1, "depth": out.depth(),
            "timing": samples(lambda: manager.run(circuit))}


def run(fixtures):
    global np, qiskit, QuantumCircuit, transpile, SparsePauliOp, Statevector
    out = {"rows": [], "python": sys.version.split()[0]}
    try:
        import numpy as np
        import qiskit
        from qiskit import QuantumCircuit, transpile
        from qiskit.quantum_info import SparsePauliOp, Statevector
    except Exception as exc:
        print(json.dumps({"import_error": str(exc)}))
        return
    out["qiskit"] = qiskit.__version__
    for job in json.loads(fixtures):
        if job["qubits"] > 12:
            out["rows"].append(dict(workload=job["name"], framework="qiskit",
                                    framework_version=qiskit.__version__, status="skipped",
                                    correctness="not-run", detail="Shared runner is capped at 12 qubits on this host"))
            continue
        try:
            out["rows"].append(measure(job))
        except Exception as exc:
            out["rows"].append(dict(workload=job["name"], framework="qiskit",
                                    status="error", correctness="not-run", detail=str(exc)))
    try:
        out["routing"] = route()
    except Exception as exc:
        out["routing"] = {"error": str(exc) or "routing equivalence or connectivity failed"}
    print(json.dumps(out, allow_nan=False))

