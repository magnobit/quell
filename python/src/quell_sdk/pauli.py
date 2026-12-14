"""Pauli-sum algebra for building Hamiltonians and observables in code."""

from __future__ import annotations

from numbers import Number

__all__ = ["PauliSum", "X", "Y", "Z", "I", "lowering", "raising", "number"]

_PRODUCT = {
    ("X", "Y"): (1j, "Z"), ("Y", "X"): (-1j, "Z"),
    ("Y", "Z"): (1j, "X"), ("Z", "Y"): (-1j, "X"),
    ("Z", "X"): (1j, "Y"), ("X", "Z"): (-1j, "Y"),
}


def _mul(a: tuple, b: tuple) -> tuple[complex, tuple]:
    ops = dict(a)
    phase = 1 + 0j
    for q, p in b:
        if q in ops:
            if ops[q] == p:
                del ops[q]
            else:
                ph, r = _PRODUCT[(ops[q], p)]
                phase *= ph
                ops[q] = r
        else:
            ops[q] = p
    return phase, tuple(sorted(ops.items()))


class PauliSum:
    """A linear combination of Pauli strings. Combine with +, -, * and
    numbers; products follow the Pauli algebra (X*Y = iZ)::

        h = -1.0 * Z(0) * Z(1) + 0.5 * (X(0) + X(1))
        circuit.observable("h", h)
    """

    def __init__(self, terms: dict[tuple, complex] | None = None):
        self.terms = {k: complex(v) for k, v in (terms or {}).items() if abs(v) > 1e-14}

    @staticmethod
    def _lift(other: "PauliSum | Number") -> "PauliSum":
        if isinstance(other, PauliSum):
            return other
        if isinstance(other, Number) and not isinstance(other, bool):
            return PauliSum({(): complex(other)})
        return NotImplemented  # type: ignore[return-value]

    def __add__(self, other):
        other = self._lift(other)
        if other is NotImplemented:
            return other
        out = dict(self.terms)
        for k, v in other.terms.items():
            out[k] = out.get(k, 0) + v
        return PauliSum(out)

    __radd__ = __add__

    def __neg__(self):
        return PauliSum({k: -v for k, v in self.terms.items()})

    def __sub__(self, other):
        other = self._lift(other)
        if other is NotImplemented:
            return other
        return self + (-other)

    def __rsub__(self, other):
        return (-self) + other

    def __mul__(self, other):
        other = self._lift(other)
        if other is NotImplemented:
            return other
        out: dict[tuple, complex] = {}
        for ka, va in self.terms.items():
            for kb, vb in other.terms.items():
                phase, key = _mul(ka, kb)
                out[key] = out.get(key, 0) + va * vb * phase
        return PauliSum(out)

    def __rmul__(self, other):
        return self._lift(other) * self

    def __eq__(self, other):
        other = self._lift(other)
        if other is NotImplemented:
            return other
        keys = set(self.terms) | set(other.terms)
        return all(abs(self.terms.get(k, 0) - other.terms.get(k, 0)) < 1e-12 for k in keys)

    @property
    def qubits(self) -> set[int]:
        return {q for key in self.terms for q, _ in key}

    def is_hermitian(self) -> bool:
        return all(abs(v.imag) < 1e-12 for v in self.terms.values())

    def to_quell(self) -> str:
        """Observable expression in Quell syntax (Hermitian sums only)."""
        if not self.is_hermitian():
            raise ValueError("an observable must be Hermitian (real coefficients)")
        if not self.terms:
            return "0 * I(0)"
        parts = []
        for i, key in enumerate(sorted(self.terms, key=lambda k: (len(k), k))):
            c = self.terms[key].real
            ops = " * ".join(f"{p}({q})" for q, p in key) or "I(0)"
            sign = ("-" if c < 0 else "") if i == 0 else (" - " if c < 0 else " + ")
            parts.append(f"{sign}{abs(c)!r} * {ops}")
        return "".join(parts)

    def to_terms(self) -> list[dict]:
        """Transport form: [{"re": ..., "im": ..., "ops": "X0 Z1"}, ...]."""
        return [{"re": v.real, "im": v.imag, "ops": " ".join(f"{p}{q}" for q, p in key)}
                for key, v in sorted(self.terms.items())]

    def __repr__(self) -> str:
        if self.is_hermitian():
            return f"PauliSum({self.to_quell()})"
        return f"PauliSum({self.terms})"


def X(q: int) -> PauliSum: return PauliSum({((q, "X"),): 1})
def Y(q: int) -> PauliSum: return PauliSum({((q, "Y"),): 1})
def Z(q: int) -> PauliSum: return PauliSum({((q, "Z"),): 1})
def I() -> PauliSum: return PauliSum({(): 1})
def lowering(q: int) -> PauliSum: return 0.5 * X(q) + 0.5j * Y(q)   # sigma- = |0><1|
def raising(q: int) -> PauliSum: return 0.5 * X(q) - 0.5j * Y(q)    # sigma+ = |1><0|
def number(q: int) -> PauliSum: return 0.5 * I() - 0.5 * Z(q)       # |1><1|
