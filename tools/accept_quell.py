"""Verify and exercise a Quell archive on the matching OS and architecture."""
import argparse
import hashlib
import json
import math
import os
from pathlib import Path
import platform
import re
import subprocess
import tempfile
import tarfile
import zipfile


def sha(data):
    return hashlib.sha256(data).hexdigest()


def require(condition, message):
    if not condition:
        raise SystemExit(message)


def acceptable(names, expected):
    names = list(names)
    required = set(names) - {"THIRD_PARTY_NOTICES.txt"}
    return len(names) == len(set(names)) and required == expected


def unpack(path, expected):
    if path.suffix == ".zip":
        with zipfile.ZipFile(path) as archive:
            entries = archive.infolist()
            require(acceptable((item.filename for item in entries), expected),
                    "unexpected ZIP contents")
            return {item.filename: archive.read(item) for item in entries}
    with tarfile.open(path) as archive:
        entries = archive.getmembers()
        require(acceptable((item.name for item in entries), expected)
                and all(item.isfile() for item in entries), "unexpected tar contents")
        return {item.name: archive.extractfile(item).read() for item in entries}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("distribution", type=Path)
    args = parser.parse_args()
    system = platform.system().lower()
    machine = platform.machine().lower()
    arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(machine)
    require(arch, f"unsupported host architecture: {machine}")
    target = f"{system}/{arch}"
    suffix = ".zip" if system == "windows" else ".tar.gz"
    pattern = rf"([a-f0-9]{{64}})  (quell_[a-f0-9]{{12}}_{system}_{arch}{re.escape(suffix)})"
    entries = re.findall(pattern, (args.distribution / "SHA256SUMS").read_text(), re.MULTILINE)
    require(len(entries) == 1, f"expected one checksum for {target}")
    checksum, name = entries[0]
    archive = args.distribution / name
    require(sha(archive.read_bytes()) == checksum, "archive checksum mismatch")
    executable = "quell.exe" if system == "windows" else "quell"
    entries = unpack(archive, {executable, "LICENSE", "INSTALL.md", "bell.quell", "BUILD.json"})
    metadata = json.loads(entries["BUILD.json"])
    require(metadata["schema"] == "quell-distribution-v1" and metadata["target"] == target
            and metadata["signature"] == "unsigned" and metadata["cgo_enabled"] is False,
            "unexpected build metadata")
    notices = entries.get("THIRD_PARTY_NOTICES.txt")
    if notices is not None or "notices_sha256" in metadata:
        require(notices and sha(notices) == metadata.get("notices_sha256"), "invalid third-party notices")
    source = metadata["source_sha256"]
    require(re.fullmatch(r"[a-f0-9]{64}", source) and name.startswith(f"quell_{source[:12]}_")
            and re.fullmatch(r"[a-f0-9]{40}", metadata["source_base"]), "invalid source identity")
    require(sha(entries[executable]) == metadata["binary_sha256"], "binary checksum mismatch")
    require(all(entries[item].strip() for item in ("LICENSE", "INSTALL.md")), "missing release notices")

    with tempfile.TemporaryDirectory(prefix="quell-accept-") as folder:
        root = Path(folder)
        install = root / "install"
        install.mkdir()
        for entry, contents in entries.items():
            (install / entry).write_bytes(contents)
        binary = install / executable
        binary.chmod(0o755)
        home = root / "home"
        home.mkdir()
        env = {name: os.environ[name] for name in ("SystemRoot", "WINDIR") if name in os.environ}
        env.update(PATH="", HOME=str(home), USERPROFILE=str(home), APPDATA=str(home),
                   LOCALAPPDATA=str(home), TMP=str(root), TEMP=str(root), TMPDIR=str(root))

        def run(*args, cwd=root):
            result = subprocess.run([str(binary), *args], cwd=cwd, env=env, text=True,
                                    capture_output=True, encoding="utf-8", timeout=60)
            require(result.returncode == 0, f"{args}: {result.stdout}{result.stderr}")
            print(f"PASS {' '.join(args)}", flush=True)
            return result.stdout

        version = run("version", "--verbose")
        require("language: 0.10.0" in version and "ir: quell-ir-v1" in version, version)
        bell = str(install / "bell.quell")
        run("compile", bell, "--target", "openqasm", "--output", "bell.qasm")
        require("OPENQASM" in (root / "bell.qasm").read_text(), "missing compiled OpenQASM")
        run("run", bell, "--backend", "local", "--shots", "64")
        portable = json.loads(run("portable", "plan", bell, "--seed", "42", "--shots", "1024",
                                  "--variant", "local-statevector/directed-ring-5"))
        require(portable["schema"] == "quell-portable-plan-v1"
                and portable["variants"][1]["compatibility"]["status"] == "requires_lowering",
                "invalid portable plan")
        plan_path = root / "bell-plan.json"
        plan_path.write_text(json.dumps(portable), encoding="utf-8")
        replay = json.loads(run("portable", "run", bell, "--plan-file", str(plan_path), "--variant-index", "1"))
        require(replay["actual_engine"] == "local-statevector" and replay["seed"] == 42
                and replay["counts"] == {"00": 523, "11": 501}, "portable seeded replay mismatch")
        gpu_contract = json.loads(run("portable", "check", bell, "--engine", "cuquantum"))
        require(gpu_contract["engine"]["processor"] == "gpu"
                and gpu_contract["engine"]["target"] == "cutensornet-cupy"
                and gpu_contract["verification"] == "compiler_checked",
                "invalid cuQuantum software contract")
        rotation = root / "rotation.quell"
        rotation.write_text("PARAM theta : angle\nobservable energy = Z(0)\nRY theta 0\n", encoding="ascii")
        bound = json.loads(run("portable", "run", str(rotation), "--parameters", '{"theta":0.4}',
                              "--observable", "energy", "--seed", "42", "--shots", "128"))
        require(abs(bound["expectations"]["energy"]-math.cos(.4)) < 1e-10,
                "installed static parameter/observable result mismatch")
        hybrid = json.loads(run("portable", "hybrid", str(rotation), "--parameters", '{"theta":0.4}',
                               "--observable", "energy", "--max-evaluations", "80"))
        require(hybrid["actual_engine"] == "local-statevector"
                and hybrid["optimization"]["value"] < -.99999
                and len(hybrid["evaluations"]) == hybrid["optimization"]["evaluations"],
                "installed hybrid application failed")
        contracts = json.loads(run("portable", "engines"))
        require(len(contracts) >= 7 and all(row["status"] == "NOT_PROBED" for row in contracts),
                "engine catalog incorrectly claimed live certification")
        classical_source = root / "classical.quell"
        classical_source.write_text("X 0\nCNOT 0 1\nMEASURE 0 -> c[1]\nRESET 0\nRESET 1\n", encoding="ascii")
        classical = json.loads(run("portable", "run", str(classical_source), "--shots", "64", "--seed", "42",
                                   "--classical-registers", '{"flag":[1],"other":[0]}'))
        require(classical["counts"] == {"00": 64} and classical["classical_readouts"]["flag"] == {"1": 64}
                and classical["classical_readouts"]["other"] == {"0": 64}
                and classical["joint_readout_counts"] == {"00/10": 64}, "classical records did not survive reset")
        run("init", "app")
        project = root / "app"
        run("check", ".", cwd=project)
        run("test", ".", "--json", cwd=project)
        run("fmt", "--check", ".", cwd=project)
        run("build", "--output", "app.json", cwd=project)
        artifact = json.loads((project / "app.json").read_text(encoding="utf-8"))
        require(artifact["schema_version"] == "quell-app-v1"
                and sha(artifact["code"].encode()) == artifact["sha256"], "invalid build artifact")
    print(f"PASS {target} {checksum}")


if __name__ == "__main__":
    main()
