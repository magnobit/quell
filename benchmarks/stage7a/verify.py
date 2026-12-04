"""Run the frozen Stage 7A corpus against a local Quell CLI and pinned Qiskit."""

import argparse
import hashlib
import importlib.metadata
import itertools
import json
from pathlib import Path
import platform
import subprocess
import tempfile
import time
import tracemalloc

import numpy as np
from qiskit import QuantumCircuit, qasm3
from qiskit.quantum_info import DensityMatrix, Operator

HERE = Path(__file__).resolve().parent
TOL = 1e-12


def sha(raw):
    return hashlib.sha256(raw).hexdigest()


def reference(case):
    circuit = QuantumCircuit(case["qubits"], case["qubits"])
    for kind, *args in case["reference"]:
        if kind == "if_x":
            bit, wire = args
            with circuit.if_test((circuit.clbits[bit], True)):
                circuit.x(wire)
        else:
            getattr(circuit, kind)(*args)
    return circuit


def instrument(circuit, rho):
    """Unnormalized branch densities keyed by the complete classical record."""
    n = circuit.num_qubits
    states = [((0,) * circuit.num_clbits, rho)]

    def walk(block, states, qs, cs):
        for item in block.data:
            op = item.operation
            q = [qs[block.find_bit(bit).index] for bit in item.qubits]
            c = [cs[block.find_bit(bit).index] for bit in item.clbits]
            updated = []
            for bits, density in states:
                if op.name == "measure":
                    for outcome in (0, 1):
                        mask = ((np.arange(2**n) >> q[0]) & 1) == outcome
                        projected = density * np.outer(mask, mask)
                        saved = list(bits)
                        saved[c[0]] = outcome
                        updated.append((tuple(saved), projected))
                elif op.name == "reset":
                    # Independent channel application using the two explicit Kraus terms.
                    from qiskit.quantum_info import Kraus
                    channel = Kraus([[[1, 0], [0, 0]], [[0, 1], [0, 0]]])
                    updated.append((bits, DensityMatrix(density).evolve(channel, q).data))
                elif op.name == "if_else":
                    bit, expected = op.condition
                    value = bits[cs[block.find_bit(bit).index]]
                    index = 0 if value == expected else 1
                    updated.extend(walk(op.blocks[index], [(bits, density)], q, c)
                                   if index < len(op.blocks) else [(bits, density)])
                elif op.name == "barrier":
                    updated.append((bits, density))
                else:
                    updated.append((bits, DensityMatrix(density).evolve(Operator(op), q).data))
            states = updated
        return states

    out = {}
    for bits, mat in walk(circuit, states, list(range(n)), list(range(circuit.num_clbits))):
        out[bits] = out.get(bits, 0) + mat
    return out


