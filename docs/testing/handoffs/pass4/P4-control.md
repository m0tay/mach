# P4: `internal/control` coverage, launchd.go, ephemeral.go, server.go, restore.go

Read `docs/testing/handoffs/_common.md` first: its rules apply (task tag `p4`).

**Goal:** `internal/control` is at 74.2% (floor 73%). Four agents each cover a disjoint set of files; together they must lift the package to 80% or more. **Your share is at least 80 more covered statements** in: launchd.go (83), ephemeral.go (63), server.go (57), restore.go.

**You own:** only the new file `internal/control/p4_cov_test.go` (helpers prefixed `p4`). You may add a package-level `var` seam in your owned production files if a branch is otherwise untestable; list it in your report.

**Focus:** launchd plist rendering and install/uninstall through the fake launchctl seam (never the real one), ephemeral VM lifecycle errors, server startup/shutdown and RPC guards, restore edge cases. Find the uncovered lines with:

```
go test -coverprofile=/private/tmp/mg-p4/c.out ./internal/control && go tool cover -func=/private/tmp/mg-p4/c.out | grep -E '<your files>'
```

Many control tests need Unix sockets, which your sandbox may block. Write them anyway (no skips); the coordinator runs them on the host. Never start a real VM, touch launchd, `/etc/resolver`, `~/.mach`, or run sudo.
