"""Build Quell programs in Python code."""

from __future__ import annotations

from contextlib import contextmanager
import math
import re
from typing import Iterator

from .pauli import PauliSum

__all__ = ["Circuit", "QuellBuildError"]

_IDENT = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*$")
_NOISE = ("depolarizing", "amplitude_damping", "phase_damping", "bit_flip", "phase_flip", "depolarizing2", "readout",
          "measure_flip")

Angle = float | int | str


class QuellBuildError(ValueError):
    """A circuit was built with an invalid qubit, angle or name."""


class Circuit:
    """A Quell circuit built with method calls; methods return self to chain.

    Angles are radians (numbers) or parameter names (strings), which are
    declared automatically and bound when the circuit runs::

        c = Circuit(2).h(0).cx(0, 1).measure_all()
        ansatz = Circuit(2).ry("theta", 0).cx(0, 1).observable("zz", "Z(0) * Z(1)")
    """

    def __init__(self, num_qubits: int):
        if not isinstance(num_qubits, int) or isinstance(num_qubits, bool) or num_qubits < 1:
            raise QuellBuildError("a circuit needs a positive integer number of qubits")
        self.num_qubits = num_qubits
        self._params: list[str] = []
        self._observables: list[str] = []
        self._noise: list[str] = []
        self._defs: list[str] = []
        self._channels: list[str] = []
        self._body: list[str] = []
        self._sink = self._body
        self._max_used = -1

    # -- helpers -----------------------------------------------------------
    def _qubit(self, q: int) -> str:
        if not isinstance(q, int) or isinstance(q, bool) or not 0 <= q < self.num_qubits:
            raise QuellBuildError(f"qubit {q!r} is outside 0..{self.num_qubits - 1}")
        self._max_used = max(self._max_used, q)
        return str(q)

    def _angle(self, a: Angle) -> str:
        if isinstance(a, bool):
            raise QuellBuildError("an angle cannot be a bool")
        if isinstance(a, (int, float)):
            if not math.isfinite(a):
                raise QuellBuildError(f"angle {a!r} is not finite")
            return repr(float(a))
        if isinstance(a, str):
            if not _IDENT.match(a):
                raise QuellBuildError(f"parameter name {a!r} is not an identifier")
            if a not in self._params:
                self._params.append(a)
            return a
        raise QuellBuildError(f"angle {a!r} must be a number or a parameter name")

    def _add(self, gate: str, angles: tuple[Angle, ...], *qubits: int) -> "Circuit":
        if len(set(qubits)) != len(qubits):
            raise QuellBuildError(f"{gate} uses a qubit twice: {qubits}")
        parts = [gate, *(self._angle(a) for a in angles), *(self._qubit(q) for q in qubits)]
        self._sink.append(" ".join(parts))
        return self

    def _each(self, gate: str, qubits: tuple[int, ...]) -> "Circuit":
        if not qubits:
            raise QuellBuildError(f"{gate} needs at least one qubit")
        for q in qubits:
            self._add(gate, (), q)
        return self

    # -- single-qubit gates (apply to every qubit listed) ------------------
    def h(self, *q: int) -> "Circuit": return self._each("H", q)
    def x(self, *q: int) -> "Circuit": return self._each("X", q)
    def y(self, *q: int) -> "Circuit": return self._each("Y", q)
    def z(self, *q: int) -> "Circuit": return self._each("Z", q)
    def s(self, *q: int) -> "Circuit": return self._each("S", q)
    def sdg(self, *q: int) -> "Circuit": return self._each("SDG", q)
    def t(self, *q: int) -> "Circuit": return self._each("T", q)
    def tdg(self, *q: int) -> "Circuit": return self._each("TDG", q)
    def sx(self, *q: int) -> "Circuit": return self._each("SX", q)
    def sxdg(self, *q: int) -> "Circuit": return self._each("SXDG", q)

    # -- rotations ---------------------------------------------------------
    def rx(self, theta: Angle, q: int) -> "Circuit": return self._add("RX", (theta,), q)
    def ry(self, theta: Angle, q: int) -> "Circuit": return self._add("RY", (theta,), q)
    def rz(self, theta: Angle, q: int) -> "Circuit": return self._add("RZ", (theta,), q)
    def p(self, theta: Angle, q: int) -> "Circuit": return self._add("P", (theta,), q)

    def u(self, theta: Angle, phi: Angle, lam: Angle, q: int) -> "Circuit":
        return self._add("U", (theta, phi, lam), q)

    # -- two- and three-qubit gates ----------------------------------------
    def cx(self, control: int, target: int) -> "Circuit": return self._add("CNOT", (), control, target)
    cnot = cx
    def cy(self, control: int, target: int) -> "Circuit": return self._add("CY", (), control, target)
    def cz(self, a: int, b: int) -> "Circuit": return self._add("CZ", (), a, b)
    def ch(self, control: int, target: int) -> "Circuit": return self._add("CH", (), control, target)
    def swap(self, a: int, b: int) -> "Circuit": return self._add("SWAP", (), a, b)
    def iswap(self, a: int, b: int) -> "Circuit": return self._add("ISWAP", (), a, b)
    def crx(self, theta: Angle, control: int, target: int) -> "Circuit": return self._add("CRX", (theta,), control, target)
    def cry(self, theta: Angle, control: int, target: int) -> "Circuit": return self._add("CRY", (theta,), control, target)
    def crz(self, theta: Angle, control: int, target: int) -> "Circuit": return self._add("CRZ", (theta,), control, target)

    def cp(self, theta: Angle, control: int, target: int) -> "Circuit":
        """Controlled phase e^{i theta} on |11>."""
        return self._add("CP", (theta,), control, target)

    def rxx(self, theta: Angle, a: int, b: int) -> "Circuit": return self._add("RXX", (theta,), a, b)
    def ryy(self, theta: Angle, a: int, b: int) -> "Circuit": return self._add("RYY", (theta,), a, b)
    def rzz(self, theta: Angle, a: int, b: int) -> "Circuit": return self._add("RZZ", (theta,), a, b)
    def ccx(self, c0: int, c1: int, target: int) -> "Circuit": return self._add("CCX", (), c0, c1, target)
    toffoli = ccx
    def cswap(self, control: int, a: int, b: int) -> "Circuit": return self._add("CSWAP", (), control, a, b)
    def mcx(self, controls: list[int], target: int) -> "Circuit": return self._add("MCX", (), *controls, target)
    def mcz(self, controls: list[int], target: int) -> "Circuit": return self._add("MCZ", (), *controls, target)

    # -- measurement and control -------------------------------------------
    def barrier(self, *q: int) -> "Circuit":
        self._sink.append(" ".join(["BARRIER", *(self._qubit(i) for i in q)]))
        return self

    def reset(self, *q: int) -> "Circuit": return self._each("RESET", q)

    def measure(self, *q: int) -> "Circuit":
        """Measure the listed qubits (all qubits when none are given)."""
        if not q:
            return self.measure_all()
        self._sink.append(" ".join(["MEASURE", *(self._qubit(i) for i in q)]))
        return self

    def measure_all(self) -> "Circuit":
        self._sink.append("MEASURE")
        return self

    def measure_into(self, q: int, cbit: int) -> "Circuit":
        """Measure qubit q into classical bit cbit (read later by if_bit)."""
        if not isinstance(cbit, int) or not 0 <= cbit < self.num_qubits:
            raise QuellBuildError(f"classical bit {cbit!r} is outside 0..{self.num_qubits - 1}")
        self._sink.append(f"MEASURE {self._qubit(q)} -> c[{cbit}]")
        return self

    def exp_pauli(self, theta: Angle, word: str, *qubits: int) -> "Circuit":
        """exp(-i theta/2 P) for a Pauli word, e.g. ``exp_pauli("t", "XZY", 0, 1, 2)``."""
        word = word.upper()
        if len(word) != len(qubits) or any(ch not in "IXYZ" for ch in word):
            raise QuellBuildError("exp_pauli needs one I/X/Y/Z letter per qubit")
        if len(set(qubits)) != len(qubits):
            raise QuellBuildError("exp_pauli uses a qubit twice")
        self._sink.append(" ".join(["EXP_PAULI", self._angle(theta), word, *(self._qubit(q) for q in qubits)]))
        return self

    def unitary(self, matrix, *qubits: int) -> "Circuit":
        """A custom unitary on 1-3 qubits, compiled exactly into native gates.
        ``matrix`` is 2^k x 2^k (nested lists or a NumPy array) in the
        engine's basis order: index sum(bit_j << j), bit j being qubits[j]."""
        import hashlib
        k = len(qubits)
        if not 1 <= k <= 3:
            raise QuellBuildError("unitary acts on 1 to 3 qubits")
        if len(set(qubits)) != k:
            raise QuellBuildError("unitary uses a qubit twice")
        rows = [list(r) for r in matrix]
        if len(rows) != 1 << k or any(len(r) != 1 << k for r in rows):
            raise QuellBuildError(f"unitary on {k} qubits needs a {1 << k}x{1 << k} matrix")
        lit = "[" + ", ".join("[" + ", ".join(
            f"({complex(e).real!r} + {complex(e).imag!r}i)" for e in r) + "]" for r in rows) + "]"
        name = "UNITARY_" + hashlib.sha256(lit.encode()).hexdigest()[:10]
        decl = f"UNITARY {name} {' '.join('abc'[:k])} = {lit}"
        if decl not in self._defs:
            self._defs.append(decl)
        self._sink.append(" ".join([name, *(self._qubit(q) for q in qubits)]))
        return self

    @contextmanager
    def inverse(self) -> Iterator["Circuit"]:
        """Gates added inside the block are replaced by their adjoint::

            with c.inverse():
                qft(c)
        """
        outer, block = self._sink, []
        self._sink = block
        try:
            yield self
        finally:
            self._sink = outer
        outer.append("INV {")
        outer.extend(block)
        outer.append("}")

    @contextmanager
    def if_bit(self, cbit: int, value: int = 1) -> Iterator["Circuit"]:
        """Gates added inside the block run only when c[cbit] == value::

            with c.if_bit(0, 1):
                c.x(1)
        """
        if value not in (0, 1):
            raise QuellBuildError("a classical bit compares with 0 or 1")
        outer, block = self._sink, []
        self._sink = block
        try:
            yield self
        finally:
            self._sink = outer
        outer.append(f"IF c[{cbit}]=={value} {{")
        outer.extend(block)
        outer.append("}")

    def observable(self, name: str, expr: "str | PauliSum") -> "Circuit":
        """Declare a named observable from a PauliSum or a Quell expression
        such as ``"-1.05 * Z(0) + 0.18 * X(0) * X(1)"``."""
        if not _IDENT.match(name):
            raise QuellBuildError(f"observable name {name!r} is not an identifier")
        if isinstance(expr, PauliSum):
            bad = [q for q in expr.qubits if q >= self.num_qubits]
            if bad:
                raise QuellBuildError(f"observable {name} uses qubit {bad[0]} outside the circuit")
            try:
                expr = expr.to_quell()
            except ValueError as exc:
                raise QuellBuildError(str(exc)) from exc
        self._observables.append(f"observable {name} = {expr}")
        return self

    def noise(self, channel: str, probability: float, *, on: list[str] | None = None,
              at: list[int] | None = None) -> "Circuit":
        """Add a local-simulation noise channel applied after gates.

        on limits it to those core gates (e.g. ["CNOT"]), at to those qubits;
        depolarizing2 acts on the first two qubits of multi-qubit gates."""
        if channel not in _NOISE:
            raise QuellBuildError(f"noise channel must be one of {_NOISE}")
        if not 0 <= probability <= 1:
            raise QuellBuildError("noise probability must be in [0, 1]")
        if channel == "readout" and (on or at):
            raise QuellBuildError("readout noise cannot be scoped")
        line = f"NOISE {channel} {float(probability)!r}"
        if on:
            if any(not _IDENT.match(g) for g in on):
                raise QuellBuildError("gate names must be identifiers")
            line += " ON " + " ".join(g.upper() for g in on)
        if at:
            line += " AT " + " ".join(self._qubit(q) for q in at)
        self._noise.append(line)
        return self

    def kraus_noise(self, operators, *, on: list[str] | None = None,
                    at: list[int] | None = None) -> "Circuit":
        """A custom noise channel from Kraus operators (each 2x2 for one qubit,
        4x4 for two; basis index sum(bit_j << j)), applied after gates like
        :meth:`noise`. sum K^dagger K must be the identity. Supported by the
        density-matrix and trajectory engines."""
        import hashlib
        mats = [[list(r) for r in m] for m in operators]
        if not mats or len(mats[0]) not in (2, 4):
            raise QuellBuildError("Kraus operators must be 2x2 or 4x4")
        d = len(mats[0])
        if any(len(m) != d or any(len(r) != d for r in m) for m in mats):
            raise QuellBuildError(f"Kraus operators must all be {d}x{d}")
        lit = "[" + ", ".join("[" + ", ".join("[" + ", ".join(
            f"({complex(e).real!r} + {complex(e).imag!r}i)" for e in r) + "]" for r in m) + "]" for m in mats) + "]"
        name = "KRAUS_" + hashlib.sha256(lit.encode()).hexdigest()[:10]
        decl = f"KRAUS {name} = {lit}"
        if decl not in self._channels:
            self._channels.append(decl)
        line = f"NOISE {name}"
        if on:
            if any(not _IDENT.match(g) for g in on):
                raise QuellBuildError("gate names must be identifiers")
            line += " ON " + " ".join(g.upper() for g in on)
        if at:
            line += " AT " + " ".join(self._qubit(q) for q in at)
        self._noise.append(line)
        return self

    def append(self, quell: str) -> "Circuit":
        """Add raw Quell lines for features without a builder method."""
        self._sink.extend(line.strip() for line in quell.strip().splitlines())
        return self

    @property
    def parameters(self) -> list[str]:
        return sorted(self._params)

    @property
    def source(self) -> str:
        lines: list[str] = []
        if self._params:
            lines.append("PARAM " + ", ".join(sorted(self._params)))
        lines += self._observables + self._channels + self._noise + self._defs
        if self._max_used < self.num_qubits - 1:
            lines.append(f"BARRIER {self.num_qubits - 1}")  # keep unused high qubits
        lines += self._body
        return "\n".join(lines) + "\n"

    def __str__(self) -> str:
        return self.source

    def __repr__(self) -> str:
        return f"Circuit({self.num_qubits}, {len(self._body)} lines)"
