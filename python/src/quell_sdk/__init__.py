"""Typed local client for the versioned Quell CLI transport."""

from dataclasses import dataclass
import hashlib
from importlib.metadata import PackageNotFoundError, version
import json
from math import isfinite
import os
from pathlib import Path
import shutil
import subprocess
import sys
from threading import Event
import time
from typing import Any, Mapping, NotRequired, TypedDict, cast

from importlib.metadata import PackageNotFoundError as _NoDist, version as _dist_version
from .circuit import Circuit, QuellBuildError

try:
    __version__ = _dist_version("magnobit-quell-sdk")
except _NoDist:  # running from a source checkout
    __version__ = "0.2.0"
from .pauli import I, PauliSum, X, Y, Z, lowering, number, raising

SCHEMA = "quell-sdk-v1"
LANGUAGE_VERSIONS = ("0.10.0", "0.11.0")
ENGINES = ("local-statevector", "density-matrix", "tensor-network", "stabilizer")
CONVERSION_SCHEMA = "quell-stage7a-conversion-v1"


class QuellError(Exception):
    def __init__(self, message: str, details: object = None):
        super().__init__(message)
        self.details = details


class InvalidInput(QuellError): ...
class UnsupportedCapability(QuellError): ...
class IncompatibleExecutable(QuellError): ...
class RuntimeUnavailable(QuellError): ...
class ExecutionCanceled(QuellError): ...
class ExecutionTimeout(QuellError): ...


class Capabilities(TypedDict):
    language: str
    ir: str
    compiler: str
    cli_version: str
    build: dict[str, str]
    identity: dict[str, Any]
    operations: list[str]
    targets: list[str]
    engines: list[str]
    conversion_schema: str


class Validation(TypedDict):
    qubits: int
    parameters: list[str] | None
    warnings: list[str] | None


class Verification(TypedDict):
    status: str
    method: str
    original_ir: str
    candidate_ir: str
    tolerance: float
    maximum_error: float
    basis_inputs: int
    assumptions: list[str] | None
    backend: NotRequired[str]
    backend_version: NotRequired[str]
    classical_bits: NotRequired[int]


class Conversion(TypedDict):
    schema: str
    source_format: str
    target_format: str
    compiler: str
    qasm: str
    source_hash: str
    output_hash: str
    replay_id: str
    wire_mapping: NotRequired[list[int]]
    classical_mapping: NotRequired[list[int]]
    steps: list[str]
    verification: str
    ir_verification: NotRequired[Verification]
    features: dict[str, str]
    exporter_ns: int
    bindings: NotRequired[dict[str, float]]
    identity: dict[str, Any]


class Execution(TypedDict):
    counts: dict[str, int]
    classical_readouts: dict[str, dict[str, int]] | None
    joint_readout_counts: dict[str, int] | None
    probabilities: list[float] | None
    seed: str
    seed_generated: bool
    engine: str
    target: str
    result_id: str
    source_hash: str
    timings_ns: dict[str, int]
    execution_method: NotRequired[str]


@dataclass(frozen=True)
class Program:
    source: str


class Sample(TypedDict):
    counts: dict[str, int]
    probabilities: NotRequired[list[float]]
    expectations: dict[str, float] | None
    engine: str
    method: NotRequired[str]
    seed: str
    seed_generated: bool
    qubits: int
    source_hash: str


class Minimum(TypedDict):
    observable: str
    value: float
    parameters: dict[str, float]
    evaluations: int
    iterations: int
    converged: bool
    reason: str
    history: list[float] | None
    optimizer: str


def find_executable() -> Path:
    """Locate the quell program: $QUELL_EXECUTABLE, then a copy bundled in
    this package (wheels built with tools/build_wheel.py), then PATH."""
    name = "quell.exe" if sys.platform == "win32" else "quell"
    candidates = []
    if os.environ.get("QUELL_EXECUTABLE"):
        candidates.append(Path(os.environ["QUELL_EXECUTABLE"]))
    candidates.append(Path(__file__).resolve().parent / "bin" / name)
    found = shutil.which("quell")
    if found:
        candidates.append(Path(found))
    for candidate in candidates:
        if candidate.is_file():
            return candidate
    raise RuntimeUnavailable(
        "Quell executable not found: install a wheel that bundles it, put `quell` on PATH, "
        "or set QUELL_EXECUTABLE")


def _sha(raw: bytes) -> str:
    return "sha256:" + hashlib.sha256(raw).hexdigest()


