# P1: `internal/control` coverage, workers.go and exec.go

Read `docs/testing/handoffs/_common.md` first: its rules apply (task tag `p1`).

**Goal:** `internal/control` is at 74.2% (floor 73%). Four agents each cover a disjoint set of files; together they must lift the package to 80% or more. **Your share is at least 80 more covered statements** in: workers.go (157 uncovered statements), exec.go (71).

**You own:** only the new file `internal/control/p1_cov_test.go` (helpers prefixed `p1`). You may add a package-level `var` seam in your owned production files if a branch is otherwise untestable; list it in your report.

**Focus:** worker spawn argument building and failure cleanup, finishWorker and restart bookkeeping, readiness and IP discovery, stop and force paths, exec stream relay errors, guest connection reuse. Find the uncovered lines with:

```
go test -coverprofile=/private/tmp/mg-p1/c.out ./internal/control && go tool cover -func=/private/tmp/mg-p1/c.out | grep -E '<your files>'
```

Many control tests need Unix sockets, which your sandbox may block. Write them anyway (no skips); the coordinator runs them on the host. Never start a real VM, touch launchd, `/etc/resolver`, `~/.mach`, or run sudo.
