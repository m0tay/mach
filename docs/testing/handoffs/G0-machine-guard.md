# G0: machine guard and hermetic tests

**Owns:**
- `scripts/machine_guard.py` and `scripts/test_machine_guard.py`;
- the `test`, `coverage` and `test-e2e` recipes in `justfile` (wrapping only);
- new `cmd/mach/guard_test.go`, `internal/control/guard_test.go` and `internal/applecontainer/guard_test.go`.

Read the "Machine safety" section of `docs/testing/PLAN.md` first. This task exists so that no later test can change the user's Mac.

1. **`scripts/machine_guard.py snapshot OUT.json` / `verify OUT.json`** (stdlib only, read-only, never writes outside OUT.json). It records:
   - the `~/.mach` tree, excluding disk images and logs: path, size, mtime, and sha256 of files under 1 MiB;
   - `~/.docker/config.json` and `~/.docker/contexts/**`;
   - `~/.kube/config`;
   - `~/.config/container/**`;
   - `~/Library/LaunchAgents/com.machvm.*`;
   - `/etc/resolver/*`;
   - `launchctl print gui/<uid>/com.machvm.go.controller` and `.menu`: state and pid only (read-only `print`, nothing else);
   - `ps -axo pid,comm` filtered to machd, mach-agent and Virtualization processes.

   `verify` prints a readable diff and exits 1 on any difference. Missing paths are recorded as missing, not as errors.

   Unit-test it with `scripts/test_machine_guard.py`, against a fake HOME passed via `--home` and fake command output via `--fixtures`. The tests never read the real HOME.
2. **Hermetic `just test` / `just coverage`:** before `go test`, export:
   - `HOME`, `MACH_HOME`, `DOCKER_CONFIG` and `KUBECONFIG` pointing into a fresh `mktemp -d` under `$TMPDIR`;
   - `MACH_DNS_ADDRESS=127.0.0.1:0` and `MACH_PROXY_ADDRESS=127.0.0.1:0`.

   Wrap each run as `machine_guard.py snapshot` (with the *real* HOME, captured before the export), then the tests, then `verify`. Add the recipe `just guard-verify FILE` for manual use.
3. **`TestMain` tripwires** in `cmd/mach`, `internal/control` and `internal/applecontainer`. Replace every real host runner with a fake that calls `panic("host side effect in test: …")` unless a test swaps in its own fake:
   - `resolverRunner`;
   - the launchctl runner (add a `var launchctl = runLaunchctl` seam in `launchd.go` if there is none);
   - the sudo and installer runners in `applecontainer`;
   - the docker and kubectl context runners.

   Also fail if `HOME` is the real user's home: compare against `os/user.Current().HomeDir`. If `TestMain` already exists, extend it.
4. Add a test-tree grep: a Go test that fails if any `_test.go` or `tests/e2e/**` file contains `"sudo"`, `/bin/launchctl`, `killall`, `pkill`, `"/etc/resolver`, or a literal `.mach"` home join outside the allowlisted guard files.

Done means:
- `just test` passes and leaves `verify` clean;
- deliberately calling the real resolver runner from a scratch test panics (show this in your report, then delete the scratch test);
- the guard self-tests pass.
