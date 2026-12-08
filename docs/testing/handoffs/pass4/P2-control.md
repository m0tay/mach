# P2: `internal/control` coverage, machines.go, machine_disks.go, seed.go, network_helper.go

Read `docs/testing/handoffs/_common.md` first: its rules apply (task tag `p2`).

**Goal:** `internal/control` is at 74.2% (floor 73%). Four agents each cover a disjoint set of files; together they must lift the package to 80% or more. **Your share is at least 80 more covered statements** in: machines.go (117), machine_disks.go (60), seed.go, network_helper.go.

**You own:** only the new file `internal/control/p2_cov_test.go` (helpers prefixed `p2`). You may add a package-level `var` seam in your owned production files if a branch is otherwise untestable; list it in your report.

**Focus:** create/clone/rename/delete validation and rollback branches, export/import error paths, seed rendering variants, default-machine rules. Find the uncovered lines with:

```
go test -coverprofile=/private/tmp/mg-p2/c.out ./internal/control && go tool cover -func=/private/tmp/mg-p2/c.out | grep -E '<your files>'
```

Many control tests need Unix sockets, which your sandbox may block. Write them anyway (no skips); the coordinator runs them on the host. Never start a real VM, touch launchd, `/etc/resolver`, `~/.mach`, or run sudo.
