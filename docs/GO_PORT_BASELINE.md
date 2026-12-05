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
