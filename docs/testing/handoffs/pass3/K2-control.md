# K2: lift `internal/control` unit coverage (pass 3, toward 80% global)

Global unit coverage is 77.7% (2200 of 9869 statements uncovered). The goal is 80%. Your share: **raise `internal/control` from 70.0% to at least 73.5%**, which is about 160 more covered statements.

Put every new test in `internal/control/k2_cov_test.go`. Prefix helpers with `k2`.

Targets, as file:function (current %):
- `machines.go`: `createManagedMachine` (67), `cloneOrCopy` (18), `writeAtomic` (57). Machines file in total: 141 uncovered.
- `machine_disks.go`: the error branches of `ExportMachine` (66) and `ImportMachine` (64).
- `docker_import.go`: `sparseCopyOpenFile` (69), `copyDataRange` (61), `safeImportMachinesRoot` (50). Use real temp files, including sparse files with holes.
- `exec.go`: `machineGuestClientMode` (38), `probeWorkerIP` (28), `refreshWorkerIP` (0), `dropGuestConn` (0), `execClient` (60).
- `ephemeral.go`: `ephemeralClientOnce` (22), `ephemeralClient` (0).

Reuse the existing fakes and server constructors in this package's tests. Read them first.

The package's `TestMain` tripwires refuse the real HOME, launchctl and Apple `container`. Never weaken them. Never spawn a real VMM or worker. Anything that needs Virtualization.framework stays untested.

Measure with:

```
go test -cover -coverprofile=/private/tmp/mg-K2/c.out ./internal/control
go tool cover -func=/private/tmp/mg-K2/c.out | tail -1
```

Report the before and after numbers.
