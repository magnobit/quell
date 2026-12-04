"""Summarize either uncompressed or gzip M2 evidence."""
import gzip
import json
from pathlib import Path
from statistics import median
import sys


def ms(values):
    return round(median(values)/1e6, 6)


def main(path):
    read = gzip.open if path.suffix == ".gz" else open
    with read(path, "rb") as f:
        data=json.load(f)
    print("CLI startup control",ms(x["wall_ns"] for x in data["process_startup_control"]))
    for r in data["rows"]:
        print(r["id"], "SDK", ms(x["wall_ns"] for x in r["sdk"]),
              "SDK core",ms(x["phases"]["end_to_end"] for x in r["sdk"]),
              "outside", ms(x["outside_portable_ns"] for x in r["sdk"]),
              "SDK RSS median MiB",median(x["wire_process"]["rss_bytes"] for x in r["sdk"])/2**20,
              "SDK payload bytes median",median(x["wire_process"]["output_bytes"] for x in r["sdk"]))
        for k, mode in r["modes"].items():
            entries=mode["entries"]
            print(k, "items",len(entries), "item ms",ms(x["item_ns"] for x in entries),
                  "serialize ms",ms(x["serialize_ns"] for x in entries),
                  "batch wall per item ms",round(r["metrics"][k]["wall_ns"]/len(entries)/1e6,6),
                  "alloc bytes",median(x["allocated_bytes"] for x in entries),
                  "allocs",median(x["allocations"] for x in entries),
                  "RSS MiB",r["metrics"][k]["rss_bytes"]/2**20,
                  "phases", {key:ms(x["phase_ns"][key] for x in entries) for key in entries[0]["phase_ns"]})
        entries=r["diagnostic"]["entries"]
        print("Split diagnostic", {key:ms(x["phase_ns"][key] for x in entries) for key in entries[0]["phase_ns"]})
        if r["id"]=="qft-16":
            for key in ("canceled","timeout","sdk_cancel","sdk_timeout"):
                print(key,r["metrics"][key])
    print("unsupported",data["unsupported"])


if __name__=="__main__":
    main(Path(sys.argv[1]))
