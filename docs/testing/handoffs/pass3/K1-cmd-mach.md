# K1: lift `cmd/mach` unit coverage (pass 3, toward 80% global)

Global unit coverage is 77.7% (2200 of 9869 statements uncovered). The goal is 80%. Your share: **raise `cmd/mach` from 75.9% to at least 81%**, which is about 120 more covered statements.

Put every new test in `cmd/mach/k1_cov_test.go`. Prefix helpers with `k1`.

Where the uncovered statements are (from `go tool cover -func`):
- `main.go`: `runWithLogging` (32%) and `runAdmin` (55%). Cover the dispatch, flag and error branches through the existing fake-controller/test seams in this package; read the current `*_test.go` files first to reuse them.
- `complete.go` (30 statements), `status.go` (39), `logs.go` (41), `tui_resources.go` (39), `container.go` (29), `transfer.go` (24).

Skip on purpose: `main()`, `sudoRunner`, and anything that would run the real Apple `container` CLI, launchctl or sudo. The package already panics if a test reaches the real `container` binary; keep it that way.

Measure with:

```
go test -cover -coverprofile=/private/tmp/mg-K1/c.out ./cmd/mach
go tool cover -func=/private/tmp/mg-K1/c.out | tail -1
```

Report the before and after numbers.