def verify(case, actual):
    ref = reference(case)
    assert actual.num_qubits == ref.num_qubits and actual.num_clbits == ref.num_clbits
    assert [(r.name, r.size) for r in actual.qregs] == [("q", ref.num_qubits)]
    assert [(r.name, r.size) for r in actual.cregs] == [("c", ref.num_clbits)]
    if not case.get("instrument"):
        a, b = Operator(actual).data, Operator(ref).data
        overlap = np.vdot(b, a)
        err = float(np.max(np.abs(a - b * (overlap / abs(overlap) if overlap else 1))))
        assert err <= TOL, err
        return {"method": "independent_reference_unitary", "max_error": err}
    basis = [np.array(v) for v in ([1, 0], [0, 1], np.array([1, 1])/np.sqrt(2),
                                    np.array([1, 1j])/np.sqrt(2))]
    error = trace_error = negativity = 0.0
    for inputs in itertools.product(basis, repeat=ref.num_qubits):
        vector = inputs[0]
        for v in inputs[1:]:
            vector = np.kron(vector, v)
        rho = np.outer(vector, vector.conj())
        a, b = instrument(actual, rho), instrument(ref, rho)
        trace_error = max(trace_error, float(abs(sum(np.trace(m) for m in a.values())-1)))
        for record in a.keys() | b.keys():
            mat = a.get(record, np.zeros_like(rho))
            error = max(error, float(np.max(np.abs(mat - b.get(record, 0)))))
            negativity = max(negativity, float(-np.linalg.eigvalsh(mat).min()))
    initial = np.zeros((2**ref.num_qubits, 2**ref.num_qubits), dtype=complex)
    initial[0, 0] = 1
    expected_ground = {
        "destinations": {(0, 0): [1, 0, 0, 0]},
        "reset_separable": {(0,): [1, 0]},
        "reset_entangled": {(0, 0): [.5, 0, .5, 0]},
        "feed_forward": {(0, 0): [.5, 0, 0, 0], (0, 1): [0, 0, 0, .5]},
    }[case["id"]]
    ground = instrument(actual, initial)
    for record in ground.keys() | expected_ground.keys():
        wanted = np.diag(expected_ground.get(record, np.zeros(len(initial))))
        error = max(error, float(np.max(np.abs(ground.get(record, 0) - wanted))))
    assert max(error, trace_error, negativity) <= TOL, (error, trace_error, negativity)
    return {"method": "product_basis_instrument", "inputs": 4**ref.num_qubits,
            "max_error": error, "max_trace_error": trace_error, "max_negativity": negativity}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("quell", type=Path)
    ap.add_argument("output", type=Path)
    opts = ap.parse_args()
    versions = {k: importlib.metadata.version(k) for k in ("qiskit", "qiskit-qasm3-import", "numpy")}
    assert versions == {"qiskit":"2.5.2", "qiskit-qasm3-import":"0.6.0", "numpy":"2.5.5"}, versions
    raw = (HERE / "fixtures.v1.json").read_bytes()
    evidence = {"schema": "quell-stage7a-evidence-v1", "fixture_sha256": sha(raw),
                "binary_sha256": sha(opts.quell.read_bytes()), "python": platform.python_version(),
                "platform": platform.platform(), "versions": versions, "rows": []}
    with tempfile.TemporaryDirectory(prefix="quell-stage7a-") as tmp:
        for case in json.loads(raw)["cases"]:
            row = {"id":case["id"], "samples":[]}
            evidence["rows"].append(row)
            source = Path(tmp) / "input.quell"
            source.write_bytes(case["source"].encode())
            try:
                for _ in range(1 if "reject" in case else 5):
                    start = time.perf_counter_ns()
                    run = subprocess.run([str(opts.quell.resolve()), "interop-export", str(source),
                                          "--bindings", json.dumps(case.get("bindings", {}))],
                                         capture_output=True, timeout=30)
                    exported = time.perf_counter_ns()
                    report = json.loads(run.stdout)
                    if "conversion" in row:
                        assert report["replay_id"] == row["conversion"]["replay_id"]
                    row["conversion"] = report
                    if "reject" in case:
                        assert run.returncode and report["diagnostic"]["category"] == case["reject"]
                        assert "qasm" not in report
                        row["status"] = "expected_rejection"
                        break
                    assert run.returncode == 0, run.stderr
                    assert report["source_hash"].endswith(sha(source.read_bytes()))
                    assert report["output_hash"].endswith(sha(report["qasm"].encode()))
                    assert report["wire_mapping"] == report["classical_mapping"] == list(range(case["qubits"]))
                    circuit = qasm3.loads(report["qasm"])
                    imported = time.perf_counter_ns()
                    row["verification"] = verify(case, circuit)
                    end = time.perf_counter_ns()
                    row["samples"].append(dict(exporter_ns=report["exporter_ns"], cli_ns=exported-start,
                                                import_ns=imported-exported, verify_ns=end-imported,
                                                workflow_ns=end-start))
                    row["status"] = "verified"
                if row["status"] == "verified":
                    tracemalloc.start()
                    try:
                        verify(case, qasm3.loads(report["qasm"]))
                        row["python_import_verify_tracemalloc_peak_bytes"] = tracemalloc.get_traced_memory()[1]
                    finally:
                        tracemalloc.stop()
            except Exception as exc:
                row["status"] = "failed"
                row["error"] = repr(exc)
            opts.output.write_text(json.dumps(evidence, indent=2)+"\n", encoding="utf-8")
    return int(any(r["status"] == "failed" for r in evidence["rows"]))


if __name__ == "__main__":
    raise SystemExit(main())
