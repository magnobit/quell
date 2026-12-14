"""Cross-check every hardware provider payload against an independent simulator.

    python payload_crosscheck.py <work dir> [count]

1. Generates random Qiskit circuits (random gates, partial measurement,
   measurement into permuted classical bits) and, a quarter as many again,
   dynamic circuits (mid-circuit measurement, reset, a qubit measured twice,
   a classical bit overwritten), and writes them as OpenQASM 3 to
   <work dir>/in.
2. Runs TestPayloadCrosscheckExport, which sends each circuit through the
   platform path (OpenQASM import -> Quell -> OpenQASM 3 emit) and writes the
   exact program each provider would receive to <work dir>/payloads.json.
3. Evaluates every payload with simulators that share no code with Quell:
   Qiskit's Statevector for IBM (ISA OpenQASM 2, both unrouted and routed
   onto a heavy-hex coupling map, where every two-qubit gate must sit on an
   edge), Quantinuum (OpenQASM 2),
   IonQ (QIS JSON, rotations in radians) and Rigetti (Quil), and Braket's
   LocalSimulator for the OpenQASM 3 that AWS Braket receives, and cirq for
   Google: the cirq.google.api.v2.Program is deserialized with cirq-google's
   own CIRCUIT_SERIALIZER after Quell placed and routed it on the device
   specification of a real Google processor (willow_pink, 105 qubits, from
   cirq-google's templates); cirq's GridDevice for that spec validates its
   qubits, couplers and gates, and cirq.Simulator runs it. Each result
   distribution over the circuit's classical register must equal the
   original Qiskit circuit's (exactly for the statevector checks, within
   sampling error for Braket). Exact distributions come from one small
   branching simulator: every measurement and reset splits the state into
   its outcomes, so mid-circuit measurement is followed exactly; it takes
   each gate's matrix from the provider's own library (Qiskit Operator,
   cirq.unitary), never from Quell.

A provider refusing a circuit (a gate outside its gateset) is reported, not
counted as a failure; a payload that runs and gives a different answer is.
Needs qiskit, amazon-braket-sdk and cirq-google.
"""
import json
import math
import os
import re
import subprocess
import sys

import numpy as np
from qiskit import QuantumCircuit, qasm2, qasm3
from qiskit.circuit.library import (CXGate, CZGate, HGate, RXGate, RYGate, RZGate, SdgGate, SGate, SwapGate, SXdgGate,
                                    SXGate, TdgGate, TGate, XGate, YGate, ZGate)
from qiskit.circuit.random import random_circuit
from qiskit.quantum_info import Statevector

WORK = os.path.abspath(sys.argv[1])
COUNT = int(sys.argv[2]) if len(sys.argv) > 2 else 40
HERE = os.path.dirname(os.path.abspath(__file__))


def run_ops(ops):
    """Exact distribution over the classical register (an int, bit k = c[k])
    of a list of ("u", matrix, qubits) | ("m", qubit, cbit) | ("r", qubit),
    applied in order. A matrix's row index lists its qubits most significant
    first. Each measurement or reset branches on its outcome."""
    used = sorted({q for op in ops for q in (op[2] if op[0] == "u" else [op[1]])})
    idx = {q: i for i, q in enumerate(used)}
    n = max(len(used), 1)
    psi = np.zeros([2] * n, dtype=complex)
    psi[(0,) * n] = 1
    branches = [(1.0, psi, 0)]
    for op in ops:
        nxt = []
        for p, psi, creg in branches:
            if op[0] == "u":
                qs = [idx[q] for q in op[2]]
                k = len(qs)
                u = np.asarray(op[1], dtype=complex).reshape([2] * (2 * k))
                psi = np.moveaxis(np.tensordot(u, psi, axes=(list(range(k, 2 * k)), qs)), list(range(k)), qs)
                nxt.append((p, psi, creg))
                continue
            a = idx[op[1]]
            for bit in (0, 1):
                proj = psi.copy()
                sl = [slice(None)] * n
                sl[a] = 1 - bit
                proj[tuple(sl)] = 0
                w = float(np.sum(np.abs(proj) ** 2))
                if w < 1e-14:
                    continue
                proj /= math.sqrt(w)
                c = creg
                if op[0] == "m":
                    c = (creg | 1 << op[2]) if bit else (creg & ~(1 << op[2]))
                elif bit:  # reset: flip |1> back to |0>
                    proj = np.flip(proj, axis=a)
                nxt.append((p * w, proj, c))
        branches = nxt
    out = {}
    for p, _, c in branches:
        out[c] = out.get(c, 0.0) + p
    return {k: v for k, v in out.items() if v > 1e-12}


