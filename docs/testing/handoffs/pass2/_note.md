
## Guard rules for pass 2
- G0 `TestMain` tripwires exist in `cmd/mach` (`guard_test.go`), `internal/applecontainer` (`guard_test.go`) and `internal/control` (`worker_start_test.go`). Don't add another `TestMain` or remove the tripwires.
- The tripwired seams include `resolverRunner`, `launchctlCommand`, `installerRunner`, `installerCommandRunner`, `dockerCommandRunner`, `kubectlCommandRunner`, `executableFinder`, `containerRunner` and `downloadImageBytes` (downloads are only allowed to `http://127.0.0.1:`). In a test, swap in your own fake and restore the tripwire with `t.Cleanup`.
- `HOME` is a temp dir in every test run (`just test`/`just coverage` run through `scripts/guarded.sh`). A test that needs HOME-relative paths sets `t.Setenv("HOME", t.TempDir())`.
- Your sandbox blocks sockets, including loopback. Write those tests anyway, and list them in your report; the coordinator runs them outside the sandbox, inside the guard.
- Don't edit `coverage/thresholds.json`.
