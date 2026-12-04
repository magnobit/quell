"""CPU simulator interoperability. All output uses Quell little-endian qubit indices."""
import json
import time
import math
import sys
import importlib.metadata

started = time.perf_counter_ns()
import numpy as np
req = json.load(sys.stdin)
n = req['program']['NumQubits']
ops = req['program']['Ops'] or []
noise = req['program']
rng = np.random.default_rng(req['seed'] & ((1 << 64) - 1))


def word(term):
    label = ['I'] * n
    for op in term['Ops'] or []:
        label[n - 1 - op['Qubit']] = op['Axis']
    return ''.join(label)


if req['engine'] == 'density-matrix':
    from qiskit import QuantumCircuit
    from qiskit.quantum_info import DensityMatrix, Kraus, Pauli

    def channels(dm, qubits):
        for q in qubits:
            p = noise.get('NoiseDepolarizing', 0)
            if p:
                dm = dm.evolve(Kraus([math.sqrt(1-p)*np.eye(2)] +
                                     [math.sqrt(p/3)*Pauli(axis).to_matrix() for axis in 'XYZ']), [q])
            p = noise.get('NoiseAmplitudeDamping', 0)
            if p:
                dm = dm.evolve(Kraus([np.diag([1, math.sqrt(1-p)]), np.array([[0, math.sqrt(p)], [0, 0]])]), [q])
            for field, axis in [('NoisePhaseDamping', 'Z'), ('NoiseBitFlip', 'X')]:
                p = noise.get(field, 0)
                if p:
                    dm = dm.evolve(Kraus([math.sqrt(1-p)*np.eye(2), math.sqrt(p)*Pauli(axis).to_matrix()]), [q])
        return dm

    def gate(dm, op):
        kind, q, args = op['Kind'], op.get('Qubits') or [], op.get('Args') or []
        if kind == 'BARRIER':
            return dm
        if kind == 'RESET':
            return dm.reset(q)
        qc = QuantumCircuit(n)
        method = {'CNOT': 'cx', 'SDG': 'sdg', 'TDG': 'tdg'}.get(kind, kind.lower())
        getattr(qc, method)(*args, *q)
        return channels(dm.evolve(qc), q)

    def density_run(initial, classical_bits, skip_terminal=True):
        branches = [(1.0, initial, [0] * classical_bits)]
        for index, op in enumerate(ops):
            k = op['Kind']
            if skip_terminal and k == 'MEASURE' and index == len(ops)-1:
                continue
            updated = []
            for probability, dm, creg in branches:
                if k == 'MEASURE':
                    pieces = [(probability, dm, creg)]
                    for j, q in enumerate(op.get('Qubits') or list(range(n))):
                        expanded = []
                        targets = op.get('MeasTargets') or []
                        dest = targets[j] if targets else q
                        for weight, state, bits in pieces:
                            for bit in [0, 1]:
                                projector = np.diag([1-bit, bit])
                                collapsed = state.evolve(projector, [q])
                                norm = float(np.trace(collapsed.data).real)
                                if norm > 1e-15:
                                    next_bits = bits.copy()
                                    next_bits[dest] = bit
                                    expanded.append((weight * norm, DensityMatrix(collapsed.data / norm), next_bits))
                                    if len(expanded) > 256:
                                        raise RuntimeError('density branch budget exceeded (256)')
                        pieces = expanded
                    if len(updated) + len(pieces) > 256:
                        raise RuntimeError('density branch budget exceeded (256)')
                    updated.extend(pieces)
                elif k == 'IF':
                    left = op['CondCbit']
                    lhs = creg[left] if left >= 0 else sum(b << q for q, b in enumerate(creg))
                    rhs = creg[op['CondRightBit']] if op['CondRightBit'] >= 0 else op['CondEq']
                    body = (op.get('Then') or ([op['Body']] if op.get('Body') else [])) if lhs == rhs else op.get('Else') or []
                    for child in body:
                        dm = gate(dm, child)
                    updated.append((probability, dm, creg))
                else:
                    updated.append((probability, gate(dm, op), creg))
            branches = updated
            if len(branches) > 256:
                raise RuntimeError('density branch budget exceeded (256)')
        return branches

    initialized = time.perf_counter_ns()
    if req.get('tomography'):
        import itertools
        if n not in (1, 2) or not 1 <= req['classical_bits'] <= 4 or noise.get('NoiseReadout', 0):
            raise RuntimeError('unsupported instrument tomography contract')
        # Informationally complete product-state basis: |0>, |1>, |+>, |+i>.
        # Input preparation is noiseless and outside the program channel.
        single = [np.array(v, dtype=complex) for v in ([1, 0], [0, 1], [1/math.sqrt(2), 1/math.sqrt(2)], [1/math.sqrt(2), 1j/math.sqrt(2)])]
        results = []
        for labels in itertools.product(range(4), repeat=n):
            vector = np.array([1], dtype=complex)
            for label in labels:
                vector = np.kron(vector, single[label])
            branches = density_run(DensityMatrix(np.outer(vector, vector.conj())), req['classical_bits'], False)
            instruments = {}
            for probability, dm, bits in branches:
                key = ''.join(str(b) for b in reversed(bits))
                instruments[key] = instruments.get(key, np.zeros_like(dm.data)) + probability * dm.data
            if abs(sum(np.trace(dm).real for dm in instruments.values()) - 1) > 1e-8:
                raise RuntimeError('instrument lost trace')
            results.append({key: [[float(v.real), float(v.imag)] for v in dm.ravel()] for key, dm in instruments.items()})
        print(json.dumps({'implementation': 'qiskit.quantum_info.DensityMatrix', 'version': importlib.metadata.version('qiskit'), 'inputs': results}))
        sys.exit(0)
    branches = density_run(DensityMatrix.from_label('0' * n), n)
    probabilities = sum(p * dm.probabilities() for p, dm, _ in branches)
    evolution_finished = time.perf_counter_ns()
    expectations = {obs['Name']: sum(p * sum(term['Coeff'] * float(dm.expectation_value(Pauli(word(term))).real)
                                           for term in obs['Terms']) for p, dm, _ in branches)
                    for obs in req['observables']}
    version = importlib.metadata.version('qiskit')
    implementation = 'qiskit.quantum_info.DensityMatrix'
