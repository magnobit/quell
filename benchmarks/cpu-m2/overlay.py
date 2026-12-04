"""Write a Go build overlay adding diagnostic timers to the trajectory loop."""
import argparse
import json
from pathlib import Path

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("root", type=Path)
parser.add_argument("output", type=Path)
args = parser.parse_args()
source = (args.root / "simulate/simulate.go").resolve()
output = args.output.resolve()
original = source.read_text(encoding="utf-8")
before, separator, rest = original.partition("func runTrajectories(")
assert separator
body, separator2, after = rest.partition("\nfunc applyMeasure(")
assert separator2


def replace(old, new):
    global body
    if body.count(old) != 1:
        raise RuntimeError(f"trajectory source changed at {old!r}")
    body = body.replace(old, new, 1)


replace("\tfor s := 0;", "\tphase := map[string]int64{}\n\tfor s := 0;")
replace("\t\tsv := newExecutionState(ctx, n)", "\t\tmark := time.Now()\n\t\tsv := newExecutionState(ctx, n)")
replace("\t\tfor _, op := range p.Ops {", """
        phase["trajectory_init"] += time.Since(mark).Nanoseconds()
        for _, op := range p.Ops {
            mark = time.Now()
""".rstrip())
replace("\n\t\t}\n\t\t// Final sample", """
            key := "trajectory_quantum_ops"
            switch op.Kind {
            case ir.OpMEASURE:
                key = "trajectory_measurement_and_destinations"
            case ir.OpRESET, ir.OpIF, ir.OpWHILE, ir.OpSWITCH:
                key = "trajectory_dynamic_ops"
            }
            phase[key] += time.Since(mark).Nanoseconds()
        }
        mark = time.Now()
        // Final sample""")
replace("\t\tfor k, v := range one {", """
        phase["trajectory_final_sampling"] += time.Since(mark).Nanoseconds()
        mark = time.Now()
        for k, v := range one {""".lstrip("\n"))
replace("\n\t}\n\tif err := ctx.Err();", """
        phase["trajectory_readout_aggregation"] += time.Since(mark).Nanoseconds()
    }
    if err := ctx.Err();""")
replace("return &Result{ClassicalCounts:", "return &Result{PhasesNS:phase, ClassicalCounts:")
modified = output / "simulate_with_timers.go"
modified.write_text(before+"func runTrajectories("+body+"\nfunc applyMeasure("+after, encoding="utf-8")
(output / "overlay.json").write_text(json.dumps({"Replace":{str(source):str(modified)}}),encoding="utf-8")
