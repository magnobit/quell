// Copyright 2026 Magnobit, Inc. All rights reserved.
//
// Quell in the browser or Node.js, with nothing to install: the compiler and
// local simulators run as WebAssembly in this process.
//
//   import { loadQuell, Circuit } from "./quell.mjs";
//   const quell = await loadQuell();
//   const bell = new Circuit(2).h(0).cx(0, 1).measureAll();
//   const { counts } = await quell.sample(bell, { shots: 1000, seed: 7 });
//
// Heavy runs block the thread they run on; in a page, load Quell inside a
// Web Worker to keep the UI responsive.

export class QuellError extends Error {}

const isNode = typeof process !== "undefined" && !!process.versions?.node;

async function loadBytes(url) {
  if (isNode) {
    const { readFile } = await import("node:fs/promises");
    const { fileURLToPath } = await import("node:url");
    return readFile(url instanceof URL && url.protocol === "file:" ? fileURLToPath(url) : url);
  }
  const res = await fetch(url);
  if (!res.ok) throw new QuellError(`could not load ${url}: HTTP ${res.status}`);
  return new Uint8Array(await res.arrayBuffer());
}

let loading = null;

/** Load the WebAssembly runtime once and return the Quell API. */
export function loadQuell({ wasmUrl, wasmExecUrl } = {}) {
  if (!loading) loading = start(wasmUrl, wasmExecUrl);
  return loading;
}

async function start(wasmUrl, wasmExecUrl) {
  if (typeof globalThis.Go !== "function") {
    await import(wasmExecUrl ?? new URL("./wasm_exec.js", import.meta.url).href);
  }
  const go = new globalThis.Go();
  const bytes = await loadBytes(wasmUrl ?? new URL("./quell.wasm", import.meta.url));
  const ready = new Promise((resolve) => { globalThis.__quellReady = resolve; });
  const { instance } = await WebAssembly.instantiate(bytes, go.importObject);
  go.run(instance); // returns when the program exits; Quell keeps running
  await ready;
  return new Quell(globalThis.quell);
}

function source(program) {
  if (typeof program === "string") return program;
  if (program && typeof program.source === "string") return program.source;
  throw new QuellError("program must be Quell source text or a Circuit");
}

