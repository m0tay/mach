# C0: baseline (coordinator, not an agent)

1. On a quiet Mac, record the pre-existing VMs, controller state and Docker containers.
2. Run `just test-cli`, `just test-live`, `just test-go-live-isolated` and every other `test-go-*` recipe (each uses a private state root). Record pass or fail and duration in `docs/testing/PLAN.md` under a new "Baseline live results" section, and preserve the logs of failures.
3. Fix the `justfile` so `just check` works without exporting `CGO_ENABLED=0`.
4. Make `just test` green from a fresh shell, so agents start from a passing suite.
