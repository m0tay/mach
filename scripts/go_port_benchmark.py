#!/usr/bin/env python3
"""Capture staged Go warm command timings against the checked-in baseline."""

import argparse
import hashlib
import json
import platform
import statistics
from pathlib import Path
import subprocess

from benchmark_common import ROOT, benchmark_host, invoke, timings


DEFAULT_BASELINE = next(ROOT.glob("docs/perf/*-v0.15.0-baseline.json"))


GUEST_EXECS = 200


def guest_true_ms(mach, machine, home):
    """Median per-exec cost of /bin/true measured inside the guest, in ms."""
    script = (
        "n=%d; s=$(date +%%s%%N); i=0; "
        "while [ $i -lt $n ]; do /bin/true; i=$((i+1)); done; "
        "e=$(date +%%s%%N); echo $(( (e-s)/n ))" % GUEST_EXECS
    )
    # Warm once, then take several loops and keep the median to resist noise.
    results = []
    for _ in range(6):
        run = invoke(mach, ["-m", machine, "sh", "-c", script], home)
        run.check_returncode()
        results.append(int(run.stdout.strip().splitlines()[-1]) / 1e6)
    return statistics.median(results[1:])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bin-dir", required=True, type=Path)
    parser.add_argument("--benchmark-home", required=True, type=Path)
    parser.add_argument("--machine", required=True)
    parser.add_argument("--baseline", type=Path, default=DEFAULT_BASELINE)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    if platform.system() != "Darwin" or platform.machine() != "arm64" or int(platform.mac_ver()[0].split(".")[0]) < 26:
        parser.error("Apple Silicon macOS 26 or newer is required")
    home = args.benchmark_home.resolve()
    if home == (Path.home() / ".mach").resolve() or not (home / "config.yaml").is_file():
        parser.error("--benchmark-home must contain a dedicated Mach configuration")
    if args.output.resolve().is_relative_to(ROOT):
        parser.error("--output must be outside the checkout")
    with args.baseline.open() as file:
        baseline = json.load(file)
    host = benchmark_host()
    if baseline.get("benchmark_host") != host:
        parser.error("baseline must record matching host model, OS build, and architecture")
    labels = ("status", "vm_list", "warm_true_end_to_end")
    counts = [len(baseline.get("timings", {}).get(label, {}).get("samples_ms", [])) for label in labels]
    if not all(counts) or len(set(counts)) != 1:
        parser.error("baseline must have the same positive number of samples for each benchmark")

    mach, ctl = (args.bin_dir.resolve() / name for name in ("mach", "machctl"))
    for binary in (mach, ctl):
        subprocess.run(["/usr/bin/codesign", "--verify", binary.resolve()], check=True)
    inventory = invoke(ctl, ["vm", "inspect", args.machine, "--json"], home)
    inventory.check_returncode()
    vm = json.loads(inventory.stdout)
    vm = vm.get("machine", vm)
    if vm.get("state") != "running" or not vm.get("id"):
        parser.error("select a running staged Go VM")
    machine = {key: int(vm[key]) for key in ("cpus", "memory_mib", "disk_gib")}
    machine["distro"] = vm["distro"]
    if baseline.get("benchmark_machine") != machine:
        parser.error("baseline and Go benchmark VM distro and resources must match")
    report = {
        "benchmark_host": host,
        "benchmark_machine": machine,
        "binary_sha256": {binary.name: hashlib.sha256(binary.read_bytes()).hexdigest() for binary in (mach, ctl)},
        "baseline_binary_sha256": baseline["binary_sha256"],
        "timings": {},
        "comparison": {},
    }
    with args.output.open("x") as output:
        for label, binary, command in (
            ("status", ctl, ["system", "status"]),
            ("vm_list", ctl, ["vm", "ls"]),
            ("warm_true_end_to_end", mach, ["-m", args.machine, "true"]),
        ):
            sample = timings(binary, command, home, counts[0])
            report["timings"][label] = sample
            baseline_p95 = baseline["timings"][label]["p95_ms"]
            comparison = {"baseline_p95_ms": baseline_p95, "go_p95_ms": sample["p95_ms"]}
            if label in ("status", "vm_list"):
                comparison["meets_baseline_p95"] = sample["p95_ms"] <= baseline_p95
                comparison["under_25_ms"] = sample["p95_ms"] < 25
            if label == "warm_true_end_to_end":
                guest_ms = guest_true_ms(mach, args.machine, home)
                comparison["guest_exec_true_ms"] = guest_ms
                comparison["host_overhead_p95_ms"] = sample["p95_ms"] - guest_ms
                comparison["under_50_ms"] = comparison["host_overhead_p95_ms"] < 50
            report["comparison"][label] = comparison
        json.dump(report, output, indent=2)
        output.write("\n")
    print(args.output)


if __name__ == "__main__":
    main()
