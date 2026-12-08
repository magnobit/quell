"""Acceptance tests for the Python SDK against a real quell executable.

    QUELL_EXECUTABLE=/path/to/quell python -m unittest test_sdk.py
(or run with the package installed from a wheel that bundles quell).
"""

import math
import unittest

import quell_sdk as q
from quell_sdk import Circuit, InvalidInput, QuellBuildError, QuellClient, UnsupportedCapability

ANSATZ = (Circuit(2)
          .observable("h", "-1.05 * Z(0) + 0.39 * Z(1) + 0.18 * X(0) * X(1)")
          .x(0).ry("theta", 1).cx(1, 0).measure_all())


class Builder(unittest.TestCase):
    def test_source(self):
        c = Circuit(3).h(0).cx(0, 1).rz("phi", 2).measure_all()
        self.assertEqual(c.parameters, ["phi"])
        self.assertIn("PARAM phi", c.source)
        self.assertNotIn("BARRIER", c.source)  # qubit 2 is used, no width pin
        self.assertIn("BARRIER 4", Circuit(5).h(0).source)

    def test_errors(self):
        with self.assertRaises(QuellBuildError):
            Circuit(2).h(2)
        with self.assertRaises(QuellBuildError):
            Circuit(2).cx(1, 1)
        with self.assertRaises(QuellBuildError):
            Circuit(1).rx("1bad", 0)
        with self.assertRaises(QuellBuildError):
            Circuit(1).noise("loud", 0.1)


