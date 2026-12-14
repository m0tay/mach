# Go baseline comparison

Use a dedicated Apple Silicon macOS 26 test host or account. Record the host
model, OS build, VM distro and image, VM resources, free disk space, and
relevant services and processes before testing. Use the same host, VM
resources, and sampling procedure for each comparison.

The checked-in performance reports under `docs/perf/` are historical reference
data. They are not recreated by the repository tooling. Review captures for
local paths, machine names, IPs, SSH options, and other host-specific details
before sharing them.

## Staged Go warm comparison

Use a new isolated state root, signed staged Go binaries, and a running Go
fixture prepared from the same distro image and with the same CPU, memory, and
disk settings as the checked-in baseline. Run the comparison from the port
checkout:

```sh
python3 scripts/go_port_benchmark.py \
  --bin-dir "$GO_BIN_DIR" \
  --benchmark-home "$GO_MACH_HOME" \
  --machine "$GO_BASELINE_VM" \
  --output "$HOME/go-benchmark.json"
```

The script uses the matching checked-in `docs/perf/*-v0.15.0-baseline.json`
report by default; pass `--baseline` to compare with another captured report.
It records raw samples and p95 for status, VM listing, and warm guest command
execution. The warm command includes guest execution, so measuring host
overhead separately still requires a paired guest-side sample.

## Boot, transfer, and idle comparison

Use `scripts/port_perf_extra.py measure --impl go` with a private state root,
signed staged binaries, and a running task-owned VM. It measures boot readiness,
file transfer throughput, and idle resource use. Then compare the Go report with
the checked-in `docs/perf/*-v0.15.0-extra.json` report:

```sh
python3 scripts/port_perf_extra.py compare \
  --go "$HOME/go-extra.json" \
  --output "$HOME/go-extra-comparison.json"
```

Keep raw samples, exact commands, and failures with the capture. Stop and
remove only task-owned VM and relay fixtures, then compare the final inventory
with the initial snapshot.

## OrbStack comparison

`scripts/compare_orbstack.py` runs one workload against a Mach fixture
(`scripts/perf_fixture_go.sh up ROOT NAME`) and a task-owned OrbStack machine
of the same distro. It measures boot to ready, warm `true`, I/O on the shared
`/Users` mount, settled idle host cost, and Docker latency. The Docker step
uses the real `mach` and `orbstack` contexts, so both engines must be running
and both must already have `--docker-image`. Stop other Mach and OrbStack
workloads first so neither run competes with them.

The 2026-12-05 capture is at `docs/perf/go-v0.16.0-vs-orbstack-2.2.4.json`.
Setup: MacBookPro18,1, build 26B123, Ubuntu 24.04 with 4 CPUs and 4 GiB on
both sides, Mach at d85c944 (fixture build), OrbStack 2.2.4. All other Mach
VMs were stopped.

| Metric (median) | Mach | OrbStack |
| --- | --- | --- |
| Machine stop → start → first command | 4.35 s | 0.25 s (machine), 0.87–1.04 s (whole platform) |
| Warm `true` end to end | 54.5 ms (p95 57.3) | 24.3 ms (p95 29.2) |
| `/Users` sequential write, 256 MiB | 820 MiB/s | 1179 MiB/s |
| `/Users` cold read, 256 MiB | 1687 MiB/s | 2218 MiB/s |
| `/Users` 2000 small files: create / stat / delete | 706 / 235 / 303 ms | 237 / 72 / 110 ms |
| `docker ps` | 128 ms | 26 ms |
| `docker run --rm alpine true` | 992 ms | 225 ms |
| Settled idle host CPU | 1.15 % | 0.65 % |

Read the results with these caveats:

- OrbStack machines are containers in one shared VM, so its machine restart is
  not a VM boot. Its whole-platform cold start is the closer match to Mach's
  per-VM boot.
- Host RSS is not comparable. `ps` undercounts Virtualization.framework guest
  memory for Mach (86 MiB), while OrbStack Helper reports 424 MiB.
- The first idle sample ran right after boot and I/O, while the fresh Ubuntu
  guest was still running startup jobs: about 100 % host CPU. The script now
  waits `--settle-seconds` before sampling idle.
- A fresh Debian 12 fixture did not boot (empty console, agent timeout), so
  the capture uses Ubuntu.
