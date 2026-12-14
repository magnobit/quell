// Node acceptance test for the WebAssembly package: node wasm/test.mjs [distDir]
import assert from "node:assert/strict";
import { pathToFileURL } from "node:url";
import { join, resolve } from "node:path";

const dist = resolve(process.argv[2] ?? join(import.meta.dirname, "dist"));
const { loadQuell, Circuit, QuellError, PauliSum, X, Y, Z, I, lowering, raising, number } = await import(pathToFileURL(join(dist, "quell.mjs")).href);
const quell = await loadQuell();

const info = quell.info();
assert.equal(info.runtime, "wasm");
assert.deepEqual(info.engines.sort(), ["density-matrix", "local-statevector", "stabilizer", "tensor-network"]);

const bell = new Circuit(2).h(0).cx(0, 1).measureAll();
for (const engine of info.engines) {
  const { counts, seed } = quell.sample(bell, { shots: 2000, seed: 5, engine });
  assert.equal((counts["00"] ?? 0) + (counts["11"] ?? 0), 2000, engine);
  assert.ok(counts["00"] > 850 && counts["11"] > 850, engine);
  assert.equal(seed, "5");
}

const ansatz = new Circuit(2).observable("h", "-1.05 * Z(0) + 0.39 * Z(1) + 0.18 * X(0) * X(1)")
  .x(0).ry("theta", 1).cx(1, 0).measureAll();
const e = quell.observe(ansatz, "h", { params: { theta: 0.7 } });
const g = quell.gradient(ansatz, "h", { params: { theta: 0.7 }, method: "reverse-adjoint" }).theta;
const h = 1e-6;
const fd = (quell.observe(ansatz, "h", { params: { theta: 0.7 + h } }) - quell.observe(ansatz, "h", { params: { theta: 0.7 - h } })) / (2 * h);
assert.ok(Math.abs(g - fd) < 1e-6);
const min = quell.minimize(ansatz, "h", { optimizer: "lbfgs" });
assert.ok(min.Value < e && min.Converged);

const noisy = new Circuit(1).observable("z", "Z(0)").noise("depolarizing", 0.3).x(0).measureAll();
assert.ok(Math.abs(quell.observe(noisy, "z", { engine: "density-matrix" }) + 0.6) < 1e-12);

const amps = quell.state(new Circuit(1).h(0));
assert.ok(Math.abs(amps[0][0] - Math.SQRT1_2) < 1e-12);
assert.match(quell.translate(bell, "qiskit"), /QuantumCircuit/);

// New 0.11 syntax runs in the browser build too.
const r = quell.sample("qubit q[3]\nH q[0]\nCNOT q[0] q[1..2]\nMEASURE ALL\n", { shots: 500, seed: 1 });
assert.equal((r.counts["000"] ?? 0) + (r.counts["111"] ?? 0), 500);

// 80-qubit GHZ on the tensor-network engine.
const ghz = new Circuit(80).h(0);
for (let i = 0; i < 79; i++) ghz.cx(i, i + 1);
const big = quell.sample(ghz.measureAll(), { shots: 100, seed: 2, engine: "tensor-network" });
assert.equal(Object.keys(big.counts).length, 2);

assert.equal(quell.sample(bell, { shots: 10, seed: "9007199254740993" }).seed, "9007199254740993");
const grover = quell.library("grover", { n: 3, marked: [5] });
const gc = quell.sample(grover.source, { shots: 1000, seed: 4 }).counts;
const marked = Object.entries(gc).filter(([k]) => (parseInt(k, 2) & 7) === 5).reduce((a, [, v]) => a + v, 0);
assert.ok(marked > 800, `grover hits ${marked}`);
const ev = quell.evolve({ qubits: 1, hamiltonian: [{ re: 1.15, ops: "X0" }], times: [0.3, 0.6], observables: { z: [{ re: 1, ops: "Z0" }] } });
assert.ok(Math.abs(ev.Expectations.z[1] - Math.cos(2.3 * 0.6)) < 1e-7, "evolve rabi");
const sxm = [[[0.5, 0.5], [0.5, -0.5]], [[0.5, -0.5], [0.5, 0.5]]];
const ux = quell.sample(new Circuit(1).unitary(sxm, 0).unitary(sxm, 0).measureAll().source, { shots: 20, seed: 1 }).counts;
assert.deepStrictEqual(ux, { "1": 20 }, "custom unitary sqrt(X)^2");
const kad = [[[1, 0], [0, 0.8]], [[0, 0.6], [0, 0]]];
const kc = new Circuit(1).krausNoise(kad, { on: ["X"] }).x(0).observable("z", "Z(0)").measureAll();
assert.ok(Math.abs(quell.observe(kc, "z", { engine: "density-matrix" }) - (1 - 2 * 0.64)) < 1e-12, "kraus noise");
const qc = quell.qec({ family: "steane", p: 0.01, shots: 2000, seed: 3 });
assert.ok(qc.n === 7 && qc.k === 1 && qc.hx.length === 3 && qc.code_capacity.logical_error_rate < 0.01, "qec steane");
const mem = quell.qec({ family: "repetition", size: 3, rounds: 3, p: 0.01, shots: 2000, circuit: true });
assert.ok(mem.memory.logical_error_rate < 0.05 && mem.circuit.detectors.length === 2 * 3 + 2, "qec memory");
// Pauli algebra
assert.ok(Y(1) instanceof PauliSum);
assert.ok(X(0).mul(Y(0)).equals(Z(0).scale([0, 1])), "X*Y = iZ");
assert.ok(lowering(0).mul(raising(0)).equals(I().sub(number(0))), "sigma- sigma+ = 1 - n");
const hzz = Z(0).mul(Z(1)).scale(-1).add(X(0).add(X(1)).scale(0.5));
assert.strictEqual(hzz.toQuell(), "0.5 * X(0) + 0.5 * X(1) - 1 * Z(0) * Z(1)");
const bellObs = new Circuit(2).h(0).cx(0, 1).observable("zz", Z(0).mul(Z(1))).measureAll();
assert.ok(Math.abs(quell.observe(bellObs, "zz") - 1) < 1e-12, "PauliSum observable");
const rabi = quell.evolve({ hamiltonian: X(0).scale(1.15), times: [0.6], observables: { z: Z(0) } });
assert.ok(Math.abs(rabi.Expectations.z[0] - Math.cos(2.3 * 0.6)) < 1e-7, "evolve with PauliSum");
assert.throws(() => X(0).scale([0, 1]).toQuell(), QuellError);
const hand = quell.qec({ source: "NOISE depolarizing2 0.03 ON CNOT\nCNOT 0 2\nCNOT 1 2\nMEASURE 2 -> c[0]\nMEASURE 0 -> c[1]\nMEASURE 1 -> c[2]\nDETECTOR c[0]\nOBSERVABLE_INCLUDE 0 c[1]\n", shots: 1000 });
assert.ok(hand.detectors === 1 && hand.dem.startsWith("error(") && hand.decoded.shots === 1000, "hand-written DEM");
assert.throws(() => quell.sample("NOT QUELL\n"), QuellError);
assert.throws(() => new Circuit(2).h(3), QuellError);
console.log("wasm acceptance: all checks passed");
