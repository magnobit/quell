"""Call the versioned Stage 2 JSON CLI boundary with Python's standard library."""
import json
import math
from pathlib import Path
import subprocess
import sys
import tempfile

def main():
    request = {"action": "evaluate", "code": "PARAM theta : angle\nobservable z = Z(0)\nRY theta 0\n",
               "parameter_sets": [{"theta": 0.4}], "observables": ["z"], "method": "reverse-adjoint"}
    with tempfile.TemporaryDirectory() as folder:
        path = Path(folder) / "request.json"
        path.write_text(json.dumps(request), encoding="ascii")
        out = subprocess.check_output([sys.argv[1], "stage2", str(path)], timeout=30, text=True)
    result = json.loads(out)
    if result["schema_version"] != "quell-stage2-v1":
        raise RuntimeError("incompatible Quell response")
    point = result["data"][0]
    assert abs(point["expectations"]["z"] - math.cos(0.4)) < 1e-9
    assert abs(point["gradients"]["z"]["gradient"]["theta"] + math.sin(0.4)) < 1e-9
    print(json.dumps(point))
    with tempfile.TemporaryDirectory() as folder:
        source = Path(folder) / "rotation.quell"
        source.write_text(request["code"], encoding="ascii")
        flags = ["--parameters", json.dumps({"theta": 0.4}), "--observable", "z", "--seed", "42"]
        plan = json.loads(subprocess.check_output([sys.argv[1], "portable", "plan", str(source), *flags], text=True, timeout=30))
        path = Path(folder) / "plan.json"
        path.write_text(json.dumps(plan), encoding="utf-8")
        run = json.loads(subprocess.check_output([sys.argv[1], "portable", "run", str(source), "--plan-file", str(path)], text=True, timeout=30))
        assert run["actual_engine"] == "local-statevector"
        assert abs(run["expectations"]["z"] - math.cos(0.4)) < 1e-9
        assert run["source_hash"] == plan["source_hash"]
        print(json.dumps({"portable_result": run["result_id"], "z": run["expectations"]["z"]}))

if __name__ == "__main__":
    main()