class Runtime(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.client = QuellClient()

    def test_capabilities(self):
        caps = self.client.capabilities()
        for op in ("sample", "observe", "gradient", "minimize", "state", "translate"):
            self.assertIn(op, caps["operations"])
        self.assertEqual(set(caps["engines"]), set(q.ENGINES))

    def test_sample_every_engine(self):
        bell = Circuit(2).h(0).cx(0, 1).measure_all()
        for engine in q.ENGINES:
            res = self.client.sample(bell, shots=2000, seed=11, engine=engine)
            counts = res["counts"]
            self.assertEqual(counts.get("00", 0) + counts.get("11", 0), 2000, engine)
            self.assertGreater(min(counts["00"], counts["11"]), 850, engine)
            self.assertEqual((res["engine"], res["seed"]), (engine, "11"))

    def test_seed_reproducible(self):
        c = Circuit(3).h(0, 1, 2).measure_all()
        a = self.client.sample(c, shots=500, seed=3)["counts"]
        b = self.client.sample(c, shots=500, seed=3)["counts"]
        self.assertEqual(a, b)

    def test_observe_gradient_minimize(self):
        e = self.client.observe(ANSATZ, "h", params={"theta": 0.7})
        g = self.client.gradient(ANSATZ, "h", params={"theta": 0.7}, method="reverse-adjoint")["theta"]
        step = 1e-6
        fd = (self.client.observe(ANSATZ, "h", params={"theta": 0.7 + step})
              - self.client.observe(ANSATZ, "h", params={"theta": 0.7 - step})) / (2 * step)
        self.assertAlmostEqual(g, fd, places=6)
        nm = self.client.minimize(ANSATZ, "h")
        lb = self.client.minimize(ANSATZ, "h", optimizer="lbfgs")
        self.assertAlmostEqual(nm["value"], lb["value"], places=6)
        self.assertLess(lb["value"], e)
        self.assertTrue(lb["converged"])

    def test_noise_density_matrix_exact(self):
        c = Circuit(1).observable("z", "Z(0)").noise("depolarizing", 0.3).x(0).measure_all()
        self.assertAlmostEqual(self.client.observe(c, "z"), -1.0, places=12)
        self.assertAlmostEqual(self.client.observe(c, "z", engine="density-matrix"), -0.6, places=12)

    def test_state_and_translate(self):
        amp = self.client.state(Circuit(1).h(0))
        self.assertAlmostEqual(abs(amp[0]), 1 / math.sqrt(2), places=12)
        code = self.client.translate(Circuit(2).h(0).cx(0, 1).measure_all(), "qiskit")
        self.assertIn("QuantumCircuit", code)
        with self.assertRaises(Exception):
            self.client.translate("H 0\n", "nope")

    def test_feed_forward(self):
        c = Circuit(2).x(0).measure_into(0, 0)
        with c.if_bit(0, 1):
            c.x(1)
        c.measure_all()
        self.assertEqual(self.client.sample(c, shots=100, seed=2)["counts"], {"11": 100})

    def test_tensor_network_60_qubits(self):
        c = Circuit(60).h(0)
        for i in range(59):
            c.cx(i, i + 1)
        c.observable("ends", "Z(0) * Z(59)").measure_all()
        res = self.client.sample(c, shots=200, seed=1, engine="tensor-network", observables=["ends"])
        self.assertAlmostEqual(res["expectations"]["ends"], 1.0, places=12)
        self.assertEqual(len(res["counts"]), 2)

    def test_errors_map_to_exceptions(self):
        with self.assertRaises(InvalidInput):
            self.client.sample("NOT QUELL\n")
        with self.assertRaises(InvalidInput):
            self.client.sample(Circuit(1).h(0).measure_all(), engine="gpu")
        with self.assertRaises((UnsupportedCapability, InvalidInput)):
            self.client.sample(Circuit(30).h(0).measure_all(), engine="density-matrix")

    def test_library_and_pauli(self):
        src = self.client.library("grover", n=3, marked=[5])
        counts = self.client.sample(src, shots=1000, seed=4)["counts"]
        hits = sum(v for k, v in counts.items() if int(k, 2) & 7 == 5)
        self.assertGreater(hits, 800)
        qaoa = self.client.library("qaoa_maxcut", n=4, edges=[[0, 1], [1, 2], [2, 3], [3, 0]], p=2)
        best = self.client.minimize(qaoa, "cost", optimizer="lbfgs",
                                    start={"gamma0": 0.4, "beta0": 0.3, "gamma1": 0.2, "beta1": 0.1})
        self.assertLess(best["value"], -1.5)
        h = -1.0 * q.Z(0) * q.Z(1) + 0.5 * q.X(0) + 0.25
        c = Circuit(2).observable("h", h).ry(0.7, 0).cx(0, 1).measure_all()
        ref = Circuit(2).observable("h", "-1 * Z(0) * Z(1) + 0.5 * X(0) + 0.25 * I(0)").ry(0.7, 0).cx(0, 1).measure_all()
        self.assertAlmostEqual(self.client.observe(c, "h"), self.client.observe(ref, "h"), places=12)
        self.assertEqual(q.X(0) * q.Y(0) + q.Y(0) * q.X(0), q.PauliSum())
        with self.assertRaises(QuellBuildError):
            Circuit(1).observable("bad", q.X(0) * q.Y(0))

    def test_inverse_and_exp_pauli(self):
        c = Circuit(2)
        def body():
            c.h(0).crz("theta", 0, 1).exp_pauli(0.4, "XY", 0, 1).t(1)
        body()
        with c.inverse():
            body()
        amp = self.client.state(c, params={"theta": 0.7})
        self.assertAlmostEqual(abs(amp[0]), 1.0, places=12)
        with self.assertRaises(QuellBuildError):
            Circuit(2).exp_pauli(1.0, "XQ", 0, 1)

    def test_scoped_noise(self):
        c = Circuit(2).observable("z1", "Z(1)").noise("bit_flip", 0.2, on=["X"], at=[1]).x(0).x(1).measure_all()
        self.assertAlmostEqual(self.client.observe(c, "z1", engine="density-matrix"), -0.6, places=12)
        res = self.client.sample(c, shots=20000, seed=5)
        self.assertAlmostEqual(res["counts"].get("01", 0) / 20000, 0.2, delta=0.02)
        with self.assertRaises(QuellBuildError):
            Circuit(1).noise("readout", 0.1, at=[0])

    def test_evolve(self):
        import math
        times = [0.3, 0.6, 0.9]
        rabi = self.client.evolve(1.15 * q.X(0), times, observables={"z": q.Z(0)})
        for t, z in zip(times, rabi["expectations"]["z"]):
            self.assertAlmostEqual(z, math.cos(2.3 * t), places=7)
        gamma = 0.8
        t1 = self.client.evolve(0 * q.Z(0), times, qubits=1, initial=Circuit(1).x(0),
                                collapse=[math.sqrt(gamma) * q.lowering(0)], observables={"z": q.Z(0)})
        self.assertEqual(t1["method"], "lindblad")
        for t, z in zip(times, t1["expectations"]["z"]):
            self.assertAlmostEqual(z, 1 - 2 * math.exp(-gamma * t), places=7)

    def test_unitary(self):
        s = 2 ** -0.5
        sx = [[(1 + 1j) / 2, (1 - 1j) / 2], [(1 - 1j) / 2, (1 + 1j) / 2]]
        c = Circuit(2).unitary(sx, 0).unitary(sx, 0)
        self.assertAlmostEqual(abs(self.client.state(c)[1]), 1.0, places=10)
        bell = [[s, 0, s, 0], [0, s, 0, s], [0, s, 0, -s], [s, 0, -s, 0]]  # CNOT(0,1) after H(0)
        res = self.client.sample(Circuit(2).unitary(bell, 0, 1).measure_all(), shots=400, seed=2)
        self.assertEqual(set(res["counts"]), {"00", "11"})
        with self.assertRaises(q.QuellBuildError):
            Circuit(1).unitary([[1, 0, 0], [0, 1, 0]], 0)
        g = 0.36
        ad = [[[1, 0], [0, (1 - g) ** 0.5]], [[0, g ** 0.5], [0, 0]]]
        c = Circuit(1).kraus_noise(ad, on=["X"]).x(0).observable("z", "Z(0)").measure_all()
        self.assertAlmostEqual(self.client.observe(c, "z", engine="density-matrix"), 1 - 2 * 0.64, places=12)

    def test_qec(self):
        code = self.client.qec("surface", 3)
        self.assertEqual((code["n"], code["k"], len(code["hx"]), len(code["hz"])), (9, 1, 4, 4))
        d3 = self.client.qec("surface", 3, p=0.03, shots=20000, seed=1)["code_capacity"]
        d5 = self.client.qec("surface", 5, p=0.03, shots=20000, seed=1)["code_capacity"]
        self.assertLess(d5["ci95"][1], d3["ci95"][0])
        with self.assertRaises(q.InvalidInput):
            self.client.qec("toric", 3)
        mem = self.client.qec("surface", 3, rounds=2, p=0.003, shots=2000, circuit=True)
        self.assertIn("MEASURE", mem["circuit"]["source"])
        self.assertTrue(mem["circuit"]["dem"].startswith("error("))
        self.assertLess(mem["memory"]["logical_error_rate"], 0.05)

    def test_detector_error_model(self):
        src = ("NOISE depolarizing2 0.03 ON CNOT\nCNOT 0 2\nCNOT 1 2\nMEASURE 2 -> c[0]\n"
               "MEASURE 0 -> c[1]\nMEASURE 1 -> c[2]\nDETECTOR c[0]\nDETECTOR c[0] c[1] c[2]\n"
               "OBSERVABLE_INCLUDE 0 c[1]\n")
        r = self.client.detector_error_model(src, shots=2000)
        self.assertEqual((r["detectors"], r["observables"]), (2, 1))
        self.assertTrue(r["dem"].startswith("error("))
        self.assertIn("logical_error_rate", r["decoded"])
        ff = ("NOISE depolarizing 0.05 ON H\nH 0\nCNOT 0 2\nMEASURE 0 -> c[0]\nIF c[0] == 1 {\n  H 1\n  Z 1\n  H 1\n}\n"
              "MEASURE 1 -> c[1]\nMEASURE 2 -> c[2]\nDETECTOR c[0] c[1]\nDETECTOR c[0] c[2]\nOBSERVABLE_INCLUDE 0 c[0] c[1]\n")
        e = self.client.detector_error_model(ff, shots=2000)
        self.assertIsNone(e["dem"])
        self.assertIn("IF branch", e["no_dem_reason"])
        self.assertEqual(e["sampled"]["method"], "exact stabilizer simulation")

    def test_module_helpers(self):
        res = q.sample(Circuit(1).x(0).measure_all(), shots=10, seed=1)
        self.assertEqual(res["counts"], {"1": 10})


if __name__ == "__main__":
    unittest.main()
