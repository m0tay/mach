# E5: e2e for the `mach` portal

**Owns:** `tests/e2e/portal_test.go`. Build on the merged E1 harness (`tests/e2e/harness`): read its README and API first, and don't change it except by adding small helpers, listed in your report.

You can't run VMs in your sandbox. Write the cases so they compile (`go vet -tags e2e ./tests/e2e/...`) and are obviously correct; the coordinator runs them live and sends you failures. Every case calls `harness.Covers("group verb")` for each command it exercises, uses `e.Name`, and leaves nothing behind.

Cover:
- bare `mach` (opens a shell in a pty; send `exit 3`, expect code 3);
- `mach -m VM cmd`, `-u user`, `-C dir` and `-e KEY=VAL`, and `--` passing flags through;
- words like `start`, `stop` and `docker` run as guest commands (AGENTS.md interface contract);
- stdin piping (`printf data | mach -m VM -- sha256sum`), large stdout (100 MiB, checksummed), and stderr separation;
- tty versus non-tty behaviour, and the window size propagating;
- Ctrl-C and SIGTERM forwarding to the guest process;
- exit code and signal mapping;
- auto-start of a stopped VM;
- a nonexistent VM exiting 3;
- `/Users` sharing visible in a `harness.SharedUsers()` VM (gated with `harness.Share`) and absent in the default isolated one.
