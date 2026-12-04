# Qubit Cloud CPU worker capability contract proposal

Version `quell-cpu-worker-v1`. This design is for the existing Qubit Cloud scheduler and Quell runtime. No worker or scheduler is implemented here.

## Compatibility and placement

| Record | Required fields |
| --- | --- |
| Workload requirement | Schema, source or canonical IR digest, language and IR version, explicit allowed engines, method, precision, width, shots, binding count, measured-wire and ordered destination mapping, required output types, dynamic features, noise and RESET policy, seed policy, verification requirements and deadline |
| Capability advertisement | Schema, worker/stable boot identity, descriptor revision, issued/expiry offsets expressed as UTC instants, core executable SHA-256, compiler and engine build IDs, engine and target, processor, methods and precision, supported operations by mode, supported result types, mapping restrictions, width and shot caps, supported concurrency and cancellation mode |
| Capacity snapshot | Worker ID and boot ID, advertisement digest, monotonically increasing sequence, observed health, free slots and reservable bytes and CPU thread capacity, expiry, memory estimate revision, separately labeled observed RSS |
| Placement decision and lease | Request digest, selected current advertisement digest and worker identity, exact executable digest, reserved bytes and threads, lease TTL, attempt ID and reason. Estimated queue and runtime p50/p95 require a named calibration cohort. Estimated cost carries currency, pricing basis and provenance |
| Completion evidence | Request and lease digests, actual worker/engine/method/precision/executable, ordered binding outcomes, seed or actual generated seed, classical map and result digest, wall/CPU/memory scopes, verification status, structured terminal outcome |

Use decimal strings for int64 seeds and lossless uint64 quantities when crossing JSON/browser boundaries. Use explicit conditional feature sets per method. Terminal classical readout and joint readout are distinct requirements from a quantum histogram. A static-preparation capability alone cannot authorize a dynamic workload. Reject missing hard capabilities, stale advertisements, target or digest mismatch, resource exhaustion and unknown result semantics with stable reason codes. Keep overload/retryable states distinct from permanent incompatibility.

## Ownership and lifecycle

- **Quell** supplies the bounded compiler capability check, memory-plan revision, fixture/error semantics and actual engine/IR identity. A worker must rerun admission against its loaded executable and request.
- **Qubit Cloud** uses existing selector, queue and capacity reservation components. Add weighted bytes/thread reservations to the same lease transaction as slot allocation. Renew only the current worker boot identity. Release reservations idempotently on completion, timeout, cancellation or lease expiry and reject stale completions.
- **Worker client** preserves request order and seed strings. Advertise owned-process termination and cooperative cancellation independently. Use per-request deadlines and report item failure without publishing partial success unless the caller has opted into an explicit partial-outcome contract.
- **Verification** ties requested comparisons and tolerances to actual result digests. Report unavailable verification separately from a negative result. No implicit fallback or capability widening.

## Acceptance gates before integration

1. Boundaries reject over-limit width, shots, memory and threads, unsupported method/precision/results, stale health, and binary mismatches.
2. Concurrent lease tests prove aggregate reservation limits and idempotent release under cancel, timeout, worker crash and retry.
3. Matching fixtures preserve joint distributions, explicit classical destinations, seeded replay and exact provenance.
4. Emit calibrated timing and memory estimates by workload class. Flag out-of-cohort estimates and demonstrated uncertainty. Treat M2 process health and latency measurements as local evidence.