class QuellClient:
    """Talk to a local Quell executable (found automatically when omitted)
    and optionally require its exact hash."""

    def __init__(self, executable: str | Path | None = None, *, timeout: float = 30,
                 expected_sha256: str | None = None):
        if executable is None:
            executable = find_executable()
        if type(timeout) not in (int, float) or not isfinite(timeout) or not 0.001 <= timeout <= 120:
            raise InvalidInput("timeout must be between 0.001 and 120 seconds")
        self._executable = Path(executable).resolve()
        self._timeout = timeout
        try:
            with self._executable.open("rb") as file:
                self._binary_hash = "sha256:" + hashlib.file_digest(file, "sha256").hexdigest()
            self._file_stat = self._executable.stat()
        except OSError as exc:
            raise RuntimeUnavailable(f"Quell executable unavailable: {self._executable}") from exc
        if expected_sha256 is not None and self._binary_hash.removeprefix("sha256:") != expected_sha256.removeprefix("sha256:"):
            raise IncompatibleExecutable("Quell executable hash does not match the pin")
        info = self._request("capabilities")
        if (info.get("language") not in LANGUAGE_VERSIONS or (info.get("ir"), info.get("compiler"),
                info.get("conversion_schema")) != ("quell-ir-v1", "quell-compiler-v1", CONVERSION_SCHEMA)):
            raise IncompatibleExecutable("incompatible Quell language, IR, compiler, or conversion schema")
        identity = info.get("identity")
        if not isinstance(identity, dict) or identity.get("binary_hash") != self._binary_hash:
            raise IncompatibleExecutable("core identity does not match the selected executable")
        self._capabilities = info

    def _request(self, operation: str, *, cancel: Event | None = None, **fields: Any) -> dict[str, Any]:
        if cancel is not None and cancel.is_set():
            raise ExecutionCanceled("execution canceled")
        try:
            raw = json.dumps(dict(schema=SCHEMA, operation=operation,
                                  timeout_ms=int(self._timeout * 1000), **fields),
                             ensure_ascii=False, allow_nan=False).encode()
        except (TypeError, ValueError) as exc:
            raise InvalidInput(str(exc)) from exc
        if len(raw) > 1 << 20:
            raise InvalidInput("request exceeds 1 MiB")
        deadline = time.monotonic() + self._timeout
        try:
            stat = self._executable.stat()
            if (stat.st_size, stat.st_mtime_ns, stat.st_ino) != (
                    self._file_stat.st_size, self._file_stat.st_mtime_ns, self._file_stat.st_ino):
                raise IncompatibleExecutable("executable changed since client initialization")
            with subprocess.Popen([str(self._executable), "sdk"], stdin=subprocess.PIPE,
                                  stdout=subprocess.PIPE, stderr=subprocess.PIPE) as child:
                payload = raw
                try:
                    while True:
                        if cancel is not None and cancel.is_set():
                            raise ExecutionCanceled("execution canceled")
                        remaining = deadline - time.monotonic()
                        if remaining <= 0:
                            raise ExecutionTimeout("Quell operation timed out")
                        try:
                            stdout, stderr = child.communicate(payload, timeout=min(remaining, 0.05))
                            break
                        except subprocess.TimeoutExpired:
                            payload = None
                except BaseException:
                    child.kill()
                    child.communicate()
                    raise
                status = child.returncode
        except OSError as exc:
            raise RuntimeUnavailable("could not launch Quell") from exc
        if status and operation == "capabilities":
            raise IncompatibleExecutable("executable does not support the SDK protocol")
        if status:
            raise RuntimeUnavailable("Quell process failed", stderr.decode("utf-8", "replace")[-4096:])
        try:
            response = json.loads(stdout)
        except (ValueError, UnicodeError) as exc:
            raise IncompatibleExecutable("Quell returned invalid protocol JSON") from exc
        if not isinstance(response, dict) or response.get("schema") != SCHEMA:
            raise IncompatibleExecutable("SDK response schema mismatch")
        if "error" in response:
            error = response["error"]
            if not isinstance(error, dict) or not isinstance(error.get("message"), str):
                raise IncompatibleExecutable("invalid SDK error response")
            kind = {"invalid_input": InvalidInput, "unsupported": UnsupportedCapability,
                    "runtime_unavailable": RuntimeUnavailable, "timeout": ExecutionTimeout,
                    "canceled": ExecutionCanceled}.get(error.get("code"), IncompatibleExecutable)
            raise kind(error["message"], error.get("details"))
        if not isinstance(response.get("data"), dict):
            raise IncompatibleExecutable("SDK response data missing")
        return response["data"]

    @staticmethod
    def load(path: str | Path) -> Program:
        try:
            with Path(path).open("rb") as file:
                raw = file.read((64 << 10) + 1)
            if len(raw) > 64 << 10:
                raise InvalidInput("source exceeds 64 KiB")
            return Program(raw.decode("utf-8"))
        except (OSError, UnicodeError) as exc:
            raise InvalidInput(f"cannot load UTF-8 source: {path}") from exc

    def capabilities(self) -> Capabilities:
        return cast(Capabilities, json.loads(json.dumps(self._capabilities)))

    @staticmethod
    def _source(program: Program | Circuit | str) -> str:
        source = program.source if isinstance(program, (Program, Circuit)) else program
        if not isinstance(source, str):
            raise InvalidInput("program must be Quell source or a Program")
        return source

    def validate(self, program: Program | str, *, cancel: Event | None = None) -> Validation:
        return cast(Validation, self._request("validate", source=self._source(program), cancel=cancel))

    def _convert(self, operation: str, program: Program | str, bindings: Mapping[str, float] | None,
                 cancel: Event | None) -> Conversion:
        source = self._source(program)
        report = self._request(operation, source=source, bindings=dict(bindings or {}), cancel=cancel)
        if (report.get("schema") != CONVERSION_SCHEMA or not isinstance(report.get("qasm"), str)
                or report.get("source_hash") != _sha(source.encode())
                or report.get("output_hash") != _sha(report["qasm"].encode())):
            raise IncompatibleExecutable("conversion report identity mismatch")
        return cast(Conversion, report)

    def compile(self, program: Program | str, *, bindings: Mapping[str, float] | None = None,
                cancel: Event | None = None) -> Conversion:
        return self._convert("compile", program, bindings, cancel)

    def convert(self, program: Program | str, *, bindings: Mapping[str, float] | None = None,
                cancel: Event | None = None) -> Conversion:
        return self._convert("convert", program, bindings, cancel)

    def run(self, program: Program | str, *, shots: int = 128, seed: str = "0",
            bindings: Mapping[str, float] | None = None, cancel: Event | None = None) -> Execution:
        if type(shots) is not int or not isinstance(seed, str):
            raise InvalidInput("shots must be an integer and seed a decimal string")
        source = self._source(program)
        data = self._request("run", source=source, shots=shots, seed=seed,
                             bindings=dict(bindings or {}), cancel=cancel)
        if data.get("engine") != "local-statevector" or data.get("source_hash") != _sha(source.encode()) or not isinstance(data.get("seed"), str):
            raise IncompatibleExecutable("execution engine, source identity or seed contract mismatch")
        return cast(Execution, data)

    def verify(self, program: Program | str, candidate: Program | str, *,
               bindings: Mapping[str, float] | None = None, cancel: Event | None = None) -> Verification:
        return cast(Verification, self._request("verify", source=self._source(program),
                   candidate=self._source(candidate), bindings=dict(bindings or {}), cancel=cancel))

    def _has(self, operation: str) -> None:
        if operation not in self._capabilities.get("operations", []):
            raise UnsupportedCapability(
                f"this quell executable does not offer {operation!r}; upgrade quell")

    @staticmethod
    def _params(params: Mapping[str, float] | None) -> dict[str, float]:
        out = {}
        for name, value in dict(params or {}).items():
            if not isinstance(name, str) or type(value) not in (int, float) or not isfinite(value):
                raise InvalidInput(f"parameter {name!r} must map to a finite number")
            out[name] = float(value)
        return out

    def sample(self, program: Program | Circuit | str, *, shots: int = 1000, seed: int | None = None,
               engine: str = "local-statevector", params: Mapping[str, float] | None = None,
               observables: list[str] | None = None, strategy: str | None = None,
               cancel: Event | None = None) -> Sample:
        """Run and return measurement counts (qubit 0 is the rightmost bit).

        engine is one of ENGINES. Probabilities are included when the engine
        provides them for at most 16 qubits."""
        self._has("sample")
        if type(shots) is not int or not 1 <= shots <= 1_000_000:
            raise InvalidInput("shots must be an integer in 1..1000000")
        if engine not in ENGINES:
            raise InvalidInput(f"engine must be one of {ENGINES}")
        fields: dict[str, Any] = dict(source=self._source(program), shots=shots, engine=engine,
                                      bindings=self._params(params))
        if seed is not None:
            if type(seed) is not int:
                raise InvalidInput("seed must be an integer")
            fields["seed"] = str(seed)
        if observables:
            fields["observables"] = list(observables)
        if strategy:
            # "batched-trajectories": fast noisy sampling for Pauli noise.
            fields["sampling_strategy"] = strategy
        return cast(Sample, self._request("sample", cancel=cancel, **fields))

    def observe(self, program: Program | Circuit | str, observable: str, *,
                params: Mapping[str, float] | None = None, engine: str | None = None,
                cancel: Event | None = None) -> float:
        """Exact expectation value of a named observable. engine="density-matrix"
        includes the program's NOISE channels exactly."""
        self._has("observe")
        fields: dict[str, Any] = dict(source=self._source(program), observable=observable,
                                      bindings=self._params(params))
        if engine:
            if engine not in ENGINES:
                raise InvalidInput(f"engine must be one of {ENGINES}")
            fields["engine"] = engine
        return float(self._request("observe", cancel=cancel, **fields)["value"])

    def gradient(self, program: Program | Circuit | str, observable: str, *,
                 params: Mapping[str, float] | None = None, method: str = "auto",
                 wrt: list[str] | None = None, cancel: Event | None = None) -> dict[str, float]:
        """d<observable>/d(parameter). method: auto, finite-difference,
        parameter-shift, adjoint, reverse-adjoint or spsa."""
        self._has("gradient")
        data = self._request("gradient", source=self._source(program), observable=observable,
                             bindings=self._params(params), method=method, wrt=list(wrt or []),
                             cancel=cancel)
        return {k: float(v) for k, v in data["gradient"].items()}

    @staticmethod
    def _batch(rows: Any, names: list[str] | None, what: str) -> list[dict[str, float]]:
        """Accept a list of {name: value} mappings, or rows of numbers with names."""
        out = []
        for i, row in enumerate(rows):
            if isinstance(row, Mapping):
                out.append(QuellClient._params(row))
                continue
            vals = [float(v) for v in row]
            if names is None or len(vals) != len(names):
                raise InvalidInput(f"{what} row {i} has {len(vals)} values; pass names= with one name per column")
            out.append(QuellClient._params(dict(zip(names, vals))))
        if not out:
            raise InvalidInput(f"{what} must not be empty")
        return out

    def observe_batch(self, program: Program | Circuit | str, observables: list[str], batch: Any, *,
                      names: list[str] | None = None, gradient: bool = False, method: str = "auto",
                      wrt: list[str] | None = None, engine: str | None = None,
                      cancel: Event | None = None) -> dict[str, Any]:
        """Exact noiseless expectation values for many parameter sets at once, run
        in parallel on the CPU. batch is a list of {name: value} mappings, or rows
        of numbers (e.g. a NumPy array) with names= naming the columns.

        Returns {"values": [[...per observable] per row]} and, with gradient=True,
        {"gradients": [[{param: d/dparam} per observable] per row]}.

        engine=None uses Quell's exact CPU engine. engine="cudaq:<target>" runs the
        batch through CUDA-Q: "cudaq:qpp-cpu" anywhere CUDA-Q is installed, and
        "cudaq:nvidia", "cudaq:nvidia-fp64", "cudaq:nvidia-mgpu" or "cudaq:tensornet"
        on an NVIDIA GPU (no fallback). CUDA-Q gradients use parameter-shift."""
        self._has("observe_batch")
        if isinstance(observables, str):
            observables = [observables]
        fields: dict[str, Any] = dict(source=self._source(program), observables=list(observables),
                                      batch=self._batch(batch, names, "batch"))
        if gradient:
            fields.update(with_gradient=True, method=method, wrt=list(wrt or []))
        if engine:
            fields["engine"] = engine
        data = self._request("observe_batch", cancel=cancel, **fields)
        return data

    def kernel(self, program: Program | Circuit | str, x: Any, y: Any = None, *,
               names: list[str] | None = None, cancel: Event | None = None) -> list[list[float]]:
        """Fidelity quantum kernel K[i][j] = |<psi(x_i)|psi(y_j)>|^2, with the program
        as the feature map (its parameters take each point's values). y=None gives
        the symmetric Gram matrix of x, ready for sklearn's SVC(kernel="precomputed")."""
        self._has("kernel")
        fields: dict[str, Any] = dict(source=self._source(program), batch=self._batch(x, names, "x"))
        if y is not None:
            fields["points"] = self._batch(y, names, "y")
        return self._request("kernel", cancel=cancel, **fields)["kernel"]

    def minimize(self, program: Program | Circuit | str, observable: str, *,
                 start: Mapping[str, float] | None = None, optimizer: str = "nelder-mead",
                 gradient: str = "auto", max_iterations: int = 400, max_evaluations: int = 0,
                 learning_rate: float = 0.0, cancel: Event | None = None) -> Minimum:
        """Minimise an observable over the parameters (VQE / QAOA style).
        optimizer: nelder-mead, lbfgs, adam or gradient-descent."""
        self._has("minimize")
        fields: dict[str, Any] = dict(source=self._source(program), observable=observable,
                                      bindings=self._params(start), optimizer=optimizer,
                                      max_iterations=max_iterations, max_evaluations=max_evaluations)
        if optimizer != "nelder-mead":
            fields["method"] = gradient
        if learning_rate:
            fields["learning_rate"] = float(learning_rate)
        return cast(Minimum, self._request("minimize", cancel=cancel, **fields))

    def state(self, program: Program | Circuit | str, *, params: Mapping[str, float] | None = None,
              cancel: Event | None = None) -> list[complex]:
        """Exact state vector before measurement (at most 16 qubits); index bit q is qubit q."""
        self._has("state")
        data = self._request("state", source=self._source(program), bindings=self._params(params),
                             cancel=cancel)
        return [complex(re, im) for re, im in data["amplitudes"]]

    def translate(self, program: Program | Circuit | str, target: str, *,
                  cancel: Event | None = None) -> str:
        """Translate to another framework's code: qiskit, openqasm, openqasm2,
        cirq, braket or qsharp."""
        self._has("translate")
        return str(self._request("translate", source=self._source(program), target=target,
                                 cancel=cancel)["code"])

    def library(self, name: str, **args: Any) -> str:
        """Quell source of a library circuit: ghz(n), qft(n, inverse),
        grover(n, marked, iterations), qaoa-maxcut(n, edges, p),
        hardware-efficient(n, layers), phase-estimation(bits, phi),
        trotter-ising(n, J, h, t, steps). Underscores in name are allowed."""
        self._has("library")
        return str(self._request("library", name=name.replace("_", "-"), args=args)["source"])

    def evolve(self, hamiltonian: PauliSum, times: list[float], *, qubits: int | None = None,
               collapse: list[PauliSum] | None = None,
               initial: "Circuit | str | list[complex] | None" = None,
               initial_params: Mapping[str, float] | None = None,
               observables: Mapping[str, PauliSum] | None = None,
               max_step: float = 0.0) -> dict[str, Any]:
        """Time evolution with hbar = 1: Schrodinger without collapse
        operators (up to 20 qubits), Lindblad with them (up to 8). Collapse
        operators carry their rates, e.g. ``(0.1 ** 0.5) * lowering(0)``.
        initial is a Circuit or Quell source (its final state), amplitudes,
        or None for |0...0>. Returns times, expectations, probabilities."""
        self._has("evolve")
        ops = [hamiltonian, *(collapse or []), *dict(observables or {}).values()]
        n = qubits if qubits is not None else max([q for o in ops for q in o.qubits] + [0]) + 1
        spec: dict[str, Any] = {
            "qubits": n, "hamiltonian": hamiltonian.to_terms(), "times": [float(t) for t in times],
            "collapse": [c.to_terms() for c in collapse or []],
            "observables": {k: v.to_terms() for k, v in dict(observables or {}).items()},
        }
        if max_step:
            spec["max_step"] = float(max_step)
        if isinstance(initial, (Circuit, str, Program)):
            spec["initial_source"] = self._source(initial)
            if initial_params:
                spec["initial_params"] = self._params(initial_params)
        elif initial is not None:
            spec["initial"] = [[complex(a).real, complex(a).imag] for a in initial]
        return self._request("evolve", evolve=spec)

    def qec(self, family: str, size: int = 0, *, p: float = 0.0, noise: str = "bit_flip",
            shots: int = 10000, osd: bool = True, seed: int = 1, rounds: int = 0,
            circuit: bool = False, basis: str = "Z", idle: bool = False) -> dict[str, Any]:
        """A CSS code (repetition, steane, surface, hgp-repetition) with its
        check matrices and logicals.

        With p > 0 and rounds == 0: a code-capacity logical error rate under
        bit_flip or depolarizing noise, decoded by belief propagation with
        OSD-CS (osd=False for plain BP). With rounds > 0: a circuit-level Z
        memory experiment (p is the circuit noise) decoded on its detector
        error model; circuit=True also returns the Quell syndrome circuit,
        detectors, observables and the DEM."""
        self._has("qec")
        spec: dict[str, Any] = {"family": family, "size": int(size)}
        if rounds:
            spec["rounds"] = int(rounds)
            spec["basis"] = basis
            if idle:
                spec["idle"] = True
        if circuit:
            spec["circuit"] = True
        if p:
            spec.update(p=float(p), noise=noise, shots=int(shots), seed=str(int(seed)))
            if not osd:
                spec["no_osd"] = True
        return self._request("qec", qec=spec)

    def detector_error_model(self, program: str | Circuit, *, shots: int = 0,
                             seed: int = 1) -> dict[str, Any]:
        """Detector error model of a hand-written Clifford circuit with Pauli
        NOISE and DETECTOR / OBSERVABLE_INCLUDE annotations ("error(p) D0 L0"
        lines); with shots > 0 also its BP+OSD decoded logical error rate."""
        self._has("qec")
        spec: dict[str, Any] = {"source": self._source(program)}
        if shots:
            spec.update(shots=int(shots), seed=str(int(seed)))
        return self._request("qec", qec=spec)

    def get_evidence(self, result: Execution | Conversion) -> dict[str, Any]:
        """Build a detached JSON envelope for a client result."""
        data = json.loads(json.dumps(result, allow_nan=False))
        return {"schema": "quell-sdk-evidence-v1", "identity": self.capabilities()["identity"],
                "result": data}


