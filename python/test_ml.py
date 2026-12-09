"""Tests for batched observe, the fidelity kernel and the PyTorch layer."""
import math
import os
import unittest

import quell_sdk
from quell_sdk import InvalidInput

try:
    import torch
except ImportError:  # pragma: no cover
    torch = None

SRC = """PARAM x0
PARAM x1
PARAM w0
PARAM w1
RY x0 0
RY x1 1
RY w0 0
RZ w1 1
CNOT 0 1
RX w1 1
OBSERVABLE z0 = Z(0)
OBSERVABLE z1 = Z(1)
OBSERVABLE zz = Z(0) Z(1)
"""


@unittest.skipUnless(os.environ.get("QUELL_EXECUTABLE"), "needs a quell executable")
class Batch(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.c = quell_sdk.QuellClient()

    def test_batch_matches_single_calls(self):
        rows = [[0.1 * i, -0.2 * i, 0.3, 0.7] for i in range(9)]
        names = ["x0", "x1", "w0", "w1"]
        r = self.c.observe_batch(SRC, ["z0", "zz"], rows, names=names, gradient=True)
        for i, row in enumerate(rows):
            params = dict(zip(names, row))
            for k, obs in enumerate(["z0", "zz"]):
                self.assertAlmostEqual(r["values"][i][k], self.c.observe(SRC, obs, params=params), places=12)
                g = self.c.gradient(SRC, obs, params=params)
                for n in names:
                    self.assertAlmostEqual(r["gradients"][i][k][n], g[n], places=9)

    def test_cudaq_engine(self):
        try:
            import cudaq  # noqa: F401
        except ImportError:
            self.skipTest("cudaq not installed")
        rows = [[0.3, -0.4, 0.2, 0.9], [1.1, 0.5, -0.7, 0.1]]
        names = ["x0", "x1", "w0", "w1"]
        a = self.c.observe_batch(SRC, ["z0", "zz"], rows, names=names, gradient=True)
        b = self.c.observe_batch(SRC, ["z0", "zz"], rows, names=names, gradient=True, engine="cudaq:qpp-cpu")
        self.assertEqual(b["engine"], "cudaq")
        self.assertEqual(b["cudaq"]["target"], "qpp-cpu")
        for i in range(2):
            for k in range(2):
                self.assertAlmostEqual(a["values"][i][k], b["values"][i][k], places=6)
                for n in names:
                    self.assertAlmostEqual(a["gradients"][i][k][n], b["gradients"][i][k][n], places=6)

    def test_bad_rows(self):
        with self.assertRaises(InvalidInput):
            self.c.observe_batch(SRC, ["z0"], [[1.0, 2.0]])

    def test_kernel(self):
        fm = "PARAM a\nPARAM b\nRY a 0\nRY b 1\n"
        x = [[0.0, 0.0], [1.0, 0.5], [-2.0, 3.0]]
        k = self.c.kernel(fm, x, names=["a", "b"])
        for i in range(3):
            for j in range(3):
                want = math.cos((x[i][0] - x[j][0]) / 2) ** 2 * math.cos((x[i][1] - x[j][1]) / 2) ** 2
                self.assertAlmostEqual(k[i][j], want, places=12)


@unittest.skipUnless(os.environ.get("QUELL_EXECUTABLE") and torch is not None, "needs quell and torch")
class Torch(unittest.TestCase):
    def setUp(self):
        from quell_sdk.torch import QuantumLayer
        torch.manual_seed(0)
        self.layer = QuantumLayer(SRC, ["z0", "z1", "zz"], inputs=["x0", "x1"], weights=["w0", "w1"])

    def test_gradcheck(self):
        from quell_sdk.torch import QuantumFunction
        layer = self.layer
        x = torch.rand(4, 2, dtype=torch.float64, requires_grad=True)
        w = layer.weights.detach().clone().requires_grad_(True)
        spec = dict(client=layer.client, source=layer.source, observables=layer.observables,
                    inputs=layer.input_names, weights=layer.weight_names, method="parameter-shift")
        self.assertTrue(torch.autograd.gradcheck(lambda a, b: QuantumFunction.apply(a, b, spec), (x, w),
                                                 eps=1e-6, atol=1e-5))

    def test_training_reduces_loss(self):
        # Learn weights so that <Z0>, <Z1> match targets produced by known weights.
        from quell_sdk.torch import QuantumLayer
        teacher = QuantumLayer(SRC, ["z0", "z1"], inputs=["x0", "x1"], weights=["w0", "w1"],
                               init=torch.tensor([0.9, -0.4], dtype=torch.float64))
        x = torch.rand(16, 2, dtype=torch.float64) * math.pi
        with torch.no_grad():
            target = teacher(x)
        student = QuantumLayer(SRC, ["z0", "z1"], inputs=["x0", "x1"], weights=["w0", "w1"],
                               init=torch.tensor([0.1, 0.3], dtype=torch.float64))
        opt = torch.optim.Adam(student.parameters(), lr=0.1)
        losses = []
        for _ in range(40):
            opt.zero_grad()
            loss = torch.nn.functional.mse_loss(student(x), target)
            loss.backward()
            opt.step()
            losses.append(loss.item())
        self.assertLess(losses[-1], 0.05 * losses[0])

    def test_hybrid_model(self):
        model = torch.nn.Sequential(torch.nn.Linear(3, 2, dtype=torch.float64), self.layer,
                                    torch.nn.Linear(3, 1, dtype=torch.float64))
        x = torch.rand(5, 3, dtype=torch.float64)
        model(x).sum().backward()
        self.assertIsNotNone(model[0].weight.grad)
        self.assertIsNotNone(self.layer.weights.grad)
        self.assertEqual(model(x[0]).shape, (1,))


if __name__ == "__main__":
    unittest.main()
