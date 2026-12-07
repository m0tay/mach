# E6: e2e for dashboard journeys in tmux

**Owns:** `tests/e2e/tui_test.go`. Build on the merged E1 harness (`tests/e2e/harness`): read its README and API first, and don't change it except by adding small helpers, listed in your report.

You can't run VMs in your sandbox. Write the cases so they compile (`go vet -tags e2e ./tests/e2e/...`) and are obviously correct; the coordinator runs them live and sends you failures. Every case calls `harness.Covers("group verb")` for each command it exercises, uses `e.Name`, and leaves nothing behind.

Use `e.TUI(120, 30)`. Cover:
- the VM view with real VMs;
- `:containers`, `:images`, `:pods`, `:deployments`, `:services` and `:nodes` (gated on the engines), plus `:network`, `:dns`, `:config` and `:system`;
- `/` filter;
- start and stop from the keys, with the ✓ status;
- `:vm ls` as a background job with the output pane, `!` reopen and `q`;
- `:system logs --follow` then ctrl+c, with the dashboard still alive;
- `:vm create debian --name …` while the table keeps refreshing (no DeadlineExceeded);
- Tab completion of a VM name and a flag, and that the prompt renders `:vm ls` on the last line;
- the help screen;
- `:q` exiting 0.

Assert on screen text with `WaitFor`, never fixed sleeps.

## Machine safety
Drive the dashboard only through the harness `TUI` driver (private tmux server). Never run actions that reach launchd or sudo from the dashboard (`:system install`, `:dns enable`, and so on).
