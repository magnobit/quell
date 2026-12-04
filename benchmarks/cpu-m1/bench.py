"""CPU M1 replay on Linux amd64. Install pinned Stage 7A reference and 7B SDK wheels."""
import argparse
import hashlib
from importlib import metadata
import json
import os
from pathlib import Path
import platform
import resource
import subprocess
import tempfile
from time import perf_counter_ns, sleep

import numpy as np
from qiskit import QuantumCircuit
from qiskit.synthesis import synth_qft_full
from qiskit.quantum_info import DensityMatrix, Statevector
from quell_sdk import QuellClient, UnsupportedCapability


def child(args, request):
    data = json.dumps(request).encode()
    with tempfile.TemporaryFile() as stdin, tempfile.TemporaryFile() as stdout:
        stdin.write(data)
        stdin.seek(0)
        start = perf_counter_ns()
        with subprocess.Popen(args, stdin=stdin, stdout=stdout) as process:
            threads = 0
            status_file = Path(f"/proc/{process.pid}/status")
            while True:
                pid, status, usage = os.wait4(process.pid, os.WNOHANG)
                if pid:
                    # wait4 owns reaping so Popen must not wait again.
                    process.returncode = os.waitstatus_to_exitcode(status)
                    break
                try:
                    for line in status_file.read_text().splitlines():
                        if line.startswith("Threads:"):
                            threads = max(threads, int(line.split()[1]))
                except (FileNotFoundError, ProcessLookupError):
                    pass
                if perf_counter_ns() - start > 90_000_000_000:
                    process.kill()
                    raise TimeoutError(args)
                sleep(.001)
            elapsed = perf_counter_ns() - start
            if process.returncode != 0:
                raise RuntimeError(f"{args} failed: {process.returncode}")
        stdout.seek(0)
        result = json.load(stdout)
    cpu = (usage.ru_utime + usage.ru_stime) * 1e9
    return result, dict(wall_ns=elapsed, cpu_ns=round(cpu), cpu_percent=100*cpu/elapsed,
                        peak_rss_bytes=1024*usage.ru_maxrss,
                        observed_threads_lower_bound=threads)


def reference(case, binding):
    width = case["qubits"]
    circuit = QuantumCircuit(width)
    if case["family"] == "qft":
        circuit.x(width-1)
        circuit.compose(synth_qft_full(width), inplace=True)
    else:
        for gate, *args in case["gates"]:
            if gate == "CNOT":
                circuit.cx(*args)
            elif gate in ("RX", "RY", "P"):
                angle = binding[args[1]] if isinstance(args[1], str) else args[1]
                getattr(circuit, gate.lower())(angle, args[0])
            else:
                getattr(circuit, gate.lower())(*args)
    return circuit


def exact_state(expected, actual):
    np.testing.assert_allclose(np.linalg.norm(actual), 1.0, atol=1e-12, rtol=0)
    overlap = np.vdot(expected, actual)
    error = float(np.linalg.norm(actual - expected * (overlap/abs(overlap) if overlap else 1)))
    assert error <= 1e-10, error
    return error


