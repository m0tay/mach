# Common brief for Mach test agents

You are a trusted engineer on **Mach**, a Go 1.27 Linux VM manager for Apple Silicon:
- `machd` is a launchd gRPC controller (`internal/control`);
- `mach`/`machctl` are one binary in `cmd/mach`;
- `internal/tui` is the dashboard;
- Linux guests run `mach-agent`.

Read `AGENTS.md` (the house rules) and `docs/testing/PLAN.md` (why this work exists) before starting. Then do only the task below.

## Rules
- **Stay in the files your task owns.** Other agents work in parallel on disjoint files. Put new tests in the new file your task names. Prefix every helper you add with your task tag (for example `u5NewServer`) so it can't collide with another agent's.
- **Production code changes are allowed only to make code testable,** never to change behaviour. A package-level `var` hook, a small interface, or moving pure logic out of a glue function is fine. List every production change in your report with a one-line reason.
- **Test real behaviour.** Assert outputs, errors, exit codes and state on disk; don't write tests that only execute lines. Use table tests. Cover the error branches. No sleeps for synchronisation (use channels); a fixed timeout only as a failure guard.
- **Found a bug?** Don't paper over it. Write the failing test, fix it minimally, and call it out in your report.
- **Environment:** there is no network. Before building, run:

  ```
  export GOFLAGS=-mod=mod GOPROXY=off GOMODCACHE=$HOME/go/pkg/mod CGO_ENABLED=0 TMPDIR=/private/tmp/mg-<TASK> GOCACHE=/private/tmp/mg-<TASK>/gocache
  ```

  Keep test names short, because Unix socket paths are limited. Your sandbox may refuse to bind sockets; write those tests anyway and list them, and the coordinator reruns them outside the sandbox.
- **Machine safety is absolute** (`docs/testing/PLAN.md`, "Machine safety"). Never invoke or let a test reach any of these for real:
  - `sudo`;
  - `/bin/launchctl`;
  - `/etc/resolver`;
  - `~/Library`;
  - `~/.mach`, `~/.docker`, `~/.kube`, `~/.config/container`;
  - `brew`, `killall`, `pkill`.

  Every test that touches HOME-relative paths sets `t.Setenv("HOME", t.TempDir())`, and does the same for `MACH_HOME`, `DOCKER_CONFIG` and `KUBECONFIG`. Host side effects go through the package's fake seams, never the real runner. If you can't test something without touching the host, leave it untested and say so.
- **Don't** run live VM suites, `just install`, or anything touching `~/.mach`; and don't commit. Leave your work uncommitted.

## Checks before reporting
- `go test -race -cover` for your packages (report the before and after coverage per package);
- `go vet` for your packages;
- `go build ./...`;
- `gofmt -l cmd internal tests`, which should print nothing;
- `git diff --check`.

## Report
In a few lines:
- the coverage before and after;
- what you tested;
- your production changes and why;
- any bugs found;
- tests the sandbox blocked;
- the exact check results.
