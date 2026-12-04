"""Replay M2 against the original M1 core executable on Linux."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import platform
import subprocess
import tempfile
from threading import Event, Timer
from time import perf_counter_ns

from quell_sdk import ExecutionCanceled, ExecutionTimeout, QuellClient, UnsupportedCapability

CASES = ("bell-4", "qft-16", "sweep-16", "feed_forward-16")


def sha(p):
    return hashlib.sha256(p.read_bytes()).hexdigest()


def process(command, req=None, profile=None):
    env = dict(os.environ)
    if profile:
        env["QUELL_M2_PROFILE"] = str(profile)
    with tempfile.TemporaryFile() as stdin, tempfile.TemporaryFile() as stdout:
        if req is not None:
            stdin.write(json.dumps(req).encode())
            stdin.seek(0)
        start = perf_counter_ns()
        with subprocess.Popen(command, stdin=stdin, stdout=stdout, env=env) as child:
            _, status, usage = os.wait4(child.pid, 0)
            child.returncode = os.waitstatus_to_exitcode(status)
            if child.returncode:
                raise RuntimeError((command, child.returncode))
        elapsed = perf_counter_ns()-start
        stdout.seek(0)
        data = stdout.read()
    return (data, {"wall_ns": elapsed, "rss_bytes": usage.ru_maxrss*1024,
                   "cpu_ns": round((usage.ru_stime+usage.ru_utime)*1e9),
                   "output_bytes":len(data)})


def stable(data):
    return {k:v for k,v in data.items() if k!="timings_ns"}


def expect_error(error, operation):
    start=perf_counter_ns()
    try:
        operation()
    except error as exc:
        return {"status":type(exc).__name__,"elapsed_ns":perf_counter_ns()-start,"message":str(exc)}
    raise AssertionError(f"expected {error.__name__}")


def main():
    ap=argparse.ArgumentParser(description=__doc__)
    for name in ("core","probe","timed_probe","out"):
        ap.add_argument(name,type=Path)
    args=ap.parse_args()
    fixture=Path(__file__).resolve().parent.parent/"cpu-m1/fixtures.v1.json"
    m1=json.loads(fixture.with_name("raw-go.json").read_bytes())
    assert sha(fixture)==m1["fixture_sha256"] and sha(args.core)==m1["core_sha256"]
    client=QuellClient(args.core,expected_sha256=sha(args.core))
    evidence=[]
    controls=[process([str(args.core),"version"])[1] for _ in range(7)]
    for case in json.loads(fixture.read_bytes())["cases"]:
        if case["id"] not in CASES:
            continue
        request={k:case[k] for k in ("source","shots","seed","bindings")}
        common=dict(request,width=case["qubits"],repeat=3,deadlineMS=60_000)
        modes={}
        metrics={}
        for mode in ("direct","portable","batch"):
            mode_request=dict(common,mode=mode)
            data,measure=process([str(args.probe)],mode_request)
            modes[mode]=json.loads(data)
            assert modes[mode]["status"]=="ok", modes[mode]
            metrics[mode]=measure
            # Separate profiled processes. Small Bell requires more items.
            repetitions=16 if case["id"]=="bell-4" else 3
            profile=args.out/f"{case['id']}-{mode}.cpu.pprof"
            process([str(args.probe)],dict(mode_request,repeat=repetitions),profile)
        diagnostic=json.loads(process([str(args.timed_probe)],dict(common,mode="batch"))[0])
        assert diagnostic["status"]=="ok"
        sdk_rows=[]
        m1_case=next(x for x in m1["rows"] if x["id"]==case["id"])
        for index,(portable,batch,timed) in enumerate(zip(modes["portable"]["entries"],modes["batch"]["entries"],diagnostic["entries"],strict=True)):
            binding=case["bindings"][index%len(case["bindings"])]
            start=perf_counter_ns()
            result=client.run(case["source"],shots=case["shots"],seed=case["seed"],bindings=binding)
            wall=perf_counter_ns()-start
            wire=dict(schema="quell-sdk-v1",operation="run",timeout_ms=30000,
                      shots=case["shots"],seed=case["seed"],source=case["source"],bindings=binding)
            raw, usage=process([str(args.core),"sdk"],wire)
            data=json.loads(raw)["data"]
            assert stable(result)==stable(data)==stable(portable["payload"]["data"])==stable(batch["payload"]["data"])==stable(timed["payload"]["data"]), case["id"]
            assert result["joint_readout_counts"]==m1_case["sdk"][index%len(case["bindings"])]["joint_counts"], case["id"]
            sdk_rows.append(dict(wall_ns=wall, outside_portable_ns=wall-result["timings_ns"]["end_to_end"],
                                 phases=result["timings_ns"], wire_process=usage))
        if case["id"]=="qft-16":
            for stop, ms in ((True,60000),(False,10)):
                req=dict(common,mode="batch",preCanceled=stop,deadlineMS=ms)
                fault=json.loads(process([str(args.probe)],req)[0])
                assert fault["status"]==("canceled" if stop else "timeout") and "entries" not in fault
                metrics[fault["status"]]=fault
            client_short=QuellClient(args.core,timeout=.15,expected_sha256=sha(args.core))
            metrics["sdk_timeout"]=expect_error(ExecutionTimeout,lambda:client_short.run(case["source"],shots=case["shots"],seed=case["seed"]))
            event=Event()
            timer=Timer(.04,event.set)
            timer.start()
            try:
                metrics["sdk_cancel"]=expect_error(ExecutionCanceled,lambda:client.run(case["source"],shots=case["shots"],seed=case["seed"],cancel=event))
            finally:
                timer.cancel()
                timer.join()
        evidence.append(dict(id=case["id"], modes=modes, metrics=metrics, diagnostic=diagnostic, sdk=sdk_rows))
        print(case["id"],"PASS",flush=True)
    unsupported=expect_error(UnsupportedCapability,lambda:client.run("X 16\nMEASURE\n",seed="1"))
    data=dict(schema="quell-cpu-m2-v1",core_sha256=sha(args.core),probe_sha256=sha(args.probe),
              timed_probe_sha256=sha(args.timed_probe),fixture_sha256=sha(fixture),
              platform=platform.platform(),python=platform.python_version(), cpu_affinity=sorted(os.sched_getaffinity(0)),
              process_startup_control=controls, capabilities=client.capabilities(),unsupported=unsupported,rows=evidence)
    (args.out/"raw.json").write_text(json.dumps(data,indent=2)+"\n",encoding="utf-8")


if __name__=="__main__":
    main()