def qiskit_ops(qc):
    from qiskit.quantum_info import Operator
    ops = []
    for inst in qc.data:
        name = inst.operation.name
        qs = [qc.find_bit(q).index for q in inst.qubits]
        if name == "barrier":
            continue
        if name == "measure":
            ops.append(("m", qs[0], qc.find_bit(inst.clbits[0]).index))
        elif name == "reset":
            ops.append(("r", qs[0]))
        else:  # Qiskit matrices are little-endian in their qargs
            ops.append(("u", Operator(inst.operation).data, qs[::-1]))
    return ops


def measured_distribution(qc):
    """Exact distribution over the classical register of a Qiskit circuit,
    mid-circuit measurement and reset included."""
    return run_ops(qiskit_ops(qc))


def distribution(probs, pairs):
    out = {}
    for state, p in enumerate(probs):
        if p < 1e-12:
            continue
        key = 0
        for q, c in pairs:
            if state >> q & 1:
                key |= 1 << c
        out[key] = out.get(key, 0.0) + p
    return out


def tvd(a, b):
    return 0.5 * sum(abs(a.get(k, 0) - b.get(k, 0)) for k in set(a) | set(b))


def make_circuits():
    rng = np.random.default_rng(7)
    os.makedirs(os.path.join(WORK, "in"), exist_ok=True)
    refs = {}
    for i in range(COUNT):
        n = int(rng.integers(2, 6))
        body = random_circuit(n, int(rng.integers(3, 9)), max_operands=2 if i % 2 else 3, seed=int(rng.integers(1 << 30)))
        ncl = n + int(rng.integers(0, 3))
        qc = QuantumCircuit(n, ncl)
        qc.compose(body, inplace=True)
        k = n if i % 3 == 0 else int(rng.integers(1, n + 1))
        qs = rng.permutation(n)[:k]
        cs = rng.permutation(ncl)[:k]
        for q, c in zip(qs, cs):
            qc.measure(int(q), int(c))
        name = "c%03d" % i
        with open(os.path.join(WORK, "in", name + ".qasm"), "w") as f:
            f.write(qasm3.dumps(qc))
        refs[name] = measured_distribution(qc)
    for i in range(max(COUNT // 4, 1)):
        n = int(rng.integers(2, 5))
        ncl = n + int(rng.integers(0, 2))
        qc = QuantumCircuit(n, ncl)
        qc.compose(random_circuit(n, int(rng.integers(2, 5)), max_operands=2, seed=int(rng.integers(1 << 30))), inplace=True)
        q1, c1 = int(rng.integers(n)), int(rng.integers(ncl))
        qc.measure(q1, c1)
        if i % 2 == 0:
            qc.reset(q1)
        if i % 3 == 0:  # the same qubit measured again straight away
            qc.measure(q1, int(rng.integers(ncl)))
        qc.compose(random_circuit(n, int(rng.integers(2, 5)), max_operands=2, seed=int(rng.integers(1 << 30))), inplace=True)
        k = int(rng.integers(1, n + 1))
        for q, c in zip(rng.permutation(n)[:k], rng.permutation(ncl)[:k]):  # may overwrite c1
            qc.measure(int(q), int(c))
        name = "d%03d" % i
        with open(os.path.join(WORK, "in", name + ".qasm"), "w") as f:
            f.write(qasm3.dumps(qc))
        refs[name] = measured_distribution(qc)
    return refs


ION = {"h": HGate, "x": XGate, "y": YGate, "z": ZGate, "s": SGate, "si": SdgGate, "t": TGate, "ti": TdgGate,
       "v": SXGate, "vi": SXdgGate, "rx": RXGate, "ry": RYGate, "rz": RZGate}


def ionq_dist(body):
    qc = QuantumCircuit(body["qubits"])
    for g in body["circuit"]:
        name = g["gate"]
        if name == "cnot":
            qc.append(CXGate(), [g["control"], g["target"]])
        elif name == "swap":
            qc.append(SwapGate(), g["targets"])
        elif name in ("rx", "ry", "rz"):
            qc.append(ION[name](g["rotation"]), [g["target"]])  # radians
        else:
            qc.append(ION[name](), [g["target"]])
    return distribution(Statevector(qc).probabilities(), [(m["Qubit"], m["Cbit"]) for m in body["measure"]])


QUIL = {"H": HGate, "X": XGate, "Y": YGate, "Z": ZGate, "S": SGate, "T": TGate, "RX": RXGate, "RY": RYGate,
        "RZ": RZGate, "CNOT": CXGate, "CZ": CZGate, "SWAP": SwapGate}


def quil_dist(text):
    from qiskit.quantum_info import Operator
    ops = []
    for line in text.strip().splitlines():
        line = line.strip()
        if not line or line.startswith("DECLARE"):
            continue
        m = re.match(r"MEASURE (\d+) ro\[(\d+)\]$", line)
        if m:
            ops.append(("m", int(m.group(1)), int(m.group(2))))
            continue
        m = re.match(r"RESET (\d+)$", line)
        if m:
            ops.append(("r", int(m.group(1))))
            continue
        m = re.match(r"([A-Z]+)(?:\(([^)]*)\))? ([\d ]+)$", line)
        if not m:
            raise ValueError("unparsed Quil line: " + line)
        qs = [int(x) for x in m.group(3).split()]
        gate = QUIL[m.group(1)](float(m.group(2))) if m.group(2) else QUIL[m.group(1)]()
        ops.append(("u", Operator(gate).data, qs[::-1]))
    return run_ops(ops)


def braket_dist(source, shots=20000):
    from braket.devices import LocalSimulator
    from braket.ir.openqasm import Program
    res = LocalSimulator().run(Program(source=source), shots=shots).result()
    pairs = [(int(q), int(c)) for c, q in re.findall(r"c\[(\d+)\]\s*=\s*measure\s+q\[(\d+)\]", source)]
    if not pairs and re.search(r"c\s*=\s*measure\s+q\s*;", source):
        n = int(re.search(r"qubit\[(\d+)\]", source).group(1))
        pairs = [(i, i) for i in range(n)]
    col = {int(q): i for i, q in enumerate(res.measured_qubits)}
    out = {}
    for row in res.measurements:
        key = 0
        for q, c in pairs:
            if row[col[q]]:
                key |= 1 << c
        out[key] = out.get(key, 0) + 1 / shots
    return out


def heavyhex_coupling():
    """A distance-3 heavy-hex coupling map (19 qubits), IBM's lattice."""
    from qiskit.transpiler import CouplingMap
    edges = sorted({tuple(sorted(e)) for e in CouplingMap.from_heavy_hex(3).get_edges()})
    out = os.path.join(WORK, "heavyhex_coupling.json")
    with open(out, "w") as f:
        json.dump([list(e) for e in edges], f)
    return set(edges), out


_HEX = {}


def ibm_heavyhex_dist(body):
    """The routed ISA must put every two-qubit gate on a heavy-hex edge; its
    distribution is computed on the qubits it actually uses."""
    qc = qasm2.loads(body, custom_instructions=qasm2.LEGACY_CUSTOM_INSTRUCTIONS)
    active = set()
    for inst in qc.data:
        qs = [qc.find_bit(q).index for q in inst.qubits]
        if inst.operation.name == "barrier":
            continue
        if len(qs) == 2 and tuple(sorted(qs)) not in _HEX["edges"]:
            raise ValueError("two-qubit gate on uncoupled qubits %s" % qs)
        active.update(qs)
    return measured_distribution(qc)  # run_ops simulates only the qubits used


def google_device_spec():
    """willow_pink's DeviceSpecification as cirq-google ships it, written as
    the proto3 JSON Quantum Engine returns in QuantumProcessor.deviceSpec."""
    import glob
    import cirq_google
    from cirq_google.api import v2
    from google.protobuf import json_format, text_format
    path = glob.glob(os.path.join(os.path.dirname(cirq_google.__file__), "devices", "specifications", "willow_pink*"))[0]
    spec = text_format.Parse(open(path).read(), v2.device_pb2.DeviceSpecification())
    out = os.path.join(WORK, "willow_pink_device_spec.json")
    with open(out, "w") as f:
        json.dump(json_format.MessageToDict(spec), f)
    return spec, out


_GOOGLE = {}


def google_dist(body):
    """Exact distribution of a Quantum Engine program, read with cirq-google,
    validated against willow_pink's device (qubits, couplers, gateset) and
    simulated with cirq: no Quell or Qiskit code involved."""
    import cirq
    import cirq_google as cg
    from cirq_google.api import v2
    from cirq_google.api.v2 import program_pb2
    from google.protobuf import any_pb2, json_format
    code = dict(body["program"], **{"@type": "type.googleapis.com/cirq.google.api.v2.Program"})
    packed = json_format.ParseDict(code, any_pb2.Any())
    prog = program_pb2.Program()
    if not packed.Unpack(prog):
        raise ValueError("not a cirq.google.api.v2.Program")
    circuit = cg.CIRCUIT_SERIALIZER.deserialize(prog)
    _GOOGLE["device"].validate_circuit(circuit)
    # Each measurement key and qubit names its classical bit in the export:
    # key "c" (one terminal measurement) or m0, m1, ... (mid-circuit), listed
    # in program order. Moments are scheduled ASAP, so two measurements that
    # write the same classical bit can land in either moment order; Engine
    # returns every key separately, so each outcome is recorded in its own
    # slot here and the register is assembled in program order afterwards.
    cbit = {(m["key"], m["qubit"]): i for i, m in enumerate(body["measure"])}
    ops, seen = [], set()
    for moment in circuit:
        for op in moment:
            if cirq.is_measurement(op):
                key = cirq.measurement_key_name(op)
                for q in op.qubits:
                    k = (key, v2.qubit_to_proto_id(q))
                    if k not in cbit:
                        raise ValueError("measurement %s is not in the classical map" % (k,))
                    seen.add(k)
                    ops.append(("m", q, cbit[k]))
            elif isinstance(op.gate, cirq.ResetChannel):
                ops.append(("r", op.qubits[0]))
            else:
                ops.append(("u", cirq.unitary(op), list(op.qubits)))
    if seen != set(cbit):
        raise ValueError("classical map entries %s are never measured" % (set(cbit) - seen))
    out = {}
    for slots, p in run_ops(ops).items():
        key = 0
        for i, m in enumerate(body["measure"]):
            key = (key | 1 << m["cbit"]) if slots >> i & 1 else (key & ~(1 << m["cbit"]))
        out[key] = out.get(key, 0.0) + p
    return out


def main():
    refs = make_circuits()
    import cirq_google as cg
    spec, spec_path = google_device_spec()
    _GOOGLE["device"] = cg.GridDevice.from_proto(spec)
    _HEX["edges"], hex_path = heavyhex_coupling()
    env = dict(os.environ, QUELL_PAYLOAD_DIR=WORK, QUELL_GOOGLE_DEVICE_SPEC=spec_path, QUELL_IBM_COUPLING=hex_path)
    quell = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
    r = subprocess.run(["go", "test", "./internal/backends", "-run", "TestPayloadCrosscheckExport", "-count=1"],
                       cwd=quell, env=env, capture_output=True, text=True)
    if r.returncode != 0:
        print(r.stdout, r.stderr)
        sys.exit(2)
    payloads = json.load(open(os.path.join(WORK, "payloads.json")))
    stats = {p: {"ok": 0, "refused": 0, "rejected": 0, "wrong": 0} for p in ("braket", "ibm", "ibm_heavyhex", "ionq", "rigetti", "quantinuum", "google")}
    refusals = {p: {} for p in stats}
    imported = 0
    for name, ref in sorted(refs.items()):
        entry = payloads[name]
        if "import" in entry:
            print("import refused %s: %s" % (name, entry["import"]["error"][:100]))
            continue
        imported += 1
        checks = {
            "braket": lambda b: braket_dist(b),
            "ibm": lambda b: measured_distribution(qasm2.loads(b, custom_instructions=qasm2.LEGACY_CUSTOM_INSTRUCTIONS)),
            "ionq": ionq_dist,
            "rigetti": quil_dist,
            "quantinuum": lambda b: measured_distribution(qasm2.loads(b, custom_instructions=qasm2.LEGACY_CUSTOM_INSTRUCTIONS)),
            "google": google_dist,
            "ibm_heavyhex": ibm_heavyhex_dist,
        }
        for prov, fn in checks.items():
            p = entry[prov]
            if "error" in p:
                stats[prov]["refused"] += 1
                reason = re.sub(r"line \d+: ", "", p["error"])[:70]
                refusals[prov][reason] = refusals[prov].get(reason, 0) + 1
                continue
            try:
                got = fn(p["body"])
            except Exception as e:  # the provider's own parser rejects the payload we would send
                stats[prov]["rejected"] += 1
                reason = "PROVIDER REJECTS: " + str(e)[:60]
                refusals[prov][reason] = refusals[prov].get(reason, 0) + 1
                continue
            d = tvd(got, ref)
            limit = 0.03 if prov == "braket" else 1e-6
            if d <= limit:
                stats[prov]["ok"] += 1
            else:
                stats[prov]["wrong"] += 1
                print("WRONG %s %s tvd=%.4g" % (prov, name, d))
    print("\ncircuits: %d generated, %d imported" % (len(refs), imported))
    for prov, s in stats.items():
        print("%-12s ok=%-3d refused=%-3d provider-rejects=%-3d wrong=%d" % (prov, s["ok"], s["refused"], s["rejected"], s["wrong"]))
        for reason, n in sorted(refusals[prov].items(), key=lambda kv: -kv[1])[:4]:
            print("    refused x%d: %s" % (n, reason))
    sys.exit(1 if any(s["wrong"] or s["rejected"] for s in stats.values()) else 0)


if __name__ == "__main__":
    main()
