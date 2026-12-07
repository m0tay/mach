# U2: `cmd/mach` admin dispatch and arg parsing

**Owns:** new `cmd/mach/admin_cov_test.go`. You may add test seams in `cmd/mach/main.go`, and only seams there.

Bring `cmd/mach/main.go` from 54 % to ≥ 95 % (run `go tool cover -func` to see the gaps). Focus on:
- `run`, which dispatches on the binary name (`mach`, `machctl`, `machd`, and unknown names);
- `runAdmin` for every group and verb: argument validation (missing or extra args, unknown flags, `--json` acceptance per command), and usage errors exiting 2 with the right message;
- `adminCommandTimeout` for each command;
- the response printers (`printResponse` for each response type, JSON and text);
- the error-to-exit-code mapping (0, 1, 2, 3, 4, 5).

Drive RPCs against an in-process fake controller over a Unix socket in `t.TempDir()`, reusing the existing test controller helpers in `cmd/mach/*_test.go` where possible, and assert stdout, stderr and exit codes. Don't test the portal (U4) or the dashboard resources (U3).
