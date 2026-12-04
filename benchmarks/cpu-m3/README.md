# CPU M3 benchmark replay

Read the preregistered [acceptance gate](ACCEPTANCE.md) before interpreting results. The measurements were run in Linux amd64 Docker with networking disabled, Go 1.26.11, `GOMAXPROCS=1`, Python 3.12.16, the pinned Stage 7A wheelhouse and the accepted Stage 7B SDK wheel. Run the Go test binary from the repository's simulator directory so it resolves the sibling frozen M1 fixtures.

~~~sh
export GOWORK=off GOMAXPROCS=1 OMP_NUM_THREADS=1 OPENBLAS_NUM_THREADS=1
go test -c -o /scratch/simulate.test ./simulate
go build -o /scratch/optimized ./cmd/quell
(cd simulate && QUELL_M3_RAW=/scratch/kernel.json /scratch/simulate.test -test.run='^TestM3TerminalPrefixParity$' -test.count=1)
python -I -B benchmarks/cpu-m3/sdk_compare.py /scratch/original-m1/quell /scratch/optimized /scratch/sdk.json
python -B benchmarks/cpu-m3/summarize.py /scratch/kernel.json /scratch/sdk.json
~~~

The public SDK comparison verifies binary identities and the unchanged M1 fixture bytes. Go pair timings bracket the simulation call. Allocation and allocated-byte counts are Go runtime deltas. The separately measured SDK wall clock covers fork/exec, core execution, wire serialization and its descriptor lifetime, with parent result parsing outside the clock. Linux `wait4` RSS covers the child lifetime, can include inherited pages before exec and cannot isolate the simulator heap. Workspace accounting is an independent bounded-buffer calculation.

No benchmark setup changes the Stage 7B SDK or M1 evidence.
