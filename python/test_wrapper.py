"""Compare a packaged wrapper executable with the exact local core it forwards to."""
import argparse
import hashlib
import json
from pathlib import Path
import subprocess

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("wrapper", type=Path)
parser.add_argument("core", type=Path)
args = parser.parse_args()
core = args.core.resolve()
with core.open("rb") as binary:
    digest = hashlib.file_digest(binary, "sha256").hexdigest()

direct = [str(core), "sdk"]
wrapper = [str(args.wrapper.resolve()), "sdk", "--core", str(core), "--sha256", digest]
probes = [
    dict(operation="capabilities"),
    dict(operation="convert", source="H 0\n"),
    dict(operation="run", source="H 0\nMEASURE\n", seed="9007199254740993", shots=32),
    dict(operation="convert", source="X 0\nASSERT c[0]==0\n"),
]

for probe in probes:
    request = json.dumps(dict(schema="quell-sdk-v1", timeout_ms=15000, **probe)).encode()
    responses = []
    for command in (direct, wrapper):
        response = json.loads(subprocess.check_output(command, input=request, timeout=20))
        data = response.get("data", {})
        for key in ("exporter_ns", "timings_ns"):
            data.pop(key, None)
        response.get("error", {}).get("details", {}).pop("exporter_ns", None)
        responses.append(response)
    assert responses[0] == responses[1], probe
    if "ASSERT" in probe.get("source", ""):
        assert responses[0]["error"]["code"] == "unsupported"
    else:
        assert "data" in responses[0]

bad = subprocess.run(wrapper[:-1] + ["0" * 64], input=b"{}", capture_output=True, timeout=20)
assert bad.returncode != 0 and b"--sha256" in bad.stderr
print("PASS wrapper capabilities, conversion, execution, typed rejection and wrong pin")
