# Rust v0.15.0 baseline capture

Use a dedicated macOS 26 Apple Silicon test host or account. Record the host model, OS build, VM distro and image, VM resources, free disk space, and relevant services and processes before testing. Keep Docker and K3s autostart disabled for the benchmark account. Use the same host, VM resources, and sampling procedure for the Go comparison.

From a checkout of the Rust baseline, run `just install` and `just test-cli` in the dedicated account. The installer updates generated packaging files in its checkout. Run the capture script from the port checkout with the directory containing the signed Rust commands.

```sh
python3 scripts/rust_port_baseline.py \
  --bin-dir "$HOME/.cargo/bin" \
  --output-dir "$HOME/rust-baseline-capture" \
  --benchmark-home "$MACH_HOME" \
  --machine "$BASELINE_VM"
```

Set `MACH_HOME` to a dedicated state directory containing a running, task-owned test VM and a configuration with paths confined to that directory. The script copies synthetic metadata into its own scratch state, exercises the signed Rust CLI, and records stdout, stderr, exit codes, the legacy JSON rewrite, and raw per-command latency samples. Omit both benchmark flags for characterization alone. The script leaves its output intact if characterization fails. The Rust CLI can start a menu worker in each state root. After capture, identify the workers using the respective `run/menu.pid` and verify each process before stopping it. Keep the capture directory until results and logs are reviewed.

The warm command sample measures host process launch, SSH, guest execution, and return. Use paired direct SSH samples with Mach's dedicated key and the same guest, user, and command when estimating Rust host overhead. For the boot-to-SSH baseline, time `mach start "$BASELINE_VM"` from a stopped fixture with the same disk and warm image cache, then verify authenticated execution. Stop the task-owned VM between samples, outside the timed interval. Record both the start and authentication results for every sample.

For file throughput, time `machctl push` and `machctl pull` over a fixed-size incompressible fixture, verify byte counts and hashes, and keep setup and hashing outside the timed interval. For socket relay throughput, measure a fixed-size transfer through the Rust SSH tunnel with a task-owned TCP endpoint and record payload size, elapsed time, and transport settings. Use the same payload and endpoint for the Go comparison. For idle resource comparisons, record CPU and RSS of each relevant long-lived Rust process over the same steady-state interval used for the Go controller. Preserve raw samples and record the exact commands and failures.

Before sharing captures, review them for local paths, machine names, IPs, SSH options, and other host-specific details. Remove only task-owned VM and relay fixtures and compare the final inventory with the initial inventory.

The checked-in fixtures are synthetic inputs derived from the Rust serialization code. Actual signed CLI output, performance measurements, and live validation still require the dedicated host.
