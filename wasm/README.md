# @magnobit/quell (WebAssembly)

Quell's compiler and local simulators compiled to WebAssembly: run quantum programs in a web page or Node.js with nothing installed. The package is not on npm yet: build it with the command at the end and import `./quell.mjs` from `wasm/dist/`.

```js
import { loadQuell, Circuit } from "@magnobit/quell";   // or "./quell.mjs"

const quell = await loadQuell();
const bell = new Circuit(2).h(0).cx(0, 1).measureAll();
console.log(quell.sample(bell, { shots: 1000, seed: 7 }).counts);

const ansatz = new Circuit(2).observable("z", "Z(0) * Z(1)").ry("theta", 0).cx(0, 1);
console.log(quell.minimize(ansatz, "z", { optimizer: "lbfgs" }).Value);
console.log(quell.translate(bell, "qiskit"));
```

Quell source text works anywhere a `Circuit` does. Methods: `info`, `validate`, `sample`, `observe`, `gradient`, `minimize`, `state`, `translate`, `library`, `evolve`, `qec`. Engines: `local-statevector`, `density-matrix`, `tensor-network`, `stabilizer`.

Pauli algebra, custom gates and channels:

```js
import { X, Z, lowering } from "@magnobit/quell";
const h = Z(0).mul(Z(1)).scale(-1).add(X(0).add(X(1)).scale(0.5));   // -Z0 Z1 + 0.5 (X0 + X1)
const c = new Circuit(2).observable("h", h)
  .unitary([[[0.5, 0.5], [0.5, -0.5]], [[0.5, -0.5], [0.5, 0.5]]], 0)    // sqrt(X), entries [re, im]
  .krausNoise([[[1, 0], [0, 0.95]], [[0, 0.3122], [0, 0]]], { on: ["CNOT"] })
  .cx(0, 1);
quell.observe(c, "h", { engine: "density-matrix" });
quell.evolve({ hamiltonian: X(0), times: [0.5, 1], collapse: [lowering(0).scale(0.3)], observables: { z: Z(0) } });
quell.qec({ family: "surface", size: 3, rounds: 3, p: 0.002, shots: 10000 });
```

In a page, serve `quell.mjs`, `quell.wasm` and `wasm_exec.js` from the same folder (`index.html` is a playground). The download is about 1.9 MB with gzip (7 MB uncompressed). Long runs block the calling thread, so use a Web Worker for big circuits.

Build: `node wasm/build.mjs` (needs Go) writes `wasm/dist/`.
