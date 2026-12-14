"""Evaluate the checked OpenQASM subset through Qiskit's real importer."""

import importlib.metadata
import itertools
import json
import math
import sys

import numpy as np
import openqasm3
from openqasm3 import ast
import qiskit_qasm3_import
from qiskit.quantum_info import DensityMatrix, Operator


class Unsupported(ValueError):
    pass


def integer(value, minimum, maximum):
    return isinstance(value, ast.IntegerLiteral) and minimum <= value.value <= maximum


def scalar(value):
    if isinstance(value, ast.UnaryExpression) and value.op.name == "-":
        value = value.expression
    return isinstance(value, (ast.IntegerLiteral, ast.FloatLiteral)) and abs(value.value) <= 1e100


def register(value, name, width, whole=False):
    if whole and isinstance(value, ast.Identifier):
        return value.name == name
    return (isinstance(value, ast.IndexedIdentifier) and value.name.name == name
            and len(value.indices) == 1 and isinstance(value.indices[0], list)
            and len(value.indices[0]) == 1 and integer(value.indices[0][0], 0, width - 1))


def validate(program, qubits, bits):
    """Bound register allocation and reject other syntax before importing it."""
    statements = program.statements
    if len(statements) < 3 or program.version not in ("3", "3.0"):
        raise Unsupported("expected OpenQASM 3 with stdgates.inc and q/c registers")
    header, quantum, classical = statements[:3]
    if not isinstance(header, ast.Include) or header.filename != "stdgates.inc":
        raise Unsupported("only stdgates.inc is accepted")
    if not (isinstance(quantum, ast.QubitDeclaration) and quantum.qubit.name == "q"
            and integer(quantum.size, qubits, qubits)):
        raise Unsupported(f"expected qubit[{qubits}] q")
    if not (isinstance(classical, ast.ClassicalDeclaration) and classical.identifier.name == "c"
            and isinstance(classical.type, ast.BitType) and integer(classical.type.size, bits, bits)
            and classical.init_expression is None):
        raise Unsupported(f"expected bit[{bits}] c")
    count = 0

    def block(items, nested=False):
        nonlocal count
        for node in items:
            count += 1
            if count > 128:
                raise Unsupported("OpenQASM operation limit is 128")
            if isinstance(node, ast.QuantumGate):
                arity = {"h": (1, 0), "x": (1, 0), "y": (1, 0), "z": (1, 0),
                         "cx": (2, 0), "rx": (1, 1), "ry": (1, 1), "rz": (1, 1)}
                if (not node.modifiers and node.duration is None
                        and arity.get(node.name.name) == (len(node.qubits), len(node.arguments))
                        and all(scalar(arg) for arg in node.arguments)
                        and all(register(q, "q", qubits) for q in node.qubits)):
                    continue
            elif isinstance(node, ast.QuantumReset) and register(node.qubits, "q", qubits):
                continue
            elif isinstance(node, ast.QuantumBarrier) and len(node.qubits) <= qubits:
                if all(register(q, "q", qubits, whole=True) for q in node.qubits):
                    continue
            elif isinstance(node, ast.QuantumMeasurementStatement) and not nested:
                if (register(node.measure.qubit, "q", qubits) and register(node.target, "c", bits)
                        or isinstance(node.measure.qubit, ast.Identifier)
                        and isinstance(node.target, ast.Identifier)
                        and node.measure.qubit.name == "q" and node.target.name == "c"
                        and qubits == bits):
                    continue
            elif isinstance(node, ast.BranchingStatement) and not nested:
                condition = node.condition
                if (isinstance(condition, ast.BinaryExpression) and condition.op.name == "=="
                        and isinstance(condition.lhs, ast.IndexExpression)
                        and isinstance(condition.lhs.collection, ast.Identifier)
                        and condition.lhs.collection.name == "c"
                        and isinstance(condition.lhs.index, list) and len(condition.lhs.index) == 1
                        and integer(condition.lhs.index[0], 0, bits - 1)
                        and isinstance(condition.rhs, ast.BooleanLiteral)):
                    block(node.if_block, nested=True)
                    block(node.else_block, nested=True)
                    continue
            line = f" at line {node.span.start_line}" if node.span is not None else ""
            raise Unsupported(f"unsupported or out-of-range {type(node).__name__}{line}")

    block(statements[3:])


def evolve(circuit, states, qmap, cmap, indices):
    for item in circuit.data:
        op = item.operation
        wires = [qmap[circuit.find_bit(q).index] for q in item.qubits]
        if op.name == "barrier":
            continue
        updated = {}
        for bits, matrix in states.items():
            if op.name == "measure":
                destination = cmap[circuit.find_bit(item.clbits[0]).index]
                for value in (0, 1):
                    mask = ((indices >> wires[0]) & 1) == value
                    data = matrix * np.outer(mask, mask)
                    record = bits & ~(1 << destination) | (value << destination)
                    updated[record] = updated.get(record, 0) + data
            elif op.name == "if_else":
                bit, expected = op.condition
                bit_index = cmap[circuit.find_bit(bit).index]
                branch = 0 if bool(bits & (1 << bit_index)) == expected else 1
                output = {bits: matrix}
                if branch < len(op.blocks):
                    local_bits = [cmap[circuit.find_bit(c).index] for c in item.clbits]
                    output = evolve(op.blocks[branch], output, wires, local_bits, indices)
                for record, data in output.items():
                    updated[record] = updated.get(record, 0) + data
            else:
                if op.name == "reset":
                    data = DensityMatrix(matrix).reset(wires).data
                else:
                    data = DensityMatrix(matrix).evolve(Operator(op), wires).data
                updated[bits] = data
        states = updated
    return states


def main(request):
    qubits, bits = request["qubits"], request["classical_bits"]
    try:
        program = openqasm3.parse(request["qasm"])
        validate(program, qubits, bits)
        circuit = qiskit_qasm3_import.convert(program)
    except (Unsupported, openqasm3.parser.QASM3ParsingError, qiskit_qasm3_import.ConversionError) as err:
        return {"rejection": str(err) or type(err).__name__}
    if circuit.num_qubits != qubits or circuit.num_clbits != bits:
        raise ValueError("imported register widths differ from validated declarations")
    basis = ([1, 0], [0, 1], [1 / math.sqrt(2)] * 2, [1 / math.sqrt(2), 1j / math.sqrt(2)])
    inputs = []
    for labels in itertools.product(range(4), repeat=qubits):
        vector = np.array([1], dtype=complex)
        for label in labels:
            vector = np.kron(vector, basis[label])
        matrix = np.outer(vector, vector.conj())
        result = evolve(circuit, {0: matrix}, list(range(qubits)), list(range(bits)), np.arange(1 << qubits))
        inputs.append({format(key, f"0{bits}b"): [[v.real, v.imag] for v in data.ravel()]
                       for key, data in result.items()})
    return {"implementation": "qiskit.quantum_info.DensityMatrix",
            "version": importlib.metadata.version("qiskit"),
            "importer_version": importlib.metadata.version("qiskit-qasm3-import"),
            "inputs": inputs}


print(json.dumps(main(json.load(sys.stdin)), allow_nan=False))
