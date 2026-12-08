# E1: e2e harness (Go, `//go:build e2e`)

**Owns:** `tests/e2e/harness/*` (new package `harness`), `tests/e2e/harness_test.go`, and new `test-e2e`/`test-e2e-one` recipes in `justfile` (add recipes only).

You can't run real VMs in your sandbox. Build the harness so it **compiles and self-tests without VMs** (unit-test it with fakes); the coordinator runs it for real.

API (keep it small and documented). Other agents write cases against it, so make it obvious:

```go
type Env struct{ /* private root, binaries, controller, run ID */ }

func Start(t *testing.T, opts ...Option) *Env // build or reuse cover-instrumented binaries, private MACH_HOME, start a private controller, t.Cleanup
func (e *Env) Name(suffix string) string // e2e-<run>-<suffix>, unique and short
func (e *Env) Machctl(args ...string) Result // run machctl with the env; Result{Stdout, Stderr, Code, Duration}
func (e *Env) Mach(args ...string) Result
func (e *Env) MustMachctl(args ...string) Result // t.Fatal with all output on a non-zero exit
func (e *Env) Stdin(r io.Reader) *Env // next command's stdin
func (e *Env) TTY() *Env // next command runs in a pty
func (e *Env) VM(distro string, opts ...VMOption) string // create (isolated by default), start, wait ready, delete on cleanup
func (e *Env) TUI(width, height int) *TUI // tmux session running bare machctl
func (u *TUI) Send(keys ...string); u.Type(s string); u.Screen() string; u.WaitFor(substr string, d time.Duration)
func (e *Env) Eventually(d time.Duration, f func() error) // poll with backoff, fail with the last error
```

Requirements:
- **Binaries:** `go build -cover -o <dir>/machd ./cmd/mach` with `machctl` and `mach` symlinks, ad-hoc signed with `entitlements.plist` exactly as `tests/test_cli_primitives.sh` does. Built once per run (a sync.Once in `TestMain`), and `GOCOVERDIR=<run>/cover` set for every child, including the controller.
- **Isolation:**
  - `MACH_HOME=/private/tmp/me-<run>` (short path);
  - refuse to run if `MACH_HOME` would be `~/.mach`;
  - names always `e2e-<run>-…`;
  - cleanup deletes only those names, stops the private controller by its pid (never `pkill`), and removes the root unless `MACH_E2E_KEEP=1` or the test failed;
  - on failure, copy `<root>/logs`, `run/*.log` and the controller output to `tests/e2e/artifacts/<run>/` (gitignored) and print the path.
- **Gating:** `//go:build e2e`, skipped unless `MACH_E2E=1`. Some cases need an engine, network or explicit `/Users` sharing; gate those with `harness.Require(t, harness.Docker|harness.K3s|harness.Network|harness.Share)`, so they skip with a clear reason when the capability isn't available.
- **Recipes:** `just test-e2e` runs `MACH_E2E=1 go test -tags e2e -timeout 90m -p 1 ./tests/e2e/...` and then prints where the coverage data is. `just test-e2e-one PATTERN` runs with `-run`.
- **Self-tests (no VMs):** name uniqueness, refusing the real home, `Result` capture, artifact copying, and the `TUI` driver against a fake program in tmux (if tmux exists).

Write `tests/e2e/README.md`: how to run, how to add a case, and the safety rules.

## Machine safety (required, see PLAN.md)
- `Start` runs the preflight and **refuses** unless all of these hold:
  - `MACH_HOME` resolves under `/private/tmp/me-*`;
  - free disk is at least 30 GiB and free memory at least 4 GiB;
  - it can take `/private/tmp/me.lock`;
  - the real controller socket (`~/.mach/run/machd.sock`) is not the target.
- Every child process gets this environment:
  - `HOME=<run>/home`, `DOCKER_CONFIG=<run>/home/.docker`, `KUBECONFIG=<run>/home/.kube/config`;
  - `MACH_DNS_ADDRESS` and `MACH_PROXY_ADDRESS` on free ports;
  - `config set k3s.port <free>` before any engine starts;
  - a minimal `PATH` without an installed `mach`, so it uses the cover-built binaries by absolute path.
- The private controller runs as a child process (`machd` in the foreground), **never via launchd**. Record its PID; cleanup signals only that PID and the PIDs it reports.
- Seed images by `cp -c` (APFS clone) from the real `~/.mach/cache`, opened read only. Never write back.
- tmux uses a private server, `tmux -L mach-e2e-<run>`, and kills only that server.
- VM defaults: 1 CPU, 1024 MiB, 8 GiB disk, at most two running at once (a harness semaphore).
- `just test-e2e` wraps the run in `scripts/machine_guard.py snapshot/verify` (from G0). A verify failure fails the suite even if every test passed.
- Self-tests cover the refusals: real home, `~/.mach` symlink tricks, low disk via an injected stat, a held lock.