def dynamic_reference(case):
    n = case["qubits"]
    low, high = "0" * n, "1" + "0" * (n-1)
    if case["family"] == "reset":
        small = QuantumCircuit(2)
        small.h(0)
        small.cx(0, 1)
        small.reset(0)
        probabilities = DensityMatrix.from_instruction(small).probabilities()
        np.testing.assert_allclose(probabilities, [.5, 0, .5, 0], atol=1e-12, rtol=0)
        return {low + "/" + low: float(probabilities[0]), high + "/" + high: float(probabilities[2])}
    # Orthogonal measurement projectors applied to H|0>, then branch X and reset.
    probabilities = Statevector.from_label("+").probabilities()
    return {low + "/" + low: float(probabilities[0]),
            high + "/" + high[:-1] + "1": float(probabilities[1])}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("core", type=Path)
    parser.add_argument("kernel", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--repeats", type=int, default=5, choices=range(3, 9))
    args = parser.parse_args()
    frozen = Path(__file__).with_name("fixtures.v1.json")
    corpus = json.loads(frozen.read_bytes())
    hash_file = lambda path: hashlib.sha256(path.read_bytes()).hexdigest()
    sdk = QuellClient(args.core, expected_sha256=hash_file(args.core))
    try:
        import qiskit_aer
        from qiskit import transpile
        aer = qiskit_aer.AerSimulator(method="statevector", precision="double",
                                       max_parallel_threads=1, max_parallel_experiments=1)
        aer_status = {"status":"AVAILABLE", "version":qiskit_aer.__version__}
    except ImportError as exc:
        aer = None
        aer_status = {"status":"BLOCKED_EXTERNAL", "reason":str(exc)}
    versions = {name:metadata.version(name) for name in ("magnobit-quell-sdk", "qiskit", "numpy")}
    rows = []
    for case in corpus["cases"]:
        fields = {key:case[key] for key in ("static","source","shots","seed","bindings")}
        # Independent exact checks use the static pre-measurement state.
        exact, _ = child([str(args.kernel)], dict(fields, repeat=1, exact=True))
        for item, binding in zip(exact["rows"], case["bindings"], strict=True):
            if case["static"]:
                expected = Statevector.from_instruction(reference(case,binding)).data
                array = np.asarray(item.pop("amplitudes"))
                item["exact_state_l2"] = exact_state(expected, array[:,0]+1j*array[:,1])
        # Kernel-only baseline with static terminal sampling or dynamic trajectories.
        kernel, kernel_usage = child([str(args.kernel)], dict(fields, repeat=args.repeats))
        # Matched batch: preserve SDK classical capture and compare counts with the SDK.
        batch, batch_usage = child([str(args.kernel)], dict(fields, repeat=args.repeats, capture=True))
        sdk_rows, aer_rows = [], []
        for i in range(args.repeats):
            for j,binding in enumerate(case["bindings"]):
                request = dict(operation="run", schema="quell-sdk-v1", timeout_ms=30000,
                               **{k:case[k] for k in ("source","shots","seed")}, bindings=binding)
                start = perf_counter_ns()
                result = sdk.run(case["source"], shots=case["shots"], seed=case["seed"], bindings=binding)
                end_to_end = perf_counter_ns()-start
                wire, usage = child([str(args.core),"sdk"], request)
                matched = batch["rows"][i*len(case["bindings"])+j]
                assert result["counts"] == wire["data"]["counts"] == matched["counts"], case["id"]
                assert result["joint_readout_counts"] == wire["data"]["joint_readout_counts"] == matched["joint_counts"], case["id"]
                assert result["seed"] == case["seed"] and result["engine"] == "local-statevector"
                core = result["timings_ns"]
                sdk_rows.append(dict(sdk_wall_ns=end_to_end,
                                     sdk_outside_portable_run_ns=end_to_end-core["end_to_end"],
                                     core_phases=core, wire_usage=usage, counts=result["counts"],
                                     joint_counts=result["joint_readout_counts"]))
                if aer is not None and case["static"]:
                    circuit = reference(case,binding)
                    expected = Statevector.from_instruction(circuit).data
                    circuit.save_statevector()
                    start = perf_counter_ns()
                    compiled = transpile(circuit,aer,optimization_level=0,seed_transpiler=42)
                    compile_ns = perf_counter_ns()-start
                    start = perf_counter_ns()
                    execution = aer.run(compiled).result()
                    elapsed = perf_counter_ns()-start
                    aer_rows.append(dict(compile_ns=compile_ns, execution_wall_ns=elapsed,
                                         exact_state_l2=exact_state(expected, np.asarray(execution.get_statevector()))))
        correctness = {}
        if not case["static"]:
            expected = dynamic_reference(case)
            counts = sdk_rows[0]["joint_counts"]
            assert set(counts) == set(expected), (case["id"], counts, expected)
            tv = sum(abs(counts[k]/case["shots"]-v) for k,v in expected.items())/2
            assert tv <= .375, (case["id"], tv)
            correctness = dict(joint_reference=expected, fixed_seed_joint_tv=tv)
        rows.append(dict(id=case["id"], exact=exact["rows"], kernel=kernel, kernel_usage=kernel_usage,
                         matched_batch=batch, matched_batch_usage=batch_usage,
                         sdk=sdk_rows, aer=aer_rows, dynamic_reference=correctness))
        print(case["id"], "PASS", flush=True)
    try:
        sdk.run("X 16\nMEASURE\n", seed="1")
    except UnsupportedCapability:
        unsupported = "17-qubit SDK request rejected"
    else:
        raise AssertionError("unqualified execution")
    args.output.write_text(json.dumps(dict(schema="quell-cpu-m1-evidence-v1", versions=versions,
        platform=platform.platform(), cpu_affinity=sorted(os.sched_getaffinity(0)),
        python=platform.python_version(), fixture_sha256=hash_file(frozen), core_sha256=hash_file(args.core),
        kernel_sha256=hash_file(args.kernel), capabilities=sdk.capabilities(), repeats=args.repeats,
        python_peak_rss_bytes=resource.getrusage(resource.RUSAGE_SELF).ru_maxrss*1024,
        engine="local-statevector", aer=aer_status, unsupported=unsupported, rows=rows),indent=2)+"\n",encoding="utf-8")


if __name__ == "__main__":
    main()
