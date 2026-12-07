# Mach end-to-end tests

The e2e suite runs only with the explicit gate:

```sh
just test-e2e
just test-e2e-one TestName
```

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
