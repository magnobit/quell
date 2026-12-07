# Quell Python SDK

Build quantum circuits in Python and run them on Quell's local engines. Everything runs on your CPU; no account, network or Qiskit is needed.

## Install

```bash
pip install magnobit-quell-sdk
```

Platform wheels bundle the `quell` executable, so that is the only step. If you build from source instead, put `quell` on `PATH` or set `QUELL_EXECUTABLE`.

## Use

```python
import quell_sdk as q

bell = q.Circuit(2).h(0).cx(0, 1).measure_all()
print(q.sample(bell, shots=1000, seed=7)["counts"])        # {'00': ~500, '11': ~500}

ansatz = (q.Circuit(2)
          .observable("h", "-1.05 * Z(0) + 0.39 * Z(1) + 0.18 * X(0) * X(1)")
          .x(0).ry("theta", 1).cx(1, 0).measure_all())
print(q.observe(ansatz, "h", params={"theta": 0.7}))       # exact expectation
print(q.gradient(ansatz, "h", params={"theta": 0.7}))      # exact gradient
print(q.minimize(ansatz, "h", optimizer="lbfgs")["value"])  # VQE-style minimum

noisy = q.Circuit(1).observable("z", "Z(0)").noise("depolarizing", 0.1).x(0)
print(q.observe(noisy, "z", engine="density-matrix"))      # exact with noise

print(q.translate(bell, "qiskit"))                          # or openqasm, cirq, braket, qsharp
```

Quell source text works anywhere a `Circuit` does: `q.sample("H 0\nCNOT 0 1\nMEASURE\n")`.

| Engine | Use it for |
|---|---|
| `local-statevector` (default) | General circuits up to 24 qubits |
| `density-matrix` | Exact noise and mid-circuit measurement, up to 12 qubits |
| `tensor-network` | Low-entanglement circuits, up to 256 qubits |
| `stabilizer` | Clifford circuits |

`q.QuellClient(executable=None, timeout=30, expected_sha256=None)` gives the same methods (`sample`, `observe`, `gradient`, `minimize`, `state`, `translate`, plus `validate`, `compile`, `run`, `verify`) with an explicit executable or hash pin.

## Build wheels

```bash
cd python
python tools/build_wheel.py --all      # needs Go; cross-compiles every platform
```

## Test

```bash
QUELL_EXECUTABLE=/path/to/quell PYTHONPATH=src python -m unittest test_sdk.py
```
