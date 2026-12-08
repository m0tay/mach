# P3: `internal/control` coverage, docker_backend.go, docker_import.go, docker_relay.go

Read `docs/testing/handoffs/_common.md` first: its rules apply (task tag `p3`).

**Goal:** `internal/control` is at 74.2% (floor 73%). Four agents each cover a disjoint set of files; together they must lift the package to 80% or more. **Your share is at least 80 more covered statements** in: docker_backend.go (94), docker_import.go (87), docker_relay.go (58).

**You own:** only the new file `internal/control/p3_cov_test.go` (helpers prefixed `p3`). You may add a package-level `var` seam in your owned production files if a branch is otherwise untestable; list it in your report.

**Focus:** engine state transitions and their failures, import validation and copy errors, relay start/stop and reconnect behaviour; use the package's existing fake engine/Docker seams. Find the uncovered lines with:

```
go test -coverprofile=/private/tmp/mg-p3/c.out ./internal/control && go tool cover -func=/private/tmp/mg-p3/c.out | grep -E '<your files>'
```

Many control tests need Unix sockets, which your sandbox may block. Write them anyway (no skips); the coordinator runs them on the host. Never start a real VM, touch launchd, `/etc/resolver`, `~/.mach`, or run sudo.
