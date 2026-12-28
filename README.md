# Quell

[![Go](https://img.shields.io/badge/Go-1.25+-00ADD8.svg)](https://go.dev)
[![Made by Magnobit](https://img.shields.io/badge/Made%20by-Magnobit-6C3BD1.svg)](https://magnobit.com)

**GitHub visibility is public. The [LICENSE](LICENSE) is still proprietary and says not to copy or disclose this source.** Those two facts disagree. Public visibility is not an open-source grant. Do not change the license or the repository visibility from this README. The recommendation is in [docs/QUELL_OPEN_CORE_RECOMMENDATION.md](docs/QUELL_OPEN_CORE_RECOMMENDATION.md).

**Quell is a provider-neutral quantum programming language and compiler/runtime for portable hybrid quantum-classical workloads, where the target's semantics and capabilities allow it.**

The [MVP release candidate](docs/QUELL_MVP_RC.md) covers local CPU workflows, bounded compiler exports and routing, and local analysis. The [capability manifest](capabilities.yaml) defines the supported subsets and experimental paths. CUDA-Q NVIDIA execution is unverified for this candidate.


This repository is the compiler, IR, optimizer, local simulator, and in-tree `cmd/quell` binary. [quell-cli](https://github.com/magnobit/quell-cli) is a separate Apache-2.0 wrapper. It does not contain this source. QubitLabs and Qubit Cloud are separate products. Local `quell` development does not require them. A public CLI does not make this module open source.

```quell
H 0
CNOT 0 1
MEASURE
```

That's a Bell pair. Three lines. `quell run` simulates it locally. `quell compile` emits Qiskit, OpenQASM 2, OpenQASM 3, Cirq, Braket, or Q#. Submitting to a provider is a separate, authenticated Qubit Cloud step — not a claim that every backend is live from this CLI.

---

## What works today

- `.quell` source: gates, named qubits, `PARAM`, immutable `let` (`bool`, `int`, `float`, `string`), host `fn`, lowercase host `if` expressions, imports, parse-time `gate` macros
- Dynamic control: `IF` / `ELSE`, `WHILE … MAX`, `SWITCH`, mid-circuit `MEASURE`, `RESET`, `ASSERT`, `PAR`
- Canonical IR, conservative optimizer, optional topology routing
- Local statevector simulation and noise (24-qubit cap)
- Compile targets: Qiskit, OpenQASM 2, OpenQASM 3, Cirq, Braket, Q#
- OpenQASM import and Qiskit / Cirq / Q# converters
- CLI, formatter, LSP, git-based packages

Qiskit, Cirq, Q#, CUDA-Q, and OpenQASM are mature projects with their own control flow, simulators, and hardware paths. Quell does not replace them, and it is not faster than them by any published benchmark in this repo. QubitLabs governance, scheduling, provenance, and Verify are platform features, not compiler features.

## SDKs

**Go** (in-process, no other install):

```go
import "github.com/magnobit/quell/sdk"

p, _ := sdk.NewCircuit(2).H(0).CNOT(0, 1).MeasureAll().Program()
res, _ := p.Sample(ctx, sdk.RunOptions{Shots: 1000, Engine: sdk.StateVector})
```

**Python** (not on PyPI yet; build a wheel that bundles the `quell` executable with `python tools/build_wheel.py` from `python/`, then `pip install` it):

```python
import quell_sdk as q
print(q.sample(q.Circuit(2).h(0).cx(0, 1).measure_all(), shots=1000)["counts"])
```

Both offer sampling on every local engine (`local-statevector`, `density-matrix`, `tensor-network`, `stabilizer`), exact `observe`, gradients, `minimize` (Nelder-Mead, L-BFGS, Adam, gradient descent), the state vector and translation to Qiskit, OpenQASM, Cirq, Braket and Q#. See `sdk/` and `python/README.md`.

## Roadmap (not implemented)

QIR as a complete interchange (today: a checked base-profile subset), execution of QIR on qir-runner, a full CUDA-Q IR adapter, any CUDA-Q GPU run, the parameter-shift rule, and package lock enforcement on every fetch. Host `fn`, `let`, `var`, host `if` / `for` / `while`, arrays, qubit registers, `quantum fn`, observables with exact local `expectation`, and host task calls through the existing scheduler are implemented. The current NVIDIA path is an optional Python fallback and must not be described as GPU success when it uses the local simulator.

## Why Quell

Source is a `.quell` file, not a provider SDK. It lowers to canonical IR, then simulates locally or prints a supported target. QubitLabs governance, scheduling, provenance, and Verify sit beside that pipeline. They are not compiler passes.

## Control flow

Compile-time: `FOR` unrolls and `gate` macros expand. Host code evaluates lowercase `if`, `for`, and `while`, plus immutable `let` and mutable `var`, on `bool`, `int`, `float`, and `string`. Dynamic control that the local simulator runs is uppercase `IF` / `ELSE`, `WHILE … MAX`, `SWITCH`, mid-circuit `MEASURE`, `RESET`, and `ASSERT`. Details are in [SPEC.md](SPEC.md).

## Security

Report vulnerabilities as described in [SECURITY.md](SECURITY.md). Do not put provider tokens in a `.quell` file.

## Read next

- Language rules: [SPEC.md](SPEC.md)
- Public learning (QubitLabs, no account): `/quell/learn`, `/quell/examples`, `/quell/why-quell`, `/quell/compare`, `/quell/migrate/qiskit`
- Practice, saved circuits, and the account-bound converter at `/migrate` stay behind sign-in. `quell convert` on a machine with this toolchain does not need a cloud login.

---

## Quick start

The GitHub repository is public, so a clone can succeed. [LICENSE](LICENSE) still restricts copying and disclosure. That is unresolved. External users should use the released [quell-cli](https://github.com/magnobit/quell-cli) binary until Magnobit publishes a license that matches the visibility. Local development of this tree does not need QubitLabs.

```bash
# Build from this tree (Go 1.25+). License still applies.
git clone https://github.com/magnobit/quell
cd quell && go build ./cmd/quell

# Run locally (shows OpenQASM preview)
quell run examples/bell.quell

# Compile to a supported target
quell compile --target qiskit   examples/bell.quell
quell compile --target openqasm examples/bell.quell
quell compile --target cirq     examples/bell.quell
quell compile --target braket   examples/bell.quell

# Disable the IR optimizer (on by default) to see the raw, unoptimized output
quell compile --target qiskit --no-optimize examples/bell.quell

# Local simulation (no provider credentials, no queue time)
quell run examples/bell.quell

# Inspect a circuit on the local statevector (exact, no provider)
quell draw     examples/bell.quell
quell state    examples/bell.quell
quell observe  examples/vqe_ansatz.quell --param theta=0.7
quell gradient examples/vqe_ansatz.quell --param theta=0.7
quell vqe      examples/vqe_ansatz.quell

# Format a .quell file (canonical style: uppercase gate names, aligned comments)
quell fmt --write examples/bell.quell
quell fmt --check examples/bell.quell   # for CI: exits 1 if not already formatted

# Language server for editor integration (diagnostics + format-on-save)
quell lsp

# Package manager — packages are git repos, no hosted registry
quell pkg add github.com/someuser/quell-gates
quell pkg list

# AI assistant (requires ANTHROPIC_API_KEY)
quell ask "how does Grover's algorithm work?"

# Convert existing Qiskit/Cirq Python to Quell
quell convert my_qiskit_circuit.py
```

---

## Docker

No published image is part of this license. Build locally:
```bash
docker build -t quell .
docker run --rm -v $(pwd):/workspace quell run /workspace/examples/bell.quell
docker run --rm -v $(pwd):/workspace quell compile --target qiskit /workspace/examples/bell.quell

# With a config file for hardware backends
docker run --rm \
  -v $(pwd):/workspace \
  -e IBM_QUANTUM_TOKEN=$IBM_QUANTUM_TOKEN \
  -e AWS_ACCESS_KEY_ID=$AWS_ACCESS_KEY_ID \
  -e AWS_SECRET_ACCESS_KEY=$AWS_SECRET_ACCESS_KEY \
  quell run /workspace/examples/bell.quell
```

---

## Named qubits

Name your qubits instead of using indices. The compiler maps names to 0-indexed integers automatically.

```quell
qubit alice, bob

H alice          // same as H 0
CNOT alice bob   // same as CNOT 0 1
MEASURE
```

Multiple declarations work too:
```quell
qubit control
qubit target
qubit ancilla

H control
CCX control target ancilla
MEASURE
```

---

## Backend config

Quell never stores credentials. Credentials live in environment variables, expanded at runtime via `${VAR_NAME}` in the config.

### IBM Quantum

```yaml
# quell.config.yml
backend: ibm
ibm:
  token: ${IBM_QUANTUM_TOKEN}        # API key from quantum.cloud.ibm.com
  instance: ${IBM_QUANTUM_INSTANCE}  # instance CRN: crn:v1:bluemix:public:quantum-computing:<region>:a/<account>:<id>::
  device: ibm_fez
  shots: 1024
```

Quell exchanges the API key for an IAM token, reads the backend's basis gates and coupling map, rewrites the circuit into its native `rz`/`sx`/`x`/`cz` gates (trivial layout, no routing: two-qubit gates must act on coupled qubits), submits it as OpenQASM 3 to IBM Quantum Platform (Sampler V2), and polls until complete. Results are printed as a measurement histogram.

Hardware queues can take hours. Quell follows a submitted job on any provider for up to 24 hours; set `QUELL_POLL_TIMEOUT` (for example `72h` or `30m`) to change that. When the wait ends the provider's job may still be running: Quell does not cancel it.

### AWS Braket

```yaml
backend: aws
aws:
  region: us-east-1
  device: arn:aws:braket:::device/quantum-simulator/amazon/sv1
  s3_bucket: my-braket-results
  s3_prefix: quell-results
  shots: 1000
```

AWS credentials come from environment variables: `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, and optionally `AWS_SESSION_TOKEN`. Quell uses SigV4-signed requests — no AWS SDK required.

### Google Quantum Engine

```yaml
backend: google
google:
  project: my-gcp-project
  processor: rainbow
  shots: 1000
  key_file: /path/to/service-account.json
```

`key_file` is the path to a Google Cloud service account JSON key file with Quantum Engine access. Quell handles JWT creation and OAuth2 token exchange internally. Quantum Engine is access-restricted and expects Cirq-serialized programs; the OpenQASM upload path is not yet validated against it.

### IonQ Cloud

```yaml
backend: ionq
ionq:
  api_key: ${IONQ_API_KEY}
  device: simulator     # or a QPU name, e.g. qpu.harmony
  shots: 1024
```

Quell submits the circuit as OpenQASM 3 to IonQ Cloud's REST job API and polls until complete, same submit → poll → results shape as the other backends.

### Rigetti QCS

```yaml
backend: rigetti
rigetti:
  api_key: ${RIGETTI_API_KEY}
  device: Aspen-M-3
  shots: 1024
```

Rigetti's production stack is normally accessed via pyQuil/gRPC (Quil-T), not a plain REST job API. This adapter targets Rigetti's public REST job-submission surface, modeled with the same submit → poll → results shape as every other Quell backend.

### Azure Quantum

```yaml
backend: azure
azure:
  tenant_id: ${AZURE_TENANT_ID}
  client_id: ${AZURE_CLIENT_ID}
  client_secret: ${AZURE_CLIENT_SECRET}
  subscription_id: ${AZURE_SUBSCRIPTION_ID}
  resource_group: my-resource-group
  workspace: my-quantum-workspace
  location: eastus                 # workspace region
  target: quantinuum.sim.h2-1e
  shots: 500
```

Auth uses the Azure AD OAuth2 client-credentials flow (service principal). Quell exchanges your credentials for a bearer token, uploads the circuit to the workspace's linked storage through a SAS link, creates the job on the regional data plane (`https://<location>.quantum.azure.com`), polls, and reads the output blob. OpenQASM input is accepted by Quantinuum targets; other providers need their own `inputDataFormat` (set via `extra`) and a matching payload.

### D-Wave — QUBO / annealer (not gate Quell)

Gate-model `.quell` cannot run on D-Wave. Use QUBO text instead:

```bash
quell anneal run problem.qubo
```

```
# or // comments
n 2
h 0 -1
h 1 -1
q 0 1 2
```

With `DWAVE_API_TOKEN` and the Ocean SDK, samples go to Leap; otherwise Quell
uses local simulated annealing. Cloud: pick D-Wave and submit `kind=qubo`.
Set `QUELL_DWAVE_REQUIRE_LEAP=1` to refuse the local fallback.

### Local (default)

```yaml
backend: local
local:
  shots: 1024
```

Previews the OpenQASM 3 output. For full simulation use the [QubitLabs Practice](https://qubitlabs.magnobit.com/practice) simulator after sign-in.

The same `.quell` file compiles to the supported targets below. Changing a compile flag does not by itself submit a provider job.

---

## Language reference

Full spec: [SPEC.md](SPEC.md)

### Named qubits

```quell
qubit alice, bob, carol

H alice
CNOT alice bob
CZ bob carol
MEASURE
```

### Gate reference

| Gate | Syntax | Description |
|---|---|---|
| `H` | `H q` | Hadamard — creates superposition |
| `X` | `X q` | Pauli-X (NOT gate) |
| `Y` | `Y q` | Pauli-Y |
| `Z` | `Z q` | Pauli-Z (phase flip) |
| `S` | `S q` | S gate (√Z) |
| `T` | `T q` | T gate (π/8) |
| `SDG` | `SDG q` | Inverse S (S†) |
| `TDG` | `TDG q` | Inverse T (T†) |
| `SX` | `SX q` | √X gate |
| `RX θ` | `RX 1.5708 q` | Rotate around X-axis by θ radians |
| `RY θ` | `RY 1.5708 q` | Rotate around Y-axis by θ radians |
| `RZ θ` | `RZ 1.5708 q` | Rotate around Z-axis by θ radians |
| `P θ` | `P 0.7854 q` | Phase gate — e^iθ on \|1⟩ |
| `CNOT` | `CNOT c t` | Controlled-NOT |
| `CX` | `CX c t` | Alias for CNOT |
| `CZ` | `CZ q0 q1` | Controlled-Z |
| `SWAP` | `SWAP q0 q1` | Swap two qubits |
| `ISWAP` | `ISWAP q0 q1` | iSWAP — SWAP with i phase |
| `CRX θ` | `CRX 1.5708 c t` | Controlled-RX |
| `CRY θ` | `CRY 1.5708 c t` | Controlled-RY |
| `CRZ θ` | `CRZ 1.5708 c t` | Controlled-RZ |
| `CCX` | `CCX c0 c1 t` | Toffoli (controlled-controlled-NOT) |
| `CSWAP` | `CSWAP c q0 q1` | Fredkin (controlled-SWAP) |
| `MEASURE` | `MEASURE` | Measure all qubits |
| `MEASURE n` | `MEASURE 0` | Measure qubit n |

Angles are in radians. Common values: `π/2 = 1.5708`, `π/4 = 0.7854`, `π = 3.1416`.

---

## Compile targets

| Target | Flag | Language | What the printer emits |
|---|---|---|---|
| OpenQASM 3 | `--target openqasm` | OpenQASM | OpenQASM 3 text. Not a claim that every device accepts it. |
| OpenQASM 2 | `--target openqasm2` | OpenQASM | OpenQASM 2 subset |
| Qiskit | `--target qiskit` | Python | Qiskit `QuantumCircuit` source. Qiskit is not IBM-only. |
| Cirq | `--target cirq` | Python | Cirq source. Cirq is not Google-only. |
| Braket SDK | `--target braket` | Python | Amazon Braket SDK source |
| Q# | `--target qsharp` | Q# | Q# source. Q# is not Azure-only. |

```bash
quell compile --target qiskit   --output bell_qiskit.py  examples/bell.quell
quell compile --target openqasm --output bell.qasm        examples/bell.quell
quell compile --target qsharp   --output bell.qs         examples/bell.quell
```

---

## Use as a Go library

```go
import "github.com/magnobit/quell/compile"

// Compile Quell source to one supported target (optimizer enabled by default)
result, err := compile.Compile(`
  qubit alice, bob
  H alice
  CNOT alice bob
  MEASURE
`, compile.Qiskit)

// Or get warnings and optimizer notes alongside the compiled code, and
// control whether the IR optimizer runs:
r, err := compile.CompileWithWarnings(src, compile.Qiskit, true /* optimize */)
r.Code           // compiled source
r.Warnings       // non-fatal semantic warnings (e.g. missing MEASURE)
r.OptimizerNotes // e.g. "removed 2 redundant gate(s) on qubit 0"
```

Available targets: `compile.Qiskit`, `compile.OpenQASM`, `compile.OpenQASM2`, `compile.Cirq`, `compile.Braket`, `compile.QSharp`. `compile.CompileMany` parses and optimizes once, then emits each target.

For real hardware execution (what quell-cli and Qubit Cloud's hosted API both use), see `github.com/magnobit/quell/execute` — it re-exports the per-backend credential types and `RunIBM`/`RunAWS`/`RunGoogle`/`RunRigetti`/`RunIonQ`/`RunAzure`/`RunDWave`, plus `Config`/`Load`/`Default` for `quell.config.yml`-based callers, so nothing outside this module needs to touch `internal/backends` or `internal/config` directly.

---

## Repository structure

```
quell/
├── cmd/quell/            — Internal/dev CLI entry point (the public artifact is the quell-cli repo, not this)
├── compile/              — Public Go API (github.com/magnobit/quell/compile)
├── execute/              — Public Go API for real hardware execution (github.com/magnobit/quell/execute) — what quell-cli and Qubit Cloud's hosted API both import, since Go's internal/ visibility rules block them from reaching internal/backends or internal/config directly
├── format/               — Public Go API for the canonical formatter (github.com/magnobit/quell/format) — quell fmt
├── lsp/                  — Public Go API for the language server (github.com/magnobit/quell/lsp) — quell lsp, JSON-RPC/stdio
├── pkgmgr/               — Public Go API for the package manager (github.com/magnobit/quell/pkgmgr) — quell pkg, git-based fetch into .quell/pkg/
├── internal/
│   ├── parser/           — Quell source → circuit AST (named qubit support, file imports — see imports.go)
│   ├── ir/               — Backend-independent IR (parser AST → ir.Program)
│   ├── optimizer/        — Conservative IR optimizer passes
│   ├── compiler/         — IR → OpenQASM 3 / Qiskit / Cirq / Braket
│   ├── backends/         — Hardware runners: IBM, AWS Braket, Google, IonQ, Rigetti, Azure Quantum
│   └── config/           — quell.config.yml reader + ${ENV_VAR} expansion
├── examples/
│   ├── bell.quell        — Bell pair
│   ├── ghz.quell         — 3-qubit GHZ state
│   ├── grover.quell      — Grover's search (target |11⟩)
│   ├── teleport.quell    — Quantum teleportation
│   └── named_qubits.quell — Named qubit demo
├── Dockerfile            — Multi-stage build (scratch-based static binary), internal use only
├── SPEC.md               — Full language specification
├── SECURITY.md           — Vulnerability reporting
└── LICENSE               — Proprietary — see LICENSE
```

---

## Bell pair — the same circuit in other toolchains

Line count is not a quality score. These listings are the same entanglement pattern, written in each toolchain's own style.

**Quell**
```quell
H 0
CNOT 0 1
MEASURE
```

**Qiskit**
```python
from qiskit import QuantumCircuit
qc = QuantumCircuit(2, 2)
qc.h(0)
qc.cx(0, 1)
qc.measure_all()
```

**Cirq**
```python
import cirq
q = cirq.LineQubit.range(2)
circuit = cirq.Circuit([cirq.H(q[0]), cirq.CNOT(q[0], q[1]), cirq.measure(*q)])
```

**Braket**
```python
from braket.circuits import Circuit
circuit = Circuit().h(0).cnot(0, 1)
```

---

## Internal development checklist

- Every new gate must be implemented in every target listed in `compile.Targets` (Qiskit, OpenQASM 3, OpenQASM 2, Cirq, Braket, Q#)
- Run `go test ./...` before submitting
- Add `// Copyright 2026 Magnobit, Inc. All rights reserved.` to new files
- New backends go in `internal/backends/`

---

## License

[LICENSE](LICENSE) is proprietary: confidential, all rights reserved, do not disclose. Copyright 2026 [Magnobit, Inc.](https://magnobit.com)

The GitHub repository is public. That does not replace the license. [quell-cli](https://github.com/magnobit/quell-cli) is Apache-2.0 and does not contain this source. See [docs/QUELL_OPEN_CORE_RECOMMENDATION.md](docs/QUELL_OPEN_CORE_RECOMMENDATION.md). Capability status is [capabilities.yaml](capabilities.yaml).
