# E7: e2e for real user journeys, plus the Linux guest units

**Owns:** `tests/e2e/journeys_test.go`, and a new `test-guest` recipe in `justfile` (add only). Build on the merged E1 harness (`tests/e2e/harness`): read its README and API first, and don't change it except by adding small helpers, listed in your report.

You can't run VMs in your sandbox. Write the cases so they compile (`go vet -tags e2e ./tests/e2e/...`) and are obviously correct; the coordinator runs them live and sends you failures. Every case calls `harness.Covers("group verb")` for each command it exercises, uses `e.Name`, and leaves nothing behind.

Journeys:
1. **First run:** an empty root, bare `mach` creates the default VM and opens a shell; the second `mach` is fast and reuses it.
2. **Restart survival:** with a running VM and engine, restart the private controller; VMs are still listed and reachable, and `system logs --file controller` shows the restart.
3. **Upgrade:** use `just test-go-package-install` semantics: install an archive, run, upgrade, and the state is intact.
4. **DNS plus a published port end to end:** a container's published port reached by its `*.mach.local` name (gated with `harness.Network`, private resolver).
5. **Request-ID tracing:** a dashboard job's request ID appears in both client and controller logs.

`just test-guest` runs `go test -cover ./internal/guest/... ./cmd/mach-agent/...` for linux/arm64 inside a disposable Mach VM (`machctl vm run --rm debian -- …`, with the repo mounted read-only through the `/Users` share, or copied with `vm upload`). Write the coverage profile back for `coverage-all`. Document `sbx` (Docker Sandboxes) as an alternative runner in `tests/e2e/README.md`.

## Machine safety
- Restart survival restarts the **private foreground controller** (kill its PID, start it again), never launchd.
- Upgrade installs archives only into a temp `DESTDIR` (`just install-go-staged`), never `~/.local`, Homebrew or nix.
- DNS end to end resolves through the private DNS listener address with `dig @127.0.0.1 -p <port>`, not `/etc/resolver`.
