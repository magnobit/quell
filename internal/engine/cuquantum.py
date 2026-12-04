"""Bounded cuTensorNet GPU execution for Quell's static gate subset."""
import json
import math
import sys


def evolve(req, xp, contract):
    n = req['qubits']
    state = xp.zeros([2] * n, dtype=xp.complex128)
    state[(0,) * n] = 1
    for gate in req['gates']:
        kind, qubits, args = gate['kind'], gate['qubits'], gate.get('args') or []
        if kind in ('MEASURE', 'BARRIER'):
            continue
        angle = args[0] if args else 0
        c, s = math.cos(angle / 2), math.sin(angle / 2)
        matrices = {
            'H': [[1 / math.sqrt(2), 1 / math.sqrt(2)], [1 / math.sqrt(2), -1 / math.sqrt(2)]],
            'X': [[0, 1], [1, 0]], 'Y': [[0, -1j], [1j, 0]], 'Z': [[1, 0], [0, -1]],
            'RX': [[c, -1j * s], [-1j * s, c]], 'RY': [[c, -s], [s, c]],
            'RZ': [[complex(math.cos(angle / 2), -s), 0], [0, complex(math.cos(angle / 2), s)]],
            'CNOT': [[1, 0, 0, 0], [0, 1, 0, 0], [0, 0, 0, 1], [0, 0, 1, 0]],
        }
        matrix = xp.asarray(matrices[kind], dtype=xp.complex128).reshape([2] * (2 * len(qubits)))
        old = list(range(n))
        inputs = [n - 1 - q for q in qubits]
        outputs = list(range(n, n + len(qubits)))
        result = old.copy()
        for axis, label in zip(inputs, outputs):
            result[axis] = label
        state = contract(state, old, matrix, outputs + inputs, result)
    return state.reshape(-1)


def main():
    import cupy as cp
    import cuquantum
    from cuquantum.tensornet import contract

    req = json.load(sys.stdin)
    if cp.cuda.runtime.getDeviceCount() < 1:
        raise RuntimeError('cuQuantum requires an NVIDIA CUDA device')
    device = cp.cuda.Device()
    # Workspace and allocator limits are conservative bounds for this adapter.
    cp.get_default_memory_pool().set_limit(size=256 << 20)
    state = evolve(req, cp, lambda *args: contract(*args, options={'memory_limit': 64 << 20}))
    probabilities = cp.abs(state) ** 2
    norm = float(probabilities.sum().item())
    if not math.isfinite(norm) or abs(norm - 1) > 1e-9:
        raise RuntimeError('invalid state norm')
    rng = cp.random.RandomState(req['seed'] & 0xffffffff)
    samples = rng.choice(state.size, size=req['shots'], p=probabilities / norm)
    bins, counts = cp.unique(samples, return_counts=True)
    cp.cuda.get_current_stream().synchronize()
    properties = cp.cuda.runtime.getDeviceProperties(device.id)
    name = properties['name']
    if isinstance(name, bytes):
        name = name.decode('utf-8')
    print(json.dumps({'target': 'cutensornet-cupy', 'version': cuquantum.__version__,
                     'device': name, 'counts': {format(int(i), '0' + str(req['qubits']) + 'b'): int(count)
                                               for i, count in zip(cp.asnumpy(bins), cp.asnumpy(counts))}}))


if __name__ == '__main__':
    main()
