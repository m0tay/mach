#!/usr/bin/env python3
"""Measure VM boot, file transfer throughput and idle resources for Rust and Go, then compare."""

import argparse
import hashlib
import json
import os
import platform
from pathlib import Path
import statistics
import subprocess
import tempfile
import time
import uuid

from rust_port_baseline import ROOT, benchmark_host, invoke

MIB = 1024 * 1024
BOOT_LIMIT = 1.05
TRANSFER_FLOOR = 0.95
IDLE_CPU_PERCENT = 0.1
IDLE_RSS_MIB = 50


def median(values):
    return statistics.median(values)


def parse_cpu_time(text):
    """Parse ps TIME ([[dd-]hh:]mm:ss[.ss]) into seconds."""
    text = text.strip()
    days = 0
    if "-" in text:
        day, text = text.split("-", 1)
        days = int(day)
    seconds = 0.0
    for part in text.split(":"):
        seconds = seconds * 60 + float(part)
    return days * 86400 + seconds


def sha256_file(path):
    digest = hashlib.sha256()
    with open(path, "rb") as file:
        for chunk in iter(lambda: file.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def commands(impl, ctl, machine):
    """Return the start/stop/push/pull builders; each returns (argv, stdin_path, stdout_path)."""
    if impl == "rust":
        return {
            "start": lambda: [ctl, "start", machine],
            "stop": lambda: [ctl, "stop", machine],
            "push": lambda src, dst: ([ctl, "push", "-m", machine, str(src), dst], None, None),
            "pull": lambda src, dst: ([ctl, "pull", "-m", machine, src, str(dst)], None, None),
        }
    return {
        "start": lambda: [ctl, "vm", "start", machine],
        "stop": lambda: [ctl, "vm", "stop", machine],
        # Go streams over stdin/stdout: `machctl vm upload|download MACHINE ABSOLUTE_GUEST_PATH`.
        "push": lambda src, dst: ([ctl, "vm", "upload", machine, dst], str(src), None),
        "pull": lambda src, dst: ([ctl, "vm", "download", machine, src], None, str(dst)),
    }


def run_transfer(argv, stdin_path, stdout_path, home, timeout=1800):
    env = {**os.environ, "MACH_HOME": str(home), "LC_ALL": "C"}
    stdin = open(stdin_path, "rb") if stdin_path else subprocess.DEVNULL
    stdout = open(stdout_path, "wb") if stdout_path else subprocess.DEVNULL
    try:
        start = time.perf_counter()
        result = subprocess.run(argv, env=env, stdin=stdin, stdout=stdout, stderr=subprocess.PIPE,
                                timeout=timeout, check=False)
        elapsed = time.perf_counter() - start
    finally:
        for stream in (stdin, stdout):
            if hasattr(stream, "close"):
                stream.close()
    if result.returncode:
        raise RuntimeError(f"{argv}: exit {result.returncode}\n{result.stderr.decode(errors='replace')}")
    return elapsed


def measure_boot(cmds, mach, home, machine, samples, limit=240):
    out = []
    for _ in range(samples):
        invoke(cmds["stop"]()[0], cmds["stop"]()[1:], home, 120).check_returncode()
        argv = cmds["start"]()
        t0 = time.perf_counter()
        invoke(argv[0], argv[1:], home, 300).check_returncode()
        t_start = time.perf_counter()
        while True:
            if invoke(mach, ["-m", machine, "true"], home, 30).returncode == 0:
                break
            if time.perf_counter() - t0 > limit:
                raise RuntimeError("VM did not become ready within the limit")
        t_ready = time.perf_counter()
        out.append({"start_command_ms": (t_start - t0) * 1e3, "ready_ms": (t_ready - t0) * 1e3})
    return {
        "samples": out,
        "median_start_command_ms": median([s["start_command_ms"] for s in out]),
        "median_ready_ms": median([s["ready_ms"] for s in out]),
    }


# Go `vm upload` writes files as root, mode 0600, so guest checks run as root there.
GUEST_USER = []


def guest_hash(mach, home, machine, path):
    result = invoke(mach, ["-m", machine, *GUEST_USER, "sh", "-c", f"stat -c %s {path} && sha256sum {path}"], home, 600)
    result.check_returncode()
    size, digest = result.stdout.split("\n")[:2]
    return int(size), digest.split()[0]


def measure_transfer(cmds, mach, home, machine, mib, samples):
    guest = f"/tmp/mach-perf-{uuid.uuid4().hex}"
    pushes, pulls = [], []
    with tempfile.TemporaryDirectory(prefix="mach-perf-") as tmp:
        fixture = Path(tmp) / "fixture.bin"
        with open(fixture, "wb") as file:
            for _ in range(mib):
                file.write(os.urandom(MIB))
        size, digest = fixture.stat().st_size, sha256_file(fixture)
        try:
            for index in range(samples):
                argv, stdin, stdout = cmds["push"](fixture, guest)
                seconds = run_transfer(argv, stdin, stdout, home)
                if guest_hash(mach, home, machine, guest) != (size, digest):
                    raise RuntimeError("guest copy differs from fixture")
                pushes.append({"seconds": seconds, "mib_per_s": mib / seconds})
                pulled = Path(tmp) / f"pulled-{index}.bin"
                argv, stdin, stdout = cmds["pull"](guest, pulled)
                seconds = run_transfer(argv, stdin, stdout, home)
                if pulled.stat().st_size != size or sha256_file(pulled) != digest:
                    raise RuntimeError("pulled copy differs from fixture")
                pulls.append({"seconds": seconds, "mib_per_s": mib / seconds})
                pulled.unlink()
        finally:
            invoke(mach, ["-m", machine, *GUEST_USER, "rm", "-f", guest], home, 60)
    return {
        "bytes": size, "sha256": digest, "push": pushes, "pull": pulls,
        "median_push_mib_per_s": median([s["mib_per_s"] for s in pushes]),
        "median_pull_mib_per_s": median([s["mib_per_s"] for s in pulls]),
    }


def ps_sample(pids):
    out = subprocess.run(["/bin/ps", "-o", "pid=,%cpu=,rss=,time=", "-p", ",".join(map(str, pids))],
                         stdout=subprocess.PIPE, text=True, check=False).stdout
    rows = {}
    for line in out.splitlines():
        pid, cpu, rss, cpu_time = line.split()
        rows[int(pid)] = {"cpu_percent": float(cpu), "rss_kib": int(rss), "cpu_seconds": parse_cpu_time(cpu_time)}
    return rows


def summarize_idle(series, wall):
    """series: list of {pid: row}; returns per-pid and total summary."""
    pids = sorted(set(series[0]) & set(series[-1])) if series else []
    per_pid = {}
    for pid in pids:
        rows = [s[pid] for s in series if pid in s]
        delta = rows[-1]["cpu_seconds"] - rows[0]["cpu_seconds"]
        per_pid[str(pid)] = {
            "median_instant_cpu_percent": median([r["cpu_percent"] for r in rows]),
            "cumulative_cpu_percent": 100 * delta / wall if wall else 0.0,
            "median_rss_mib": median([r["rss_kib"] for r in rows]) / 1024,
            "max_rss_mib": max(r["rss_kib"] for r in rows) / 1024,
        }
    return {
        "per_pid": per_pid,
        "total_cumulative_cpu_percent": sum(p["cumulative_cpu_percent"] for p in per_pid.values()),
        "total_median_rss_mib": sum(p["median_rss_mib"] for p in per_pid.values()),
    }


def measure_idle(pids, seconds):
    series = []
    start = time.perf_counter()
    while True:
        series.append(ps_sample(pids))
        if time.perf_counter() - start >= seconds:
            break
        time.sleep(1)
    wall = time.perf_counter() - start
    result = summarize_idle(series, wall)
    result.update({"pids": pids, "wall_seconds": wall, "samples": series if len(series) < 3600 else None})
    return result


def vm_info(ctl, home, machine, impl):
    argv = ["inspect", machine, "--json"] if impl == "rust" else ["vm", "inspect", machine, "--json"]
    result = invoke(ctl, argv, home)
    result.check_returncode()
    vm = json.loads(result.stdout)
    vm = vm.get("machine", vm)
    if vm.get("state") != "running":
        raise SystemExit("the benchmark VM must be running")
    if impl == "rust":
        hw = vm["hardware"]
        return {"distro": vm["distro"], "cpus": hw["cpus"], "memory_mib": hw["memory_mb"], "disk_gib": hw["disk_gb"]}
    return {"distro": vm["distro"], **{k: int(vm[k]) for k in ("cpus", "memory_mib", "disk_gib")}}


def measure(args, parser):
    if args.impl == "go":
        GUEST_USER[:] = ["-u", "root"]
    if platform.system() != "Darwin" or platform.machine() != "arm64":
        parser.error("a macOS Apple Silicon host is required")
    home = args.benchmark_home.resolve()
    if home == (Path.home() / ".mach").resolve() or not (home / "config.yaml").is_file():
        parser.error("--benchmark-home must contain a dedicated Mach configuration")
    if args.output.resolve().is_relative_to(ROOT):
        parser.error("--output must be outside the checkout")
    if args.output.exists():
        parser.error("--output already exists")
    pids = [int(p) for p in args.idle_pids.split(",") if p] if args.idle_pids else []
    mach, ctl = (args.bin_dir.resolve() / name for name in ("mach", "machctl"))
    for binary in (mach, ctl):
        subprocess.run(["/usr/bin/codesign", "--verify", binary], check=True)
    cmds = commands(args.impl, str(ctl), args.machine)
    report = {
        "impl": args.impl,
        "benchmark_host": benchmark_host(),
        "benchmark_machine": vm_info(ctl, home, args.machine, args.impl),
        "binary_sha256": {b.name: hashlib.sha256(b.read_bytes()).hexdigest() for b in (mach, ctl)},
    }
    with args.output.open("x") as output:
        def save():
            output.seek(0)
            output.truncate()
            json.dump(report, output, indent=2)
            output.write("\n")
            output.flush()
        report["boot"] = measure_boot(cmds, str(mach), home, args.machine, args.boot_samples)
        save()
        report["transfer"] = measure_transfer(cmds, str(mach), home, args.machine,
                                              args.transfer_mib, args.transfer_samples)
        save()
        if pids:
            report["idle"] = measure_idle(pids, args.idle_seconds)
            save()
    print(args.output)


def compare_reports(rust, go):
    for key in ("benchmark_host", "benchmark_machine"):
        if rust.get(key) != go.get(key):
            raise ValueError(f"{key} differs between Rust and Go reports")
    gates = {}
    r, g = rust["boot"]["median_ready_ms"], go["boot"]["median_ready_ms"]
    ratio = g / r
    gates["boot_ready"] = {"rust": r, "go": g, "ratio": ratio, "pass": ratio <= BOOT_LIMIT}
    for direction in ("push", "pull"):
        key = f"median_{direction}_mib_per_s"
        r, g = rust["transfer"][key], go["transfer"][key]
        ratio = g / r
        gates[f"transfer_{direction}"] = {"rust": r, "go": g, "ratio": ratio, "pass": ratio >= TRANSFER_FLOOR}
    if "idle" in go:
        cpu = go["idle"]["total_cumulative_cpu_percent"]
        rss = go["idle"]["total_median_rss_mib"]
        rust_idle = rust.get("idle", {})
        gates["idle_cpu_percent"] = {
            "rust": rust_idle.get("total_cumulative_cpu_percent"), "go": cpu,
            "ratio": None, "pass": cpu < IDLE_CPU_PERCENT}
        gates["idle_rss_mib"] = {
            "rust": rust_idle.get("total_median_rss_mib"), "go": rss,
            "ratio": None, "pass": rss < IDLE_RSS_MIB}
    else:
        gates["idle"] = {"rust": None, "go": None, "ratio": None, "pass": False}
    return gates


def compare(args, parser):
    if args.output.resolve().is_relative_to(ROOT):
        parser.error("--output must be outside the checkout")
    rust, go = (json.loads(p.read_text()) for p in (args.rust, args.go))
    try:
        gates = compare_reports(rust, go)
    except ValueError as error:
        parser.error(str(error))
    with args.output.open("x") as output:
        json.dump(gates, output, indent=2)
        output.write("\n")
    for name, gate in gates.items():
        fmt = lambda v: "-" if v is None else f"{v:.3f}"
        print(f"{name:20} rust={fmt(gate['rust']):>12} go={fmt(gate['go']):>12} "
              f"ratio={fmt(gate['ratio']):>7} {'PASS' if gate['pass'] else 'FAIL'}")
    if not all(g["pass"] for g in gates.values()):
        raise SystemExit(1)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    m = sub.add_parser("measure")
    m.add_argument("--impl", choices=("rust", "go"), required=True)
    m.add_argument("--bin-dir", type=Path, required=True)
    m.add_argument("--benchmark-home", type=Path, required=True)
    m.add_argument("--machine", required=True)
    m.add_argument("--output", type=Path, required=True)
    m.add_argument("--boot-samples", type=int, default=5)
    m.add_argument("--transfer-mib", type=int, default=256)
    m.add_argument("--transfer-samples", type=int, default=3)
    m.add_argument("--idle-seconds", type=int, default=60)
    m.add_argument("--idle-pids", default="")
    c = sub.add_parser("compare")
    c.add_argument("--rust", type=Path, required=True)
    c.add_argument("--go", type=Path, required=True)
    c.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.command == "measure":
        if min(args.boot_samples, args.transfer_mib, args.transfer_samples, args.idle_seconds) < 1:
            parser.error("sample counts and sizes must be positive")
        measure(args, parser)
    else:
        compare(args, parser)


if __name__ == "__main__":
    main()
