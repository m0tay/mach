#!/usr/bin/env python3
"""Capture Rust CLI behavior and timings on the dedicated migration test host."""

import argparse
import hashlib
import json
import math
import os
import platform
from pathlib import Path
import re
import shutil
import statistics
import subprocess
import time


ROOT = Path(__file__).resolve().parents[1]
FIXTURES = ROOT / "tests/fixtures/rust-v0.15.0"
ANSI = re.compile(r"\x1b\[[0-9;]*m")


def invoke(binary, args, home, timeout=30):
    return subprocess.run(
        [binary, *args],
        env={**os.environ, "MACH_HOME": str(home), "LC_ALL": "C"},
        stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
        timeout=timeout, check=False, text=True, encoding="utf-8",
    )


def characterize(mach, ctl, home):
    home.mkdir(mode=0o700)
    for name, filename in (("baseline-user", "machine.yaml"), ("mach-system", "machine.json")):
        directory = home / "machines" / name
        directory.mkdir(parents=True)
        shutil.copyfile(FIXTURES / filename, directory / filename)
    shutil.copyfile(FIXTURES / "config.yaml", home / "config.yaml")

    cases = [
        (mach, ["--version"], 0, "0.15.0"),
        (mach, ["--help"], 0, "Usage:"),
        (mach, ["ls"], 0, "baseline-user"),
        (mach, ["inspect", "baseline-user"], 1, "machctl inspect"),
        (ctl, ["list", "--system"], 0, "mach-system"),
        (ctl, ["inspect", "baseline-user", "--json"], 0, '"name": "baseline-user"'),
        (ctl, ["inspect", "missing"], 1, "machine 'missing' not found"),
        (ctl, ["config", "get", "default_machine"], 0, "baseline-user"),
        (ctl, ["config", "get", "default_memory_mib"], 0, "3072"),
        (ctl, ["config", "get", "system_memory_mib"], 0, "5120"),
        (ctl, ["config", "get", "default_disk_gib"], 0, "25"),
        (ctl, ["config", "get", "k8s.was_running"], 0, "false"),
        (ctl, ["config", "get", "docker.was_running"], 0, "false"),
        (ctl, ["completion", "bash"], 0, "complete"),
        (ctl, ["unknown-subcommand"], 2, "unrecognized subcommand"),
    ]
    results = []
    for binary, args, code, marker in cases:
        result = invoke(binary, args, home)
        stdout, stderr = (
            ANSI.sub("", stream).replace(str(home), "<MACH_HOME>")
            for stream in (result.stdout, result.stderr)
        )
        results.append({
            "argv": [binary.name, *args], "exit": result.returncode,
            "stdout": stdout, "stderr": stderr,
            "matches_expected": result.returncode == code and marker in stdout + stderr,
        })
    system = home / "machines/mach-system"
    migrated = (system / "machine.yaml").is_file() and not (system / "machine.json").exists()
    return {"cases": results, "rust_rewrites_legacy_machine_json": migrated}


def timings(binary, args, home, count, timeout=30, warmups=5):
    for _ in range(warmups):
        invoke(binary, args, home, timeout).check_returncode()
    samples = []
    for _ in range(count):
        start = time.perf_counter_ns()
        result = invoke(binary, args, home, timeout)
        elapsed = time.perf_counter_ns() - start
        if result.returncode:
            raise RuntimeError(f"{binary.name} {args}: {result.returncode}\n{result.stderr}")
        samples.append(elapsed / 1e6)
    return {
        "samples_ms": samples,
        "median_ms": statistics.median(samples),
        "p95_ms": sorted(samples)[math.ceil(0.95 * len(samples)) - 1],
    }


def benchmark_host():
    return {
        "platform": platform.platform(),
        "model": subprocess.check_output(["/usr/sbin/sysctl", "-n", "hw.model"], text=True).strip(),
        "os_build": subprocess.check_output(["/usr/bin/sw_vers", "-buildVersion"], text=True).strip(),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--bin-dir", type=Path, required=True)
    parser.add_argument("--output-dir", type=Path, required=True, help="new directory outside the checkout")
    parser.add_argument("--benchmark-home", type=Path, help="isolated MACH_HOME with a running benchmark VM")
    parser.add_argument("--machine", help="name of the running task-owned VM")
    parser.add_argument("--samples", type=int, default=50)
    args = parser.parse_args()
    if platform.system() != "Darwin" or platform.machine() != "arm64":
        parser.error("a macOS Apple Silicon host is required")
    if bool(args.benchmark_home) != bool(args.machine) or args.samples < 1:
        parser.error("provide both --benchmark-home and --machine for timings and a positive sample count")

    output = args.output_dir.resolve()
    if output.is_relative_to(ROOT):
        parser.error("--output-dir must be outside the checkout")
    mach, ctl = (args.bin_dir.resolve() / name for name in ("mach", "machctl"))
    for binary in (mach, ctl):
        subprocess.run(["codesign", "--verify", binary], check=True)
        version = subprocess.check_output([binary, "--version"], text=True)
        if version.strip().split()[-1] != "0.15.0":
            parser.error(f"{binary} must be the signed Rust v0.15.0 binary")

    output.mkdir(mode=0o700)
    characterization = characterize(mach, ctl, output / "state")
    report = {
        "host": platform.platform(),
        "macos": platform.mac_ver()[0],
        "binary_sha256": {binary.name: hashlib.sha256(binary.read_bytes()).hexdigest() for binary in (mach, ctl)},
        "characterization": characterization,
    }
    report_path = output / "rust-baseline.json"
    report_path.write_text(json.dumps(report, indent=2) + "\n")
    if not characterization["rust_rewrites_legacy_machine_json"] or not all(
        case["matches_expected"] for case in characterization["cases"]
    ):
        raise SystemExit(f"Rust characterization differed from fixtures. See {report_path}")

    if args.benchmark_home:
        home = args.benchmark_home.resolve()
        if home == (Path.home() / ".mach").resolve() or not (home / "config.yaml").is_file():
            parser.error("--benchmark-home must contain a dedicated Mach configuration")
        inventory = invoke(ctl, ["inspect", args.machine, "--json"], home)
        inventory.check_returncode()
        vm = json.loads(inventory.stdout)
        if vm.get("state") != "running":
            parser.error("benchmark VM must already be running")
        report["benchmark_host"] = benchmark_host()
        report["benchmark_machine"] = {
            "distro": vm["distro"],
            "cpus": vm["hardware"]["cpus"],
            "memory_mib": vm["hardware"]["memory_mb"],
            "disk_gib": vm["hardware"]["disk_gb"],
        }
        report["timings"] = {}
        for label, binary, command in (
            ("status", ctl, ["status"]),
            ("vm_list", ctl, ["list"]),
            ("warm_true_end_to_end", mach, ["-m", args.machine, "true"]),
        ):
            report["timings"][label] = timings(binary, command, home, args.samples)
            report_path.write_text(json.dumps(report, indent=2) + "\n")
    print(report_path)


if __name__ == "__main__":
    main()
