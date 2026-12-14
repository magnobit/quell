# Quell Python SDK

Build quantum circuits in Python and run them on Quell's local engines. Everything runs on your CPU; no account, network or Qiskit is needed.

## Install

The package is not on PyPI yet. Build a wheel for your machine (needs Go), then install it:

```bash
cd python
python tools/build_wheel.py
pip install dist/<the wheel it prints>
```

The wheel bundles the `quell` executable. If you install without a wheel, put `quell` on `PATH` or set `QUELL_EXECUTABLE`.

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

# Time evolution (Schrodinger, or Lindblad with collapse operators)
res = q.evolve(0.5 * q.X(0), [0.5, 1.0], collapse=[0.3 * q.lowering(0)], observables={"z": q.Z(0)})

# Algorithms, scoped noise, batched noisy sampling
grover = q.library("grover", n=3, marked=[5])
noisy = q.Circuit(3).noise("depolarizing2", 0.01, on=["CNOT"]).h(0).cx(0, 1).cx(1, 2).measure_all()
q.sample(noisy, shots=100_000, strategy="batched-trajectories")
```

Quell source text works anywhere a `Circuit` does: `q.sample("H 0\nCNOT 0 1\nMEASURE\n")`.

| Engine | Use it for |
|---|---|
| `local-statevector` (default) | General circuits up to 24 qubits |
| `density-matrix` | Exact noise and mid-circuit measurement, up to 12 qubits |
| `tensor-network` | Low-entanglement circuits, up to 256 qubits |
| `stabilizer` | Clifford circuits |

`q.QuellClient(executable=None, timeout=30, expected_sha256=None)` gives the same methods (`sample`, `observe`, `gradient`, `minimize`, `state`, `translate`, plus `validate`, `compile`, `run`, `verify`) with an explicit executable or hash pin.

## Machine learning (CPU)

```python
import numpy as np
fm = "PARAM a\nPARAM b\nRY a 0\nRY b 1\nCNOT 0 1\nOBSERVABLE z = Z(1)\n"
X = np.random.rand(200, 2)
vals = q.observe_batch(fm, ["z"], X, names=["a", "b"], gradient=True)  # values + Jacobians, parallel
K = q.kernel(fm, X, names=["a", "b"])        # fidelity kernel, for SVC(kernel="precomputed")
```

With `pip install magnobit-quell-sdk[torch]`, a circuit becomes a differentiable layer:

```python
from quell_sdk.torch import QuantumLayer
layer = QuantumLayer(source, observables=["z0", "z1"], inputs=["x0", "x1"], weights=["w0", "w1"])
model = torch.nn.Sequential(torch.nn.Linear(4, 2), layer, torch.nn.Linear(2, 1))
```

The forward pass is one batched call. Gradients are exact (parameter-shift where it applies) and flow to both the inputs and the layer's weights. These run noiselessly on Quell's exact CPU engine by default. Pass `engine="cudaq:nvidia"` (or `nvidia-fp64`, `nvidia-mgpu`, `tensornet`) to `observe_batch` or `QuantumLayer` to run the same batch, with parameter-shift gradients, through CUDA-Q on an NVIDIA GPU; `engine="cudaq:qpp-cpu"` uses CUDA-Q's CPU simulator. GPU targets need CUDA-Q and a GPU, report the device they used, and never fall back to the CPU.

## Error correction

```python
code = q.qec("surface", 3)                    # checks hx/hz and logicals lx/lz
cc = q.qec("surface", 5, p=0.03, shots=20000)  # BP + OSD-CS decoding
print(cc["code_capacity"]["logical_error_rate"], cc["code_capacity"]["ci95"])
```

Families: `repetition` (n), `steane`, `surface` (odd distance),
`hgp-repetition` (hypergraph product of two repetition codes, a qLDPC
construction). Noise is code-capacity: independent `bit_flip` or
`depolarizing` errors on data qubits, perfect syndrome measurement.

Circuit-level memory experiments add syndrome-extraction rounds with noisy
resets, CNOTs (two-qubit depolarizing), idling data and measurements:

```python
mem = q.qec("surface", 5, rounds=5, p=0.002, shots=10000, circuit=True)
mem["memory"]["per_round"]   # logical error per round, decoded on the DEM
mem["circuit"]["source"]     # the syndrome circuit as Quell
mem["circuit"]["dem"]        # detector error model, "error(p) D0 D3 L0" lines
```

`basis="X"` runs an X-basis memory experiment; `idle=True` adds depolarizing
noise on every qubit idle during a CNOT moment, so schedule depth counts.

## Build wheels

```bash
cd python
python tools/build_wheel.py --all      # needs Go; cross-compiles every platform
```

## Test

```bash
QUELL_EXECUTABLE=/path/to/quell PYTHONPATH=src python -m unittest test_sdk.py
```