class Quell {
  #api;
  constructor(api) { this.#api = api; }

  #call(op, program, fields = {}) {
    const req = { ...fields };
    if (program !== undefined) req.source = source(program);
    const out = JSON.parse(this.#api[op](JSON.stringify(req)));
    if (!out.ok) throw new QuellError(out.error);
    return out.data;
  }

  /** Language version, engines and translation targets. */
  info() { return this.#call("info"); }
  /** Parse and check; returns qubits, params, observables, warnings. */
  validate(program) { return this.#call("validate", program); }
  /** Measurement counts (qubit 0 is the rightmost bit). seed: number or decimal string; 0 picks one. */
  sample(program, { shots = 1000, seed = 0, engine = "local-statevector", params = {}, observables = [], strategy = "" } = {}) {
    return this.#call("sample", program, { shots, seed, engine, params, observables, strategy });
  }
  /** Exact expectation value; engine "density-matrix" includes NOISE exactly. */
  observe(program, observable, { params = {}, engine = "" } = {}) {
    return this.#call("observe", program, { observable, params, engine }).value;
  }
  /** d<observable>/d(param) for every parameter. */
  gradient(program, observable, { params = {}, method = "auto", wrt = [] } = {}) {
    return this.#call("gradient", program, { observable, params, method, wrt }).gradient;
  }
  /** Variational minimum: optimizer nelder-mead, lbfgs, adam or gradient-descent. */
  minimize(program, observable, { start = {}, optimizer = "nelder-mead", gradient = "auto", maxIterations = 0, maxEvaluations = 0, learningRate = 0 } = {}) {
    return this.#call("minimize", program, { observable, params: start, optimizer, gradient, maxIterations, maxEvaluations, learningRate });
  }
  /** State vector as [re, im] pairs (at most 16 qubits). */
  state(program, { params = {} } = {}) { return this.#call("state", program, { params }).amplitudes; }
  /**
   * Time evolution (hbar = 1). Operators are lists of terms {re, im?, ops: "X0 Z1"}:
   * evolve({ qubits: 1, hamiltonian: [{ re: 0.5, ops: "X0" }], times: [0.5, 1],
   *          collapse: [[{ re: 0.5, ops: "X0" }, { re: 0, im: 0.5, ops: "Y0" }]],
   *          observables: { z: [{ re: 1, ops: "Z0" }] } })
   */
  evolve(spec) {
    const terms = (h) => (h instanceof PauliSum ? h.toTerms() : h);
    const s = { ...spec, hamiltonian: terms(spec.hamiltonian) };
    if (spec.collapse) s.collapse = spec.collapse.map(terms);
    if (spec.observables) s.observables = Object.fromEntries(Object.entries(spec.observables).map(([k, v]) => [k, terms(v)]));
    if (s.qubits === undefined && spec.hamiltonian instanceof PauliSum) {
      const all = [spec.hamiltonian, ...(spec.collapse || []), ...Object.values(spec.observables || {})].filter((o) => o instanceof PauliSum);
      s.qubits = Math.max(0, ...all.flatMap((o) => [...o.qubits])) + 1;
    }
    return this.#call("evolve", undefined, { evolve: s });
  }
  /** QEC: qec({ family: "surface", size: 3, p: 0.03, shots: 10000 }) returns
   * the code's checks and logicals and, with p, a BP+OSD logical error rate. */
  qec(spec) { return this.#call("qec", undefined, { qec: { ...spec, seed: spec.seed === undefined ? undefined : String(spec.seed) } }); }
  /** Library circuit source, e.g. library("grover", { n: 3, marked: [5] }). */
  library(name, args = {}) { return this.#call("library", undefined, { name, args }); }
  /** Code for qiskit, openqasm, openqasm2, cirq, braket or qsharp. */
  translate(program, target) { return this.#call("translate", program, { target }).code; }
}

const IDENT = /^[A-Za-z_][A-Za-z0-9_]*$/;

/** Build a Quell program with method calls. Angles: numbers or parameter names. */
export class Circuit {
  #n; #params = new Set(); #obs = []; #noise = []; #defs = []; #channels = []; #body = []; #max = -1;
  constructor(numQubits) {
    if (!Number.isInteger(numQubits) || numQubits < 1) throw new QuellError("a circuit needs at least one qubit");
    this.#n = numQubits;
  }
  #q(q) {
    if (!Number.isInteger(q) || q < 0 || q >= this.#n) throw new QuellError(`qubit ${q} is outside 0..${this.#n - 1}`);
    this.#max = Math.max(this.#max, q);
    return String(q);
  }
  #a(a) {
    if (typeof a === "number") {
      if (!Number.isFinite(a)) throw new QuellError(`angle ${a} is not finite`);
      return String(a);
    }
    if (typeof a === "string" && IDENT.test(a)) { this.#params.add(a); return a; }
    throw new QuellError(`angle ${a} must be a number or a parameter name`);
  }
  #add(gate, angles, ...qs) {
    if (new Set(qs).size !== qs.length) throw new QuellError(`${gate} uses a qubit twice`);
    this.#body.push([gate, ...angles.map((a) => this.#a(a)), ...qs.map((q) => this.#q(q))].join(" "));
    return this;
  }
  #each(gate, qs) { if (!qs.length) throw new QuellError(`${gate} needs a qubit`); qs.forEach((q) => this.#add(gate, [], q)); return this; }
  h(...q) { return this.#each("H", q); }   x(...q) { return this.#each("X", q); }
  y(...q) { return this.#each("Y", q); }   z(...q) { return this.#each("Z", q); }
  s(...q) { return this.#each("S", q); }   sdg(...q) { return this.#each("SDG", q); }
  t(...q) { return this.#each("T", q); }   tdg(...q) { return this.#each("TDG", q); }
  sx(...q) { return this.#each("SX", q); } sxdg(...q) { return this.#each("SXDG", q); }
  rx(a, q) { return this.#add("RX", [a], q); } ry(a, q) { return this.#add("RY", [a], q); }
  rz(a, q) { return this.#add("RZ", [a], q); } p(a, q) { return this.#add("P", [a], q); }
  u(t, p, l, q) { return this.#add("U", [t, p, l], q); }
  cx(c, t) { return this.#add("CNOT", [], c, t); } cy(c, t) { return this.#add("CY", [], c, t); }
  cz(a, b) { return this.#add("CZ", [], a, b); }   ch(c, t) { return this.#add("CH", [], c, t); }
  swap(a, b) { return this.#add("SWAP", [], a, b); } iswap(a, b) { return this.#add("ISWAP", [], a, b); }
  crx(a, c, t) { return this.#add("CRX", [a], c, t); } cry(a, c, t) { return this.#add("CRY", [a], c, t); }
  crz(a, c, t) { return this.#add("CRZ", [a], c, t); } cp(a, c, t) { return this.#add("CP", [a], c, t); }
  rxx(a, p, q) { return this.#add("RXX", [a], p, q); } ryy(a, p, q) { return this.#add("RYY", [a], p, q); }
  rzz(a, p, q) { return this.#add("RZZ", [a], p, q); }
  ccx(a, b, t) { return this.#add("CCX", [], a, b, t); } cswap(c, a, b) { return this.#add("CSWAP", [], c, a, b); }
  mcx(controls, t) { return this.#add("MCX", [], ...controls, t); } mcz(controls, t) { return this.#add("MCZ", [], ...controls, t); }
  expPauli(a, word, ...qs) {
    word = word.toUpperCase();
    if (word.length !== qs.length || /[^IXYZ]/.test(word)) throw new QuellError("expPauli needs one I/X/Y/Z letter per qubit");
    this.#body.push(["EXP_PAULI", this.#a(a), word, ...qs.map((q) => this.#q(q))].join(" ")); return this;
  }
  /** Custom unitary on 1-3 qubits, compiled exactly into native gates.
   * matrix: 2^k x 2^k rows of numbers or [re, im] pairs, basis index
   * sum(bit_j << j) with bit j = qubits[j]. */
  unitary(matrix, ...qs) {
    const k = qs.length;
    if (k < 1 || k > 3) throw new QuellError("unitary acts on 1 to 3 qubits");
    if (new Set(qs).size !== k) throw new QuellError("unitary uses a qubit twice");
    if (matrix.length !== 1 << k || matrix.some((r) => r.length !== 1 << k)) throw new QuellError(`unitary on ${k} qubits needs a ${1 << k}x${1 << k} matrix`);
    const num = (x) => { if (!Number.isFinite(x)) throw new QuellError("unitary entries must be finite"); return String(x); };
    const lit = "[" + matrix.map((r) => "[" + r.map((e) => Array.isArray(e) ? `(${num(e[0])} + ${num(e[1])}i)` : `(${num(e)} + 0i)`).join(", ") + "]").join(", ") + "]";
    let h = 0x811c9dc5; for (const ch of lit) { h ^= ch.charCodeAt(0); h = Math.imul(h, 0x01000193) >>> 0; }
    let h2 = 0x9747b28c; for (const ch of lit) { h2 = Math.imul(h2 ^ ch.charCodeAt(0), 0x5bd1e995) >>> 0; }
    const name = "UNITARY_" + h.toString(16).padStart(8, "0") + h2.toString(16).padStart(8, "0");
    const decl = `UNITARY ${name} ${"abc".slice(0, k).split("").join(" ")} = ${lit}`;
    if (!this.#defs.includes(decl)) this.#defs.push(decl);
    this.#body.push([name, ...qs.map((q) => this.#q(q))].join(" ")); return this;
  }
  /** Append the adjoint of the gates fn adds: c.inverse((b) => b.h(0).t(0)) */
  inverse(fn) { const start = this.#body.length; fn(this); const block = this.#body.splice(start); this.#body.push("INV {", ...block, "}"); return this; }
  reset(...q) { return this.#each("RESET", q); }
  barrier(...q) { this.#body.push(["BARRIER", ...q.map((i) => this.#q(i))].join(" ")); return this; }
  measure(...q) { this.#body.push(q.length ? ["MEASURE", ...q.map((i) => this.#q(i))].join(" ") : "MEASURE"); return this; }
  measureAll() { this.#body.push("MEASURE"); return this; }
  observable(name, expr) {
    if (expr instanceof PauliSum) expr = expr.toQuell();
    if (!IDENT.test(name)) throw new QuellError(`observable name ${name} is not an identifier`);
    this.#obs.push(`observable ${name} = ${expr}`); return this;
  }
  /** noise("depolarizing2", 0.01, { on: ["CNOT"], at: [0, 1] }) — on/at are optional. */
  noise(channel, p, { on = [], at = [] } = {}) {
    if (!["depolarizing", "amplitude_damping", "phase_damping", "bit_flip", "phase_flip", "depolarizing2", "readout", "measure_flip"].includes(channel)) throw new QuellError(`unknown noise channel ${channel}`);
    if (!(p >= 0 && p <= 1)) throw new QuellError("noise probability must be in [0, 1]");
    if (channel === "readout" && (on.length || at.length)) throw new QuellError("readout noise cannot be scoped");
    let line = `NOISE ${channel} ${p}`;
    if (on.length) line += " ON " + on.map((g) => { if (!IDENT.test(g)) throw new QuellError(`bad gate ${g}`); return g.toUpperCase(); }).join(" ");
    if (at.length) line += " AT " + at.map((q) => this.#q(q)).join(" ");
    this.#noise.push(line); return this;
  }
  /** Custom Kraus channel: ops are 2x2 or 4x4 matrices of numbers or [re, im]
   * pairs; applied after gates like noise(): krausNoise(ops, { on, at }). */
  krausNoise(ops, { on = [], at = [] } = {}) {
    const d = ops.length ? ops[0].length : 0;
    if (d !== 2 && d !== 4) throw new QuellError("Kraus operators must be 2x2 or 4x4");
    if (ops.some((m) => m.length !== d || m.some((r) => r.length !== d))) throw new QuellError(`Kraus operators must all be ${d}x${d}`);
    const num = (x) => { if (!Number.isFinite(x)) throw new QuellError("Kraus entries must be finite"); return String(x); };
    const lit = "[" + ops.map((m) => "[" + m.map((r) => "[" + r.map((e) => Array.isArray(e) ? `(${num(e[0])} + ${num(e[1])}i)` : `(${num(e)} + 0i)`).join(", ") + "]").join(", ") + "]").join(", ") + "]";
    let h = 0x811c9dc5; for (const ch of lit) { h ^= ch.charCodeAt(0); h = Math.imul(h, 0x01000193) >>> 0; }
    let h2 = 0x9747b28c; for (const ch of lit) { h2 = Math.imul(h2 ^ ch.charCodeAt(0), 0x5bd1e995) >>> 0; }
    const name = "KRAUS_" + h.toString(16).padStart(8, "0") + h2.toString(16).padStart(8, "0");
    const decl = `KRAUS ${name} = ${lit}`;
    if (!this.#channels.includes(decl)) this.#channels.push(decl);
    let line = `NOISE ${name}`;
    if (on.length) line += " ON " + on.map((g) => { if (!IDENT.test(g)) throw new QuellError(`bad gate ${g}`); return g.toUpperCase(); }).join(" ");
    if (at.length) line += " AT " + at.map((q) => this.#q(q)).join(" ");
    this.#noise.push(line); return this;
  }
  append(quell) { quell.trim().split("\n").forEach((l) => this.#body.push(l.trim())); return this; }
  get source() {
    const lines = [];
    if (this.#params.size) lines.push("PARAM " + [...this.#params].sort().join(", "));
    lines.push(...this.#obs, ...this.#channels, ...this.#noise, ...this.#defs);
    if (this.#max < this.#n - 1) lines.push(`BARRIER ${this.#n - 1}`);
    lines.push(...this.#body);
    return lines.join("\n") + "\n";
  }
  toString() { return this.source; }
}

// ---- Pauli-sum algebra (mirrors quell_sdk.pauli) ----
const PRODUCT = { XY: [[0, 1], "Z"], YX: [[0, -1], "Z"], YZ: [[0, 1], "X"], ZY: [[0, -1], "X"], ZX: [[0, 1], "Y"], XZ: [[0, -1], "Y"] };
const cmul = (a, b) => [a[0] * b[0] - a[1] * b[1], a[0] * b[1] + a[1] * b[0]];
const keyOf = (ops) => [...ops.entries()].sort((a, b) => a[0] - b[0]).map(([q, p]) => p + q).join(" ");
const parseKey = (k) => new Map(k ? k.split(" ").map((t) => [Number(t.slice(1)), t[0]]) : []);
const lift = (x) => {
  if (x instanceof PauliSum) return x;
  if (typeof x === "number" && Number.isFinite(x)) return new PauliSum(new Map([["", [x, 0]]]));
  if (Array.isArray(x) && x.length === 2) return new PauliSum(new Map([["", [x[0], x[1]]]]));
  throw new QuellError("PauliSum combines with PauliSums, numbers or [re, im] pairs");
};

/** A linear combination of Pauli strings: Z(0).mul(Z(1)).scale(-1).add(X(0).scale(0.5)).
 * Coefficients are complex [re, im]; products follow X*Y = iZ. */
export class PauliSum {
  constructor(terms = new Map()) {
    this.terms = new Map();
    for (const [k, v] of terms) if (Math.hypot(v[0], v[1]) > 1e-14) this.terms.set(k, [v[0], v[1]]);
  }
  add(o) {
    const out = new Map(this.terms);
    for (const [k, v] of lift(o).terms) { const a = out.get(k) || [0, 0]; out.set(k, [a[0] + v[0], a[1] + v[1]]); }
    return new PauliSum(out);
  }
  neg() { return new PauliSum(new Map([...this.terms].map(([k, v]) => [k, [-v[0], -v[1]]]))); }
  sub(o) { return this.add(lift(o).neg()); }
  scale(c) { return this.mul(c); }
  mul(o) {
    const out = new Map();
    for (const [ka, va] of this.terms) {
      for (const [kb, vb] of lift(o).terms) {
        const ops = parseKey(ka);
        let phase = [1, 0];
        for (const [q, p] of parseKey(kb)) {
          const cur = ops.get(q);
          if (cur === undefined) ops.set(q, p);
          else if (cur === p) ops.delete(q);
          else { const [ph, r] = PRODUCT[cur + p]; phase = cmul(phase, ph); ops.set(q, r); }
        }
        const k = keyOf(ops), c = cmul(cmul(va, vb), phase), a = out.get(k) || [0, 0];
        out.set(k, [a[0] + c[0], a[1] + c[1]]);
      }
    }
    return new PauliSum(out);
  }
  equals(o) {
    o = lift(o);
    const keys = new Set([...this.terms.keys(), ...o.terms.keys()]);
    return [...keys].every((k) => { const a = this.terms.get(k) || [0, 0], b = o.terms.get(k) || [0, 0]; return Math.hypot(a[0] - b[0], a[1] - b[1]) < 1e-12; });
  }
  get qubits() { return new Set([...this.terms.keys()].flatMap((k) => [...parseKey(k).keys()])); }
  isHermitian() { return [...this.terms.values()].every((v) => Math.abs(v[1]) < 1e-12); }
  /** Observable expression in Quell syntax (real coefficients only). */
  toQuell() {
    if (!this.isHermitian()) throw new QuellError("an observable must be Hermitian (real coefficients)");
    if (!this.terms.size) return "0 * I(0)";
    const keys = [...this.terms.keys()].sort((a, b) => (a.split(" ").length - b.split(" ").length) || (a < b ? -1 : a > b ? 1 : 0));
    return keys.map((k, i) => {
      const c = this.terms.get(k)[0];
      const ops = k ? [...parseKey(k)].map(([q, p]) => `${p}(${q})`).join(" * ") : "I(0)";
      const sign = i === 0 ? (c < 0 ? "-" : "") : (c < 0 ? " - " : " + ");
      return `${sign}${Math.abs(c)} * ${ops}`;
    }).join("");
  }
  /** Transport form used by evolve: [{ re, im, ops: "X0 Z1" }, ...]. */
  toTerms() { return [...this.terms].sort((a, b) => (a[0] < b[0] ? -1 : 1)).map(([k, v]) => ({ re: v[0], im: v[1], ops: k })); }
  toString() { return this.isHermitian() ? this.toQuell() : JSON.stringify(this.toTerms()); }
}
const single = (p) => (q) => { if (!Number.isInteger(q) || q < 0) throw new QuellError(`qubit ${q} is not a non-negative integer`); return new PauliSum(new Map([[p + q, [1, 0]]])); };
export const X = single("X"), Y = single("Y"), Z = single("Z");
export const I = () => new PauliSum(new Map([["", [1, 0]]]));
/** sigma- = |0><1| */
export const lowering = (q) => X(q).scale(0.5).add(Y(q).scale([0, 0.5]));
/** sigma+ = |1><0| */
export const raising = (q) => X(q).scale(0.5).sub(Y(q).scale([0, 0.5]));
/** |1><1| */
export const number = (q) => I().scale(0.5).sub(Z(q).scale(0.5));
