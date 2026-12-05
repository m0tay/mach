import math
import os
import platform
import statistics
import subprocess
import time
from pathlib import Path


ROOT = Path(__file__).resolve().parents[1]


def invoke(binary, args, home, timeout=30):
    return subprocess.run(
        [binary, *args],
        env={**os.environ, "MACH_HOME": str(home), "LC_ALL": "C"},
        stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
        timeout=timeout, check=False, text=True, encoding="utf-8",
    )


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
