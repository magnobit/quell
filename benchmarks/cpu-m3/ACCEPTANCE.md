# CPU M3 preregistered acceptance

Compare the existing trajectory and candidate on the unchanged workload at 1, 4 and 16 shots. Require exact fixed-seed histograms, classical and joint readout, seed metadata, nil probabilities and portable result identity. Use the previous M1 binary and independent reference evidence for matching public requests.

Performance gate on uninstrumented Linux amd64 single-worker repeated samples: median elapsed per case and shot count must remain within baseline + max(15%, 0.05 ms). Require at least 20% median improvement for QFT 16 at 4 and 16 shots. Evaluate process variability separately from in-process timings. Take nine serial alternating pairs per case, increasing repeats only if an environment failure invalidates a run. Retain all completed measurements.

Restrict automatic reuse to at least four shots, widths 8 through 16, at least two deterministic flat operations before one terminal measurement, classical capture and zero effective noise. Only known deterministic unitary operations and barriers are permitted. Keep the unchanged trajectory as the comparison and fallback path. Reserve one immutable statevector and reuse one shot workspace. Explicit process RSS and Go allocation measurements have distinct scopes.
