"""Check the preregistered M3 gate and summarize kernel and SDK evidence."""
import argparse
import json
from pathlib import Path
from statistics import median


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("kernel", type=Path)
    p.add_argument("sdk", type=Path, nargs="?")
    a = p.parse_args()
    raw = json.loads(a.kernel.read_bytes())
    failures = []
    groups = sorted({(r["fixture"], r["shots"]) for r in raw})
    assert len(groups) == 18 and len(raw) == 18 * 18
    for fixture, shots in groups:
        before, after = [
            [r for r in raw if r["fixture"] == fixture and r["shots"] == shots and r["optimized"] == lane]
            for lane in (False, True)
        ]
        assert len(before) == len(after) == 9
        base, candidate = (median(r["wall_ns"] for r in rows) for rows in (before,after))
        improve = 1-candidate/base
        if candidate > base+max(base*.15,50000) or (fixture=="qft-16" and shots>1 and improve<.20):
            failures.append((fixture,shots))
        print(f"{fixture:16} {shots:2} {after[0]['method']:33} {base/1e6:9.4f} {candidate/1e6:9.4f} {improve:8.2%} "
              f"{median(r['allocated_bytes'] for r in before):9g} {median(r['allocated_bytes'] for r in after):9g} "
              f"{median(r['allocations'] for r in before):7g} {median(r['allocations'] for r in after):7g}")
    if a.sdk:
        evidence = json.loads(a.sdk.read_bytes())
        assert len(evidence["rows"]) == 63
        for fixture,shots in sorted({(r["case"],r["shots"]) for r in evidence["rows"]}):
            series = [[s for r in evidence["rows"] if r["case"]==fixture and r["shots"]==shots
                       for s in r["samples"] if s["index"]==i] for i in (0,1)]
            for i, lane in enumerate(series):
                print(f"sdk {fixture:16} {shots:2} {i} {median(s['wall_ns'] for s in lane)/1e6:9.4f} "
                      f"{max(s['lifetime_peak_rss_bytes'] for s in lane)/2**20:9.4f} MiB")
    if failures:
        raise SystemExit(f"NO-GO: {failures}")
    print("PASS preregistered performance gate")


if __name__ == "__main__":
    main()
