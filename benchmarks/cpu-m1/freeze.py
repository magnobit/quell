"""Generate the frozen CPU M1 corpus. No quantum dependencies."""
import json
import math
import random
import sys


def make():
    cases = []
    for width in (4, 8, 12, 16):
        last = width - 1
        rng = random.Random(71000 + width)
        qft = [("X", last)]
        for high in reversed(range(width)):
            qft.append(("H", high))
            for low in reversed(range(high)):
                half = math.pi / (2 ** (high - low + 1))
                # CP(theta) = P(half) on both wires, CX-P(-half)-CX.
                qft += [("P", low, half), ("P", high, half), ("CNOT", low, high),
                        ("P", high, -half), ("CNOT", low, high)]
        qft += [("SWAP", q, last-q) for q in range(width//2)]
        random_circuit = [("H", last)]
        for _ in range(3):
            random_circuit += [("RY", q, rng.uniform(-math.pi, math.pi)) for q in range(width)]
            random_circuit += [("CNOT", q, (q + 1) % width) for q in rng.sample(range(width), width)]
        rotations = [("RX", q, "theta") for q in range(width)]
        groups = {
            "bell": [("H", 0), ("CNOT", 0, last)],
            "ghz": [("H", 0)] + [("CNOT", q-1, q) for q in range(1, width)],
            "qft": qft,
            "random": random_circuit,
            "rotation": rotations,
            "sweep": rotations,
            "reset": [("H", 0), ("CNOT", 0, last), ("RESET", 0)],
            "feed_forward": [("H", 0), ("MEASURE_BIT", 0), ("CONDITIONAL_X", last), ("RESET", 0)],
        }
        for name, gates in groups.items():
            bindings = ([{"theta": v} for v in (.125, .375, .625, .875)] if name == "sweep"
                        else [{"theta": .375}] if name == "rotation" else [{}])
            levels = [0] * width
            lines = ["PARAM theta"] if name in ("rotation", "sweep") else []
            for gate, *args in gates:
                wires = args if gate in ("CNOT", "SWAP") else args[:1]
                level = 1 + max(levels[q] for q in wires)
                for q in wires:
                    levels[q] = level
                if gate == "MEASURE_BIT":
                    lines.append("MEASURE 0 -> c[0]")
                elif gate == "CONDITIONAL_X":
                    lines.append(f"IF c[0]==1 X {args[0]}")
                elif gate in ("P", "RX", "RY"):
                    lines.append(f"{gate} {args[1]} {args[0]}")
                else:
                    lines.append(" ".join(map(str, (gate, *args))))
            # Terminal measurement preserves feed-forward's bit 0 (do not overwrite).
            terminal = f"MEASURE {last} -> c[{last}]" if name == "feed_forward" else "MEASURE"
            cases.append(dict(id=f"{name}-{width}", family=name, qubits=width, gates=gates,
                              gate_count=len(gates), quantum_wire_depth=max(levels),
                              shots=16, seed="9007199254740993", bindings=bindings,
                              source="\n".join(lines + [terminal, ""]),
                              static=name not in ("reset", "feed_forward")))
    return dict(schema="quell-cpu-m1-fixtures-v1", cases=cases)


if __name__ == "__main__":
    # Preserve the canonical captured fixture bytes on Windows and Linux.
    raw = json.dumps(make(), indent=2) + "\n"
    sys.stdout.buffer.write(raw.replace("\n", "\r\n").encode("utf-8"))
