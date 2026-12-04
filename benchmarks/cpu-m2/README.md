# CPU M2 replay

Use the original M1 Linux amd64 executable, exact Stage 7B wheel, Linux Python 3.12 and Go 1.26.11. The runner checks the executable and frozen fixture digests against M1. The benchmark probes are separate from the Quell release binary.

~~~sh
export GOWORK=off GOMAXPROCS=1
mkdir -p /scratch/cpu-m2
go build -o /scratch/cpu-m2/probe ./benchmarks/cpu-m2/probe.go
python -B benchmarks/cpu-m2/overlay.py . /scratch/cpu-m2
go build -overlay=/scratch/cpu-m2/overlay.json -o /scratch/cpu-m2/probe-timed ./benchmarks/cpu-m2/probe.go
python -I -B benchmarks/cpu-m2/run.py /scratch/original-m1/quell /scratch/cpu-m2/probe /scratch/cpu-m2/probe-timed /scratch/cpu-m2
python -B benchmarks/cpu-m2/summarize.py /scratch/cpu-m2/raw.json
go tool pprof -symbolize=none -top /scratch/cpu-m2/qft-16-portable.cpu.pprof
~~~

Run from the core checkout. Install the SDK wheel offline into the interpreter used by the runner. Do not use Python optimization, which disables the parity assertions. The primary evidence was collected using the same pinned Docker image as M1 with networking disabled. Linux `wait4` provides per-child lifetime CPU time and high-water RSS. Fork/exec high-water marks can include Python parent pages, particularly when direct probability vectors are resident.

`raw.json.gz` is the primary evidence. The first repeated run is in `raw-repeat.json.gz`. Both include phase timers, SDK-shaped outputs, exact digests and cancellation results. The raw probability vectors dominate uncompressed size. Profiles were collected in separate processes with unchanged simulator code. The diagnostic overlay adds time counters only, and its resulting values are kept separate from benchmark comparisons. The portable profiles call `portable.Run` directly and do not include Python, CLI startup, or SDK preflight.

The worker proposal is analytical and leaves the existing Qubit Cloud scheduling implementation untouched.
