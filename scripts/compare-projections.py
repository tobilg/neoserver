"""Run paired loopback benchmarks using the repository projection fixtures."""
import argparse
import json
from pathlib import Path
import os
import shutil
import statistics
import subprocess
import tempfile

WORKLOADS = "features,wfs,wms,wcs,map,mvt,archive,metadata"
RUNNER = Path(__file__).resolve().parents[1] / "testing/projections/run.mjs"


def benchmark(binary, output, clients, samples, workloads, projected=False):
    if (output / "summary.json").exists():
        raise FileExistsError(f"Refusing to overwrite an existing run in {output}")
    output.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ, WORKLOADS=workloads, SEED="0", SOAK_SECONDS="0",
               CHECK_SEARCH="0", CHECK_OPENLAYERS="0",
               UNCACHED_FEATURES="1" if projected else "0")
    # Keep raw samples and fixture hashes. Repeated runs need not retain
    # a duplicate of the synthetic data or the encrypted test catalog.
    with tempfile.TemporaryDirectory() as scratch:
        with (output / "run.log").open("w") as log:
            result = subprocess.run(
                ["node", str(RUNNER), str(binary), scratch, str(samples), str(clients),
                 "10", "2" if projected else "0"],
                env=env, stdout=log, stderr=subprocess.STDOUT,
            )
        for path in Path(scratch).glob("run-*/*"):
            if path.suffix in {".json", ".log"}:
                shutil.copyfile(path, output / path.name)
        result.check_returncode()
    metrics = json.loads((output / "summary.json").read_text())
    usage = json.loads((output / "usage.json").read_text())
    if usage["exit_code"] or any(row["errors"] for row in metrics["workloads"]):
        raise ValueError(f"Unsuccessful run in {output}")
    return {
        "rss": usage["peak_rss_bytes"],
        **{("features" if projected else row["name"]) + "_" + key: row[key]
           for row in metrics["workloads"] for key in ["p95", "rps"]},
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("baseline", type=Path)
    parser.add_argument("candidate", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--clients", nargs="+", type=int, default=[1, 8, 32])
    parser.add_argument("--pairs", type=int, default=5)
    parser.add_argument("--samples", type=int, default=1000)
    parser.add_argument("--workloads", default=WORKLOADS,
                        help="Comma-separated subset of the default workloads")
    parser.add_argument("--regional", action="store_true",
                        help="Compare uncached EPSG:3857 and EPSG:7791 on the candidate alone")
    args = parser.parse_args()
    if min(args.pairs, args.samples, *args.clients) < 1:
        parser.error("clients, pairs and samples must be positive")
    if set(args.workloads.split(",")) - set(WORKLOADS.split(",")):
        parser.error("unknown workload")
    binaries = {"base": args.baseline.resolve(), "candidate": args.candidate.resolve()}
    selected = dict.fromkeys(binaries, args.workloads)
    if args.regional:
        binaries["base"] = binaries["candidate"]
        selected = {"base": "mercator", "candidate": "regional"}
    for clients in args.clients:
        root = args.output / str(clients)
        ratios = {}
        for pair in range(args.pairs):
            measured = {}
            manifests = []
            for name in list(binaries)[::(-1 if pair % 2 else 1)]:
                output = root / str(pair) / name
                print(f"{clients} clients, pair {pair + 1}, {name}", flush=True)
                measured[name] = benchmark(binaries[name], output, clients, args.samples,
                                           selected[name], args.regional)
                manifests.append(json.loads((output / "manifest.json").read_text())["files"])
            if manifests[0] != manifests[1]:
                changed = [key for key, value in manifests[0].items() if manifests[1].get(key) != value]
                raise ValueError(f"Pair has different input hashes for {changed}")
            for key, original in measured["base"].items():
                ratios.setdefault(key, []).append(100 * (measured["candidate"][key] / original - 1))
            report = {key: {"median_percent": round(statistics.median(values), 2),
                            "paired_percent": [round(n, 2) for n in values]}
                      for key, values in ratios.items()}
            (root / "changes.json").write_text(json.dumps(report, indent=2) + "\n")


if __name__ == "__main__":
    main()
