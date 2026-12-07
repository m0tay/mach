# E4: e2e for `network`, `dns`, `config`, `system`, `completion`, `version`, `help`, `logs`, `bundle`, and the command-coverage meta-test

**Owns:** `tests/e2e/system_test.go` and `tests/e2e/commands_test.go`. Build on the merged E1 harness (`tests/e2e/harness`): read its README and API first, and don't change it except by adding small helpers, listed in your report.

You can't run VMs in your sandbox. Write the cases so they compile (`go vet -tags e2e ./tests/e2e/...`) and are obviously correct; the coordinator runs them live and sends you failures. Every case calls `harness.Covers("group verb")` for each command it exercises, uses `e.Name`, and leaves nothing behind.

Cover:
- `network status` with `--json`;
- `dns status` only. `dns enable|disable` write `/etc/resolver` through sudo, so they stay unit-tested (U2/U7) and are listed as e2e exclusions in the meta-test with that reason;
- `config list|get|set` for every key, and an invalid value;
- `system status|doctor|logs` (events, `--file` with filters, and `--follow` bounded);
- `system bundle` (contents and exclusions);
- `system migrate` against the private root only. `system start|stop|restart|install|uninstall` use the real launchd labels, so they are **never run in e2e**; they are unit-tested through the launchctl seam and listed as meta-test exclusions;
- `container setup` and `container dns` (sudo installers) are also exclusions;
- `completion bash|zsh|fish`, each script sourced in that shell, then `__complete` answers;
- `version`, `help`, `help GROUP`, `GROUP --help` and `VERB --help`.

**Meta-test (`commands_test.go`):** read the public command list from `machctl help` and `machctl __complete`, and fail if any `group verb` has no e2e case. Cases register with `harness.Covers("vm create")`; add that helper to the harness if E1 didn't (coordinate by keeping it additive).

The meta-test exclusion list is a reviewed constant with a reason per entry. It also includes the forbidden-pattern grep from PLAN.md.
