"""Typed local client for the versioned Quell CLI transport."""

from dataclasses import dataclass
import hashlib
from importlib.metadata import PackageNotFoundError, version
import json
from math import isfinite
from pathlib import Path
import subprocess
from threading import Event
import time
from typing import Any, Mapping, NotRequired, TypedDict, cast

SCHEMA = "quell-sdk-v1"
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


def _sha(raw: bytes) -> str:
    return "sha256:" + hashlib.sha256(raw).hexdigest()


class QuellClient:
    """Use an explicit local executable and optionally require its exact hash."""

    def __init__(self, executable: str | Path, *, timeout: float = 30,
                 expected_sha256: str | None = None):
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
        if (info.get("language"), info.get("ir"), info.get("compiler"),
                info.get("conversion_schema")) != ("0.10.0", "quell-ir-v1", "quell-compiler-v1", CONVERSION_SCHEMA):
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
    def _source(program: Program | str) -> str:
        source = program.source if isinstance(program, Program) else program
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