else:
    import quimb.tensor as qtn
    c = qtn.Circuit(n)
    initialized = time.perf_counter_ns()
    for op in ops:
        if op['Kind'] in ('MEASURE', 'BARRIER'):
            continue
        name = {'SDG': 'SDG', 'TDG': 'TDG'}.get(op['Kind'], op['Kind'])
        c.apply_gate(name, *(op.get('Args') or []), *(op.get('Qubits') or []))
    # quimb stores qubit zero as the leading tensor axis.
    state = np.asarray(c.to_dense()).reshape([2] * n).transpose(tuple(reversed(range(n)))).reshape(-1)
    probabilities = np.abs(state) ** 2
    matrices = {'I': np.eye(2), 'X': np.array([[0, 1], [1, 0]]),
                'Y': np.array([[0, -1j], [1j, 0]]), 'Z': np.diag([1, -1])}
    evolution_finished = time.perf_counter_ns()
    expectations = {}
    for obs in req['observables']:
        value = 0.0
        for term in obs['Terms']:
            worked = state.copy().reshape([2] * n)
            for op in term['Ops'] or []:
                axis = n - 1 - op['Qubit']
                worked = np.moveaxis(np.tensordot(matrices[op['Axis']], worked, axes=(1, axis)), 0, axis)
            value += term['Coeff'] * float(np.vdot(state, worked.reshape(-1)).real)
        expectations[obs['Name']] = value
    version = importlib.metadata.version('quimb')
    implementation = 'quimb.tensor.Circuit'

observed = time.perf_counter_ns()
readout = noise.get('NoiseReadout', 0)
if readout:
    for q in range(n):
        flipped = np.arange(len(probabilities)) ^ (1 << q)
        probabilities = (1-readout)*probabilities + readout*probabilities[flipped]
if not np.isfinite(probabilities).all() or abs(float(probabilities.sum())-1) > 1e-8 or np.min(probabilities) < -1e-10:
    raise RuntimeError('invalid backend probabilities')
probabilities = np.maximum(probabilities, 0)
probabilities /= probabilities.sum()
samples = rng.choice(len(probabilities), size=req['shots'], p=probabilities)
bins, counts = np.unique(samples, return_counts=True)
finished = time.perf_counter_ns()
def peak_rss():
    if sys.platform == 'win32':
        import ctypes
        from ctypes import wintypes
        class Counters(ctypes.Structure):
            _fields_ = [('cb', wintypes.DWORD), ('PageFaultCount', wintypes.DWORD)] + [(name, ctypes.c_size_t) for name in
                ('PeakWorkingSetSize', 'WorkingSetSize', 'QuotaPeakPagedPoolUsage', 'QuotaPagedPoolUsage',
                 'QuotaPeakNonPagedPoolUsage', 'QuotaNonPagedPoolUsage', 'PagefileUsage', 'PeakPagefileUsage')]
        kernel = ctypes.WinDLL('kernel32')
        psapi = ctypes.WinDLL('psapi')
        kernel.GetCurrentProcess.restype = wintypes.HANDLE
        psapi.GetProcessMemoryInfo.argtypes = [wintypes.HANDLE, ctypes.POINTER(Counters), wintypes.DWORD]
        counters = Counters()
        counters.cb = ctypes.sizeof(counters)
        if not psapi.GetProcessMemoryInfo(kernel.GetCurrentProcess(), ctypes.byref(counters), counters.cb):
            raise ctypes.WinError()
        return counters.PeakWorkingSetSize
    import resource
    peak = resource.getrusage(resource.RUSAGE_SELF).ru_maxrss
    return peak if sys.platform == 'darwin' else peak * 1024

print(json.dumps({'peak_rss_bytes': peak_rss(), 'counts': {format(int(i), '0'+str(n)+'b'): int(count) for i, count in zip(bins, counts)},
                  'probabilities': probabilities.tolist(), 'expectations': expectations, 'version': version,
                  'implementation': implementation,
                  'timings_ns': {'initialization': initialized-started, 'evolution': evolution_finished-initialized, 'observables': observed-evolution_finished,
                                 'sampling_and_readout': finished-observed}}))
