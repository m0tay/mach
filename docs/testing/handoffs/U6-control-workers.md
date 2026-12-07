# U6: `internal/control` workers, exec, transfer

**Owns:** new `internal/control/workers_cov_test.go`. You may add seams in `workers.go`, `exec.go` and `transfer.go`.

Raise each to ≥ 95 %:
- **workers:** spawn, ready, exit, unexpected death, restart-on-failure policy if any, log path handling, snapshot states and IP discovery (with fake DHCP lease files; see `internal/legacy/dhcp.go`), and stop timeouts.
  - Use the existing `fixtureWorkers` mode and the fake worker processes the tests already have.
- **exec:** request validation, tty and non-tty, stdin streaming, signals, exit status, the guest unreachable case, and cancellation.
- **transfer:** upload and download through a fake guest, absolute-path rules, errors mid-stream, and size limits.
