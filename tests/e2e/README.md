# Mach end-to-end tests

The e2e suite runs only with the explicit gate:

```sh
just test-e2e
just test-e2e-one TestName
```

The upgrade journey is covered by `just test-go-upgrade-live`, so it is not
duplicated in the e2e journey tests.

The harness builds cover-instrumented `machd`, `machctl`, and `mach` binaries
once per test process, starts a foreground controller, and gives every child a
private state root under `/private/tmp/me-<run>`. It also isolates `HOME`,
Docker, Kubernetes, DNS, proxy, and coverage settings. Coverage is copied to
`/private/tmp/mg/e2e-cover` by the recipes.

Cases should call `harness.Start(t)` and use `Env.Machctl` or `Env.Mach`. Use
`Env.VM("debian")` for the default 1 CPU, 1024 MiB, 8 GiB isolated fixture;
`harness.CPUs`, `MemoryMiB`, `DiskGiB`, `Image`, and `SharedUsers` are the VM
options. Use `harness.Require` before cases needing Docker, K3s, networking, or
the `/Users` share. `Env.TUI` is the private tmux dashboard driver.

Safety rules are strict: never use the real `~/.mach`, Docker, Kubernetes, or
launchd state; never call `sudo`, `brew`, `launchctl`, `killall`, or `pkill`;
create only `e2e-<run>-…` VM names; and keep host-side effects behind the
harness or the package's fakes. A failed test retains its private state and
copies logs to `tests/e2e/artifacts/<run>/`.

## Helpers for cases

- `harness.Covers("vm create", "vm rm")` marks which public `group verb`
  commands a case exercises. Pass string literals: the command-coverage
  meta-test reads these calls from the sources.
- `harness.LookHost(t, "docker")` returns the absolute path of a host CLI (or
  skips); `e.Host(path, args...)` runs it with the isolated environment.
  `sudo`, `launchctl`, `brew`, kill tools and Apple's `container` CLI are
  refused: they act on the real machine.
- `e.Root()`, `e.Home()` and `e.Bin()` expose the private paths.
- `e.RestartController()` stops the private controller by its PID and starts
  it again (never launchd); running VMs stop with it. `e.DNSAddress()` is the
  private DNS listener for `dig @127.0.0.1 -p PORT`.

The Linux guest unit recipe may also use Docker Sandboxes (`sbx`) as an
optional alternative Linux runner. `sbx` cannot run the macOS
Virtualization.framework controller, so host e2e journeys still run on Apple
Silicon with Mach.
