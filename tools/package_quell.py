"""Build unsigned, offline CLI archives from one hashed local source snapshot."""
import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
TARGETS = ("windows/amd64", "linux/amd64", "linux/arm64", "darwin/arm64", "darwin/amd64")


def sha(data):
    return hashlib.sha256(data).hexdigest()


def archive(path, contents):
    if path.suffix == ".zip":
        with zipfile.ZipFile(path, "x", compression=zipfile.ZIP_DEFLATED) as out:
            for name, (data, mode) in contents.items():
                entry = zipfile.ZipInfo(name)
                entry.external_attr = mode << 16
                entry.compress_type = zipfile.ZIP_DEFLATED
                out.writestr(entry, data)
    else:
        with path.open("xb") as raw, gzip.GzipFile(filename="", fileobj=raw, mode="wb", mtime=0) as stream:
            with tarfile.open(fileobj=stream, mode="w") as out:
                for name, (data, mode) in contents.items():
                    entry = tarfile.TarInfo(name)
                    entry.size, entry.mode = len(data), mode
                    out.addfile(entry, io.BytesIO(data))


def third_party_notices(snapshot, env, build_info):
    """Collect the license texts shipped with the Go toolchain and linked modules."""
    goroot = Path(subprocess.check_output(["go", "env", "GOROOT"], cwd=snapshot,
                                          env=env, text=True).strip())
    sections = [("Go toolchain and standard library", goroot / "LICENSE")]
    for line in build_info:
        fields = line.split()
        if not fields or fields[0] != "dep":
            continue
        path, version = fields[1:3]
        directory = Path(subprocess.check_output(
            ["go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}", f"{path}@{version}"],
            cwd=snapshot, env=env, text=True).strip())
        files = sorted(file for file in directory.iterdir() if file.is_file()
                       and file.stem.upper() in {"LICENSE", "NOTICE", "COPYING"})
        if not any(file.stem.upper() in {"LICENSE", "COPYING"} for file in files):
            raise SystemExit(f"missing upstream license for {path}@{version}")
        sections.extend((f"{path}@{version} {file.name}", file) for file in files)
    return b"".join(f"===== {label} =====\n".encode() + file.read_bytes() + b"\n\n"
                    for label, file in sections)


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("output", type=Path)
    cli.add_argument("--target", choices=TARGETS, action="append")
    args = cli.parse_args()
    args.output.mkdir(parents=True, exist_ok=False)
    listed = subprocess.check_output(
        ["git", "ls-files", "-z", "--cached", "--others", "--exclude-standard"], cwd=ROOT)
    revision = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip()
    digest = hashlib.sha256()
    with tempfile.TemporaryDirectory(prefix="quell-package-") as tmp:
        snapshot = Path(tmp) / "source"
        snapshot.mkdir()
        for name in sorted(set(listed.decode("utf-8").split("\0")) - {""}):
            src = ROOT / name
            if src.is_symlink():
                raise SystemExit(f"snapshot refuses symlink: {name}")
            if not src.is_file():
                continue
            data = src.read_bytes()
            digest.update(name.encode() + b"\0" + hashlib.sha256(data).digest())
            dst = snapshot / name
            dst.parent.mkdir(parents=True, exist_ok=True)
            dst.write_bytes(data)
        env = dict(os.environ, CGO_ENABLED="0", GOWORK="off", GOFLAGS="", GOEXPERIMENT="")
        subprocess.run(["go", "mod", "verify"], cwd=snapshot, env=env, check=True)
        modules = subprocess.check_output(["go", "list", "-mod=readonly", "-m", "all"], cwd=snapshot, env=env, text=True)
        if " => " in modules:
            raise SystemExit("packaging refuses module replacements")
        checksums = []
        for target in args.target or TARGETS:
            system, arch = target.split("/")
            name = "quell.exe" if system == "windows" else "quell"
            output = Path(tmp) / name
            flags = ["-mod=readonly", "-trimpath", "-buildvcs=false"]
            subprocess.run(["go", "build", *flags, "-o", str(output), "./cmd/quell"],
                           cwd=snapshot, env=dict(env, GOOS=system, GOARCH=arch, GOAMD64="v1", GOARM64="v8.0"), check=True)
            binary = output.read_bytes()
            build_info = subprocess.check_output(
                ["go", "version", "-m", str(output)], env=env, text=True).splitlines()[1:]
            notices = third_party_notices(snapshot, env, build_info)
            metadata = {
                "schema": "quell-distribution-v1", "source_base": revision, "source_sha256": digest.hexdigest(),
                "target": target, "flags": flags, "cgo_enabled": False, "signature": "unsigned",
                "binary_sha256": sha(binary), "modules": modules.splitlines(),
                "build_info": build_info, "notices_sha256": sha(notices),
            }
            suffix = ".zip" if system == "windows" else ".tar.gz"
            path = args.output / f"quell_{digest.hexdigest()[:12]}_{system}_{arch}{suffix}"
            archive(path, {name: (binary, 0o755), "LICENSE": ((snapshot / "LICENSE").read_bytes(), 0o644),
                           "INSTALL.md": ((snapshot / "docs/QUELL_STAGE3_INSTALL.md").read_bytes(), 0o644),
                           "bell.quell": ((snapshot / "examples/bell.quell").read_bytes(), 0o644),
                           "THIRD_PARTY_NOTICES.txt": (notices, 0o644),
                           "BUILD.json": (json.dumps(metadata, indent=2).encode(), 0o644)})
            checksums.append(f"{sha(path.read_bytes())}  {path.name}")
            print(target, path.name, flush=True)
        (args.output / "SHA256SUMS").write_text("\n".join(checksums) + "\n", encoding="ascii")


if __name__ == "__main__":
    main()