def to_qiskit(report: Conversion) -> Any:
    """Import a checked candidate with the Stage 7A pinned adapter."""
    try:
        if version("qiskit") != "2.5.2" or version("qiskit-qasm3-import") != "0.6.0":
            raise UnsupportedCapability("Qiskit conversion requires the Stage 7A pinned versions")
    except PackageNotFoundError as exc:
        raise RuntimeUnavailable("install the pinned Qiskit conversion dependencies") from exc
    from qiskit.qasm3 import QASM3ImporterError, loads
    if (report.get("schema") != CONVERSION_SCHEMA or not isinstance(report.get("qasm"), str)
            or _sha(report["qasm"].encode()) != report.get("output_hash")):
        raise InvalidInput("invalid conversion report or QASM digest")
    try:
        return loads(report["qasm"])
    except QASM3ImporterError as exc:
        raise UnsupportedCapability(str(exc)) from exc


_default: QuellClient | None = None


def client() -> QuellClient:
    """The shared client used by the module-level helpers."""
    global _default
    if _default is None:
        _default = QuellClient()
    return _default


def sample(program: Program | Circuit | str, **kwargs: Any) -> Sample:
    """``quell_sdk.sample(circuit, shots=1000)`` with the shared client."""
    return client().sample(program, **kwargs)


