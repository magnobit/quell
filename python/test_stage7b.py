"""Installed SDK acceptance, using the frozen Stage 7A oracle."""

import argparse
from collections import Counter
import hashlib
import importlib.util
import json
from pathlib import Path
import platform
import subprocess
import sys
import tempfile
from threading import Event
from time import perf_counter_ns

from quell_sdk import (
    ExecutionCanceled, ExecutionTimeout, IncompatibleExecutable, InvalidInput, QuellClient,
    RuntimeUnavailable, UnsupportedCapability, to_qiskit,
)


def capture(exe, operation, **args):
    return json.loads(subprocess.check_output(
        [str(exe), "sdk"], input=json.dumps(dict(schema="quell-sdk-v1",
        operation=operation, timeout_ms=30000, **args)).encode(), timeout=35))


def peak_rss():
    if sys.platform != "win32":
        import resource
        return resource.getrusage(resource.RUSAGE_SELF).ru_maxrss * 1024
    import ctypes
    from ctypes import wintypes
    class Counters(ctypes.Structure):
        _fields_ = [("cb", wintypes.DWORD), ("PageFaultCount", wintypes.DWORD)] + [
            (name, ctypes.c_size_t) for name in
            ("peak", "working", "peak_paged", "paged", "peak_nonpaged", "nonpaged", "page", "peak_page")]
    counters = Counters()
    counters.cb = ctypes.sizeof(counters)
    process = ctypes.windll.kernel32.GetCurrentProcess
    process.restype = wintypes.HANDLE
    query = ctypes.windll.psapi.GetProcessMemoryInfo
    query.argtypes = [wintypes.HANDLE, ctypes.POINTER(Counters), wintypes.DWORD]
    if not query(process(), ctypes.byref(counters), counters.cb):
        raise OSError("GetProcessMemoryInfo failed")
    return counters.peak


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("exe", type=Path)
    ap.add_argument("corpus", type=Path, help="Stage 7A directory")
    ap.add_argument("output", type=Path)
    ap.add_argument("--legacy", type=Path)
    args = ap.parse_args()
    args.exe = args.exe.resolve()
    exe_hash = hashlib.sha256(args.exe.read_bytes()).hexdigest()
    client = QuellClient(args.exe, expected_sha256=exe_hash)
    spec = importlib.util.spec_from_file_location("stage7a_oracle", args.corpus / "verify.py")
    oracle = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(oracle)
    rows = []
    for case in json.loads((args.corpus / "fixtures.v1.json").read_bytes())["cases"]:
        source, bindings = case["source"], case.get("bindings", {})
        fields = dict(source=source, bindings=bindings)
        direct = capture(args.exe, "convert", **fields)
        if "reject" in case:
            expected = InvalidInput if case["reject"] == "parameter_binding" else UnsupportedCapability
            try:
                client.convert(source, bindings=bindings)
            except expected as exc:
                assert exc.details == direct["error"]["details"]
                assert exc.details["diagnostic"]["category"] == case["reject"]
                assert "qasm" not in exc.details
                rows.append(dict(id=case["id"], status="expected_rejection", diagnostic=exc.details["diagnostic"]))
            else:
                raise AssertionError(case["id"])
            continue
        report = client.convert(source, bindings=bindings)
        assert client.validate(source)["qubits"] == case["qubits"]
        for name in ("source_hash", "output_hash", "qasm", "replay_id", "wire_mapping", "classical_mapping"):
            assert report[name] == direct["data"][name] == client.compile(source, bindings=bindings)[name]
        result = oracle.verify(case, to_qiskit(report))
        # Add full-register terminal readout only for the local runtime check.
        local_source = source + "MEASURE\n" if case["id"] not in ("destinations", "feed_forward") else source
        fields = dict(shots=4096, seed="9007199254740993", bindings=bindings)
        local = client.run(local_source, **fields)
        direct_run = capture(args.exe, "run", source=local_source, **fields)["data"]
        for key in ("counts", "joint_readout_counts", "classical_readouts", "seed", "result_id"):
            assert local[key] == direct_run[key]
        assert local["seed"] == fields["seed"] and sum(local["counts"].values()) == fields["shots"]
        # Exact reference probabilities from the independent circuit, including
        # classical record assertions where the terminal register was not rewritten.
        import numpy as np
        n = case["qubits"]
        rho = np.zeros((2**n, 2**n), dtype=complex)
        rho[0, 0] = 1
        instrument = oracle.instrument(oracle.reference(case), rho)
        probs = sum(np.diag(mat).real for mat in instrument.values())
        labels = [format(i, f"0{n}b") for i in range(2**n)]
        tv = sum(abs(local["counts"].get(label, 0)/4096 - prob)
                 for label, prob in zip(labels, probs)) / 2
        assert tv < .045, (case["id"], tv)
        if case["id"] in ("destinations", "feed_forward"):
            expected_joint = Counter()
            for record, mat in instrument.items():
                classical = "".join(map(str, reversed(record)))
                for label, prob in zip(labels, np.diag(mat).real):
                    if prob > 1e-12:
                        expected_joint[label + "/" + classical] += prob
            assert set(local["joint_readout_counts"]) == set(expected_joint)
            assert sum(abs(local["joint_readout_counts"][label]/4096-prob)
                       for label, prob in expected_joint.items()) / 2 < .045
        rows.append(dict(id=case["id"], status="verified", report=report,
                         reference=result, counts=local["counts"], joint_readout_counts=local["joint_readout_counts"],
                         seed=local["seed"], runtime_tv=float(tv)))
    gates = []
    def rejects(kind, operation):
        try:
            operation()
        except kind:
            gates.append(kind.__name__)
        else:
            raise AssertionError(kind)
    with tempfile.TemporaryDirectory(prefix="Quell SDK ") as tmp:
        path = Path(tmp) / "量子 test.quell"
        path.write_bytes(b"H 0\nCNOT 0 1\n")
        assert client.validate(client.load(path))["qubits"] == 2
        rejects(RuntimeUnavailable, lambda: QuellClient(path.with_suffix(".missing")))
    rejects(IncompatibleExecutable, lambda: QuellClient(args.exe, expected_sha256="0"*64))
    if args.legacy:
        rejects(IncompatibleExecutable, lambda: QuellClient(args.legacy))
    rejects(InvalidInput, lambda: client.run("H 0\nMEASURE\n", seed="9223372036854775808"))
    rejects(InvalidInput, lambda: client.validate("THIS_IS_NOT_QUELL"))
    assert client.run("H 0\nMEASURE\n", seed="-9223372036854775808")["seed"] == "-9223372036854775808"
    assert client.run("H 0\nMEASURE\n", seed="9223372036854775807")["seed"] == "9223372036854775807"
    cancel = Event()
    cancel.set()
    rejects(ExecutionCanceled, lambda: client.run("H 0\nMEASURE\n", cancel=cancel))
    rejects(ExecutionTimeout, lambda: QuellClient(args.exe, timeout=.001))
    assert client.verify("H 0\n", "H 0\n")["status"] in ("PROVEN", "TESTED_WITH_TOLERANCE")
    assert client.verify("H 0\n", "X 0\n")["status"] == "FAILED"
    assert client.get_evidence(client.run("H 0\nMEASURE\n", seed="41"))["result"]["seed"] == "41"
    samples = []
    case = json.loads((args.corpus / "fixtures.v1.json").read_bytes())["cases"][0]
    for _ in range(5):
        start = perf_counter_ns()
        subprocess.run([sys.executable, "-I", "-B", "-c", "import quell_sdk"], check=True, timeout=30)
        cold = perf_counter_ns() - start
        start = perf_counter_ns()
        client.validate(case["source"])
        transport = perf_counter_ns() - start
        start = perf_counter_ns()
        execution = client.run(case["source"] + "MEASURE\n", shots=128, seed="42")
        run = perf_counter_ns() - start
        start = perf_counter_ns()
        report = client.convert(case["source"])
        conversion = perf_counter_ns() - start
        start = perf_counter_ns()
        circuit = to_qiskit(report)
        imported = perf_counter_ns() - start
        start = perf_counter_ns()
        oracle.verify(case, circuit)
        verify = perf_counter_ns() - start
        samples.append(dict(cold_python_ns=cold, validate_cli_roundtrip_ns=transport,
                            warm_client_run_ns=run, core_run_ns=execution["timings_ns"]["end_to_end"],
                            convert_roundtrip_ns=conversion, exporter_ns=report["exporter_ns"],
                            qiskit_import_ns=imported, qiskit_verify_ns=verify,
                            convert_verify_workflow_ns=conversion+imported+verify,
                            python_peak_rss_bytes=peak_rss()))
    from importlib.metadata import version
    evidence = dict(schema="quell-sdk-acceptance-v1", platform=platform.platform(),
                    python=platform.python_version(), versions={p:version(p) for p in
                    ("magnobit-quell-sdk", "qiskit", "qiskit-qasm3-import", "numpy")},
                    binary_sha256=exe_hash, capabilities=client.capabilities(), gates=gates,
                    rows=rows, samples=samples)
    args.output.write_text(json.dumps(evidence, indent=2)+"\n", encoding="utf-8")
    print(f"{len(rows)} frozen fixtures, {len(gates)} typed rejection checks")


if __name__ == "__main__":
    main()
