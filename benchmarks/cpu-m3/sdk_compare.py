"""Replay the original and optimized SDK against the frozen M1 fixture corpus."""
import argparse
from hashlib import sha256
import json
import os
from pathlib import Path
from statistics import median
import subprocess
import tempfile
from time import perf_counter_ns

import numpy as np
from qiskit import QuantumCircuit
from qiskit.quantum_info import Statevector
from quell_sdk import QuellClient

CASES = {"bell-4", "bell-8", "ghz-8", "qft-16", "rotation-16", "feed_forward-16"}
SEED = "9007199254740993"
ASYMMETRIC = "X 7\nH 0\nCNOT 0 2\nMEASURE 7 0 -> c[1] c[5]\n"


def digest(path):
    return sha256(path.read_bytes()).hexdigest()


def call(binary, request):
    with tempfile.TemporaryFile() as stdin, tempfile.TemporaryFile() as stdout:
        stdin.write(json.dumps(request).encode())
        stdin.seek(0)
        start = perf_counter_ns()
        with subprocess.Popen([str(binary), "sdk"], stdin=stdin, stdout=stdout) as child:
            _, status, usage = os.wait4(child.pid, 0)
            child.returncode = os.waitstatus_to_exitcode(status)
            assert child.returncode == 0, child.returncode
        wall = perf_counter_ns() - start
        stdout.seek(0)
        return json.load(stdout), wall, usage.ru_maxrss * 1024


def main():
    p = argparse.ArgumentParser(description=__doc__)
    for arg in ("baseline", "optimized", "out"):
        p.add_argument(arg, type=Path)
    args = p.parse_args()
    fixture_path = Path(__file__).resolve().parent.parent / "cpu-m1/fixtures.v1.json"
    old = json.loads(fixture_path.with_name("raw-go.json").read_bytes())
    assert digest(fixture_path) == old["fixture_sha256"]
    assert digest(args.baseline) == old["core_sha256"]
    binaries = [args.baseline, args.optimized]
    identities = [QuellClient(path, expected_sha256=digest(path)).capabilities() for path in binaries]
    circuit = QuantumCircuit(8)
    circuit.x(7)
    circuit.h(0)
    circuit.cx(0, 2)
    asym_prob = Statevector.from_instruction(circuit).probabilities_dict()
    assert set(asym_prob) == {"10000101", "10000000"}
    assert np.allclose(list(asym_prob.values()), [.5, .5], atol=1e-12, rtol=0)
    asym_joint = {q + "/" + ("00100010" if q[-1] == "1" else "00000010"): p
                  for q, p in asym_prob.items()}
    cases = [c for c in json.loads(fixture_path.read_bytes())["cases"] if c["id"] in CASES]
    cases.append(dict(id="asymmetric-8", source=ASYMMETRIC, bindings=[{}]))
    rows = []
    for case in cases:
        for shots in (1, 4, 16):
            request = dict(schema="quell-sdk-v1", operation="run", timeout_ms=30000,
                           source=case["source"], shots=shots, seed=SEED, bindings=case["bindings"][0])
            # These isolated process checks supplement the nine-pair in-process gate.
            for i in range(3):
                outcomes = []
                samples = []
                for lane in (i % 2, (i + 1) % 2):
                    response, wall, rss = call(binaries[lane], request)
                    data = response["data"]
                    timing = data.pop("timings_ns")
                    outcomes.append(data)
                    samples.append(dict(index=lane, wall_ns=wall, lifetime_peak_rss_bytes=rss, phases_ns=timing))
                a, b = outcomes
                assert a == b and a["seed"] == SEED and sum(a["counts"].values()) == shots
                if case["id"] == "asymmetric-8":
                    assert set(a["joint_readout_counts"]) <= set(asym_joint)
                if shots == 16 and case["id"] != "asymmetric-8":
                    ref = next(x for x in old["rows"] if x["id"] == case["id"])
                    assert a["joint_readout_counts"] == ref["sdk"][0]["joint_counts"]
                rows.append(dict(case=case["id"], shots=shots, trial=i, result=a, samples=samples))
        print(case["id"], "PASS", flush=True)
    for path in binaries:
        bad, _, _ = call(path, dict(schema="quell-sdk-v1", operation="run", timeout_ms=30000,
                                    source="X 16\nMEASURE\n", shots=4, seed=SEED))
        assert bad["error"]["code"] == "unsupported" and "data" not in bad
    qft = next(c for c in cases if c["id"] == "qft-16")
    cancellation = []
    for binary in binaries:
        timed, wall, _ = call(binary, dict(schema="quell-sdk-v1", operation="run", timeout_ms=2,
                                         source=qft["source"], shots=16, seed=SEED))
        assert timed["error"]["code"] == "timeout" and "data" not in timed
        cancellation.append({"wall_ns": wall, "response": timed})
    with tempfile.TemporaryDirectory() as directory:
        source_path = Path(directory) / "portable fixture.quell"
        source_path.write_text(ASYMMETRIC, encoding="utf-8")
        command = [str(args.optimized), "portable", "run", str(source_path), "--engine", "local-statevector",
                   "--shots", "4", "--seed", SEED, "--classical-registers",
                   json.dumps({"c": list(range(8))})]
        portable = json.loads(subprocess.check_output(command, timeout=30))
        assert portable["execution_method"] == "statevector-terminal-prefix-reuse"
        expected = next(r["result"] for r in rows if r["case"]=="asymmetric-8" and r["shots"]==4)
        assert portable["result_id"]==expected["result_id"]
        assert portable["joint_readout_counts"]==expected["joint_readout_counts"]
        rejected = subprocess.run(command+["--memory-bytes", "1024"], timeout=30, capture_output=True)
        assert rejected.returncode != 0 and b"budget" in rejected.stderr
    args.out.write_text(json.dumps(dict(schema="quell-cpu-m3-sdk-evidence-v1",
        binaries=identities, fixture_sha256=digest(fixture_path), seed=SEED,
        asymmetric_reference=asym_joint, deadline_probes=cancellation, portable=portable,
        insufficient_memory_diagnostic=rejected.stderr.decode(), rows=rows),indent=2)+"\n",encoding="utf-8")


if __name__=="__main__":
    main()
