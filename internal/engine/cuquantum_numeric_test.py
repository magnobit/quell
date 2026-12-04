"""CPU reference tests for adapter mathematics, without claiming GPU execution."""
import importlib.util
from pathlib import Path
import unittest
import numpy as np

spec = importlib.util.spec_from_file_location('quell_cuquantum', Path(__file__).with_name('cuquantum.py'))
adapter = importlib.util.module_from_spec(spec)
spec.loader.exec_module(adapter)


class Mathematics(unittest.TestCase):
    def evolve(self, gates):
        return adapter.evolve({'qubits': 2, 'gates': gates}, np, np.einsum)

    def test_bell_and_bit_order(self):
        state = self.evolve([{'kind': 'H', 'qubits': [0]}, {'kind': 'CNOT', 'qubits': [0, 1]}])
        np.testing.assert_allclose(np.abs(state) ** 2, [.5, 0, 0, .5], atol=1e-14)
        state = self.evolve([{'kind': 'X', 'qubits': [0]}])
        np.testing.assert_allclose(np.abs(state) ** 2, [0, 1, 0, 0], atol=1e-14)

    def test_rotation_and_phase(self):
        theta = .4
        state = self.evolve([{'kind': 'RY', 'qubits': [0], 'args': [theta]}])
        self.assertAlmostEqual(float(np.vdot(state, state * np.array([1, -1, 1, -1])).real), np.cos(theta), places=14)
        state = self.evolve([{'kind': 'H', 'qubits': [0]}, {'kind': 'RZ', 'qubits': [0], 'args': [theta]}, {'kind': 'H', 'qubits': [0]}])
        np.testing.assert_allclose(np.abs(state) ** 2, [np.cos(theta/2)**2, np.sin(theta/2)**2, 0, 0], atol=1e-14)


if __name__ == '__main__':
    unittest.main()
