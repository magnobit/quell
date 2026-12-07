"""Build platform wheels of quell_sdk that bundle the quell executable.

With a bundled executable, `pip install magnobit-quell-sdk` is the only
step: QuellClient() finds quell_sdk/bin/quell(.exe) automatically.

    python tools/build_wheel.py                      # this machine's platform
    python tools/build_wheel.py --all                # every supported platform
    python tools/build_wheel.py --quell path/to/quell --platform linux/amd64

Cross-compiles with the local Go toolchain (CGO disabled, so binaries are
static). Run from the python/ directory of the Quell repository.
"""

from __future__ import annotations

import argparse
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent.parent  # python/
REPO = HERE.parent
# Go (GOOS/GOARCH) -> wheel platform tag. Go binaries are static on Linux and
# Go 1.25 needs macOS 12 or newer.
PLATFORMS = {
    "linux/amd64": "manylinux2014_x86_64",
    "linux/arm64": "manylinux2014_aarch64",
    "darwin/amd64": "macosx_12_0_x86_64",
    "darwin/arm64": "macosx_12_0_arm64",
    "windows/amd64": "win_amd64",
    "windows/arm64": "win_arm64",
}


def host_platform() -> str:
    goos = {"win32": "windows", "darwin": "darwin"}.get(sys.platform, "linux")
    machine = platform.machine().lower()
    goarch = "arm64" if machine in ("arm64", "aarch64") else "amd64"
    return f"{goos}/{goarch}"


def build_binary(target: str, out: Path) -> None:
    goos, goarch = target.split("/")
    env = dict(os.environ, CGO_ENABLED="0", GOOS=goos, GOARCH=goarch)
    subprocess.run(["go", "build", "-trimpath", "-ldflags=-s -w", "-o", str(out), "./cmd/quell"],
                   cwd=REPO, env=env, check=True)


def build_wheel(target: str, binary: Path | None, dist: Path) -> Path:
    name = "quell.exe" if target.startswith("windows/") else "quell"
    with tempfile.TemporaryDirectory() as tmp:
        stage = Path(tmp) / "python"
        shutil.copytree(HERE, stage, ignore=shutil.ignore_patterns(
            "build", "dist", "*.egg-info", "__pycache__", "notebooks", "bin"))
        bindir = stage / "src" / "quell_sdk" / "bin"
        bindir.mkdir()
        exe = bindir / name
        if binary is not None:
            shutil.copy2(binary, exe)
        else:
            build_binary(target, exe)
        exe.chmod(0o755)
        raw = Path(tmp) / "raw"
        subprocess.run([sys.executable, "-m", "pip", "wheel", "--no-deps", "-w", str(raw), str(stage)],
                       check=True)
        (wheel,) = raw.glob("*.whl")
        # The wheel holds a native program: retag it for its platform.
        subprocess.run([sys.executable, "-m", "wheel", "tags", "--remove",
                        "--python-tag", "py3", "--abi-tag", "none",
                        "--platform-tag", PLATFORMS[target], str(wheel)], check=True)
        (tagged,) = raw.glob("*.whl")
        dist.mkdir(parents=True, exist_ok=True)
        final = dist / tagged.name
        shutil.copy2(tagged, final)
        return final


def main() -> None:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--platform", action="append", choices=sorted(PLATFORMS),
                    help="GOOS/GOARCH to build (repeatable); default: this machine")
    ap.add_argument("--all", action="store_true", help="build every supported platform")
    ap.add_argument("--quell", type=Path, help="use this prebuilt executable (one platform only)")
    ap.add_argument("--dist", type=Path, default=HERE / "dist")
    args = ap.parse_args()
    targets = sorted(PLATFORMS) if args.all else (args.platform or [host_platform()])
    if args.quell and len(targets) != 1:
        ap.error("--quell needs exactly one --platform")
    for target in targets:
        print(build_wheel(target, args.quell, args.dist))


if __name__ == "__main__":
    main()
