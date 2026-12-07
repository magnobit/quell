# @magnobit/quell (WebAssembly)

Quell's compiler and local simulators compiled to WebAssembly: run quantum programs in a web page or Node.js with nothing installed.

```js
import { loadQuell, Circuit } from "@magnobit/quell";   // or "./quell.mjs"

const quell = await loadQuell();
const bell = new Circuit(2).h(0).cx(0, 1).measureAll();
console.log(quell.sample(bell, { shots: 1000, seed: 7 }).counts);

const ansatz = new Circuit(2).observable("z", "Z(0) * Z(1)").ry("theta", 0).cx(0, 1);
console.log(quell.minimize(ansatz, "z", { optimizer: "lbfgs" }).Value);
console.log(quell.translate(bell, "qiskit"));
```

Quell source text works anywhere a `Circuit` does. Methods: `info`, `validate`, `sample`, `observe`, `gradient`, `minimize`, `state`, `translate`. Engines: `local-statevector`, `density-matrix`, `tensor-network`, `stabilizer`.

In a page, serve `quell.mjs`, `quell.wasm` and `wasm_exec.js` from the same folder (`index.html` is a playground). The download is about 1.9 MB with gzip (7 MB uncompressed). Long runs block the calling thread, so use a Web Worker for big circuits.

Build: `node wasm/build.mjs` (needs Go) writes `wasm/dist/`.