def observe(program: Program | Circuit | str, observable: str, **kwargs: Any) -> float:
    return client().observe(program, observable, **kwargs)


def gradient(program: Program | Circuit | str, observable: str, **kwargs: Any) -> dict[str, float]:
    return client().gradient(program, observable, **kwargs)


def observe_batch(program: Program | Circuit | str, observables: list[str], batch: Any, **kwargs: Any) -> dict[str, Any]:
    return client().observe_batch(program, observables, batch, **kwargs)


def kernel(program: Program | Circuit | str, x: Any, y: Any = None, **kwargs: Any) -> list[list[float]]:
    return client().kernel(program, x, y, **kwargs)


def minimize(program: Program | Circuit | str, observable: str, **kwargs: Any) -> Minimum:
    return client().minimize(program, observable, **kwargs)


def state(program: Program | Circuit | str, **kwargs: Any) -> list[complex]:
    return client().state(program, **kwargs)


def translate(program: Program | Circuit | str, target: str, **kwargs: Any) -> str:
    return client().translate(program, target, **kwargs)


def library(name: str, **args: Any) -> str:
    """``quell_sdk.library("grover", n=3, marked=[5])`` with the shared client."""
    return client().library(name, **args)


def qec(family: str, size: int = 0, **kwargs: Any) -> dict[str, Any]:
    """``quell_sdk.qec("surface", 3, p=0.03)``."""
    return client().qec(family, size, **kwargs)


def evolve(hamiltonian: PauliSum, times: list[float], **kwargs: Any) -> dict[str, Any]:
    """``quell_sdk.evolve(0.5 * X(0), [0.5, 1.0], observables={"z": Z(0)})``."""
    return client().evolve(hamiltonian, times, **kwargs)
