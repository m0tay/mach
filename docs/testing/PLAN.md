# Test plan: high unit coverage, then real-world e2e for every command

## Goal

1. **Unit and integration tests pass and cover almost everything.** Every package that holds logic reaches **≥ 95 % statement coverage**, enforced per package by `just coverage`. The suite stays green (`just check test go-check`).
2. **End-to-end tests drive real workflows** against real Virtualization.framework VMs in a sandboxed state root. That covers **every `machctl` command, every `mach` portal flag, the dashboard, and the main user journeys**, run by `just test-e2e`. A meta-test fails the suite if any public command has no e2e case.
3. **Coverage counts the e2e runs too.** E2e builds the binaries with `go build -cover`, and `just coverage-all` merges unit and e2e profiles. Code that only runs inside a real VM (purego Virtualization.framework and AppKit glue) is covered by e2e rather than faked in unit tests.

## Baseline (2026-12-06, `go test -cover ./...`, generated code excluded)

Total: **57.6 %** of 10 597 statements.

| Package | Statements | Uncovered | Notes |
| --- | ---: | ---: | --- |
| `internal/control` | 4490 | 1987 | `workers`, `machines`, `exec`, `ephemeral`, `docker_backend`, `docker_import`, `server`, `launchd`, `engine*`, `logs` |
| `cmd/mach` | 2241 | 1016 | `main.go` (admin dispatch), `tui_resources.go` (15 %), `status.go`, `kube_context.go` (5 %) |
| `internal/worker` | 936 | 790 | mostly purego VZ glue (`*_darwin_arm64.go`): e2e territory |
| `internal/applecontainer` | 412 | 174 | `setup.go` 20 % |
| `internal/tui` | 972 | 166 | 83 % |
| `internal/menu` | 219 | 117 | AppKit glue |
| `machdns`, `logx`, `kubeapi`, `sshclient`, `dockerapi`, `legacy`, `kubecontext`, `fdpass`, `portfwd`, `dockercontext`, `guest` | 1417 | 284 | 65–96 % |

Linux-only guest code (`internal/guest/*_linux.go`, `cmd/mach-agent`) isn't measured on macOS at all.

## Where each kind of test runs

| Kind | Runs on | Sandbox | Who runs it |
| --- | --- | --- | --- |
| Unit and integration (no VM) | macOS host | `t.TempDir()`, short `TMPDIR=/private/tmp/mg-*` | Codex agents, offline. The coordinator reruns socket tests, which the agent sandbox blocks. |
| Linux guest-side units (`internal/guest`, `cmd/mach-agent`) | Linux | a disposable **Mach VM** (dogfood: `machctl vm run --rm debian -- …`), or **`sbx`** (Docker Sandboxes) | the coordinator |
| E2e (real VMs, controller, Docker, K3s, DNS, dashboard) | macOS host only | private `MACH_HOME=/private/tmp/me-<id>`, a private controller, unique `e2e-<id>-…` names, isolated VMs unless the case needs `/Users` | the coordinator only (AGENTS.md: one owner for live suites) |

`sbx` can't host `machd`, because Virtualization.framework needs macOS, so e2e can't run inside it. It's useful for the Linux guest units, and for isolating agents if wanted (`just agent-codex sandbox` already gives clone-mode isolation).

Rules for every e2e case (from AGENTS.md):
- never touch the real `~/.mach`;
- record and restore prior state;
- create only `e2e-<run>-*` names, and delete only what the run created;
- keep logs on failure;
- no `killall` or broad `pkill`.

## Machine safety (non-negotiable)

Tests run on the user's own Mac, alongside their real Mach install (Homebrew, nix-darwin launchd jobs, `debian` and `nabo` VMs). **No test, agent, or harness may change anything outside its own sandbox.** If a rule can't be met, the case is skipped with a reason. It never runs "carefully".

### What the code can touch (audit, 2026-12-06)

| Host surface | Where | Risk | Rule |
| --- | --- | --- | --- |
| launchd jobs `com.machvm.go.controller` / `.menu` (fixed labels, `/bin/launchctl`, `~/Library/LaunchAgents`) | `internal/control/launchd.go` | replaces or stops the real controller | `system install/uninstall/start/stop/restart` are **never run by e2e**. Unit tests only, through a fake `launchctl` seam. |
| `/etc/resolver/mach.local` via `/usr/bin/sudo tee` | `cmd/mach/main.go` (`resolverPath`, `resolverRunner`) | edits system DNS, prompts for sudo | `dns enable/disable` are unit tests only, with both seams replaced. E2e runs `dns status` only. |
| Apple `container` installer and DNS domain via `sudo` | `internal/applecontainer/setup.go`, `dns.go` | installs system packages | unit tests with fake runners only. `container setup` and `container dns` are never run for real. |
| `~/.docker` (`docker context create mach`) | `cmd/mach/docker_context.go`, `internal/dockercontext` | rewrites the user's `mach` context | every child gets `HOME`, `DOCKER_CONFIG` and `KUBECONFIG` inside the sandbox |
| `~/.kube/config` (`kubectl config`) | `cmd/mach/kube_context.go` | rewrites the user's kube context | same as `~/.docker` |
| `~/.config/container/config.toml` | `internal/applecontainer/dns.go` | edits Apple container config | sandbox `HOME` |
| `~/.mach` (state root default) | `stateRoot()` | the user's real VMs and disks | `MACH_HOME` is always set, and must resolve under `/private/tmp/me-*` or `/private/tmp/mg-*` |
| fixed ports: DNS and proxy listeners, K3s `26443`, published ports on `127.0.0.1` | `control/dns.go`, `portfwd.go`, `k3s_relay.go` | collides with the real controller | `MACH_DNS_ADDRESS` and `MACH_PROXY_ADDRESS` set to free ports, `config set k3s.port` set to a free port, published test ports picked free (≥ 40000) |
| image downloads (`/usr/bin/curl`) | `control/images.go` | network and disk | seed the sandbox cache by APFS-cloning (`cp -c`) the real `~/.mach/cache` images (read only). Never write back. |
| subprocesses, tmux | harness | killing the user's processes or tmux sessions | kill only PIDs the run started. Private tmux server `tmux -L mach-e2e-<run>`. Never `killall`, `pkill`, or the default tmux socket. |

### Guards (task G0, runs before anything else)

1. **`scripts/machine_guard.py snapshot|verify`** records, then compares:
   - `~/.mach` metadata (file list, sizes, mtimes, hashes of yaml/json; not disk contents);
   - `~/.docker/contexts`, `~/.docker/config.json`, `~/.kube/config`, `~/.config/container`;
   - `~/Library/LaunchAgents/com.machvm.*`, and `launchctl print gui/$UID/com.machvm.go.*` state and PID;
   - `/etc/resolver/`;
   - the list of running `machd`/`mach-agent`/VM processes and their PIDs;
   - `machctl vm ls --json` against the **real** controller (read only).

   `verify` exits non-zero and prints a diff on any change. Every `just test`, `just coverage`, `just test-e2e` and agent rerun is wrapped as `snapshot → run → verify`.
2. **Unit tests are hermetic:** `just test` and `just coverage` export a throwaway `HOME`, `MACH_HOME`, `DOCKER_CONFIG` and `KUBECONFIG` under `$TMPDIR`. A `TestMain` tripwire in each package that can reach the host (`cmd/mach`, `internal/control`, `internal/applecontainer`) replaces the launchctl, sudo, resolver and installer seams with fakes that fail the test if called unexpectedly.
3. **E2e preflight refuses to start** unless all of these hold:
   - `MACH_HOME` resolves under `/private/tmp/me-*`;
   - the real controller's socket is not the one in use;
   - free disk ≥ 30 GiB;
   - free memory ≥ 4 GiB;
   - no other e2e run holds `/private/tmp/me.lock`.
   
   At most two test VMs run at once, each with 1 CPU, 1024 MiB and an 8 GiB disk unless a case needs more.
4. **Cleanup is scoped:** delete only `e2e-<run>-*` machines inside the run's `MACH_HOME`, stop only the run's controller PID, then remove the run directory. Logs move to `.build/e2e-artifacts/<run>/` first.
5. **Forbidden everywhere in tests:**
   - `sudo`;
   - `/bin/launchctl` against real labels;
   - writes to `/etc`, `~/Library`, `~/.mach`, `~/.docker`, `~/.kube`;
   - `brew`, `darwin-rebuild` and `just install`;
   - `killall` and `pkill`;
   - `docker` without `--context` pointing at the sandbox socket.

   The meta-test greps the test tree for these and fails.

The user's real VMs may be running during tests. The guard proves they were left alone.

## Baseline live results (C0, 2026-12-07)

All nine suites ran one at a time, each wrapped in `scripts/guarded.sh`. Each used a private state root, and the user's `nabo` VM kept running throughout. The final host verify was clean, and no scratch folders, worktrees or processes were left behind.

| Suite | Result | Time |
| --- | --- | ---: |
| `test-cli` | pass | 62 s |
| `test-go-live-isolated` | pass | 138 s |
| `test-live` | pass | 153 s |
| `test-go-export-import-live` | pass | 98 s |
| `test-go-legacy-bootstrap` | pass | 48 s |
| `test-go-lease-live` | pass | 50 s |
| `test-go-concurrent-boot-live` (`N=2 ROUNDS=2`, capped for a 16 GiB Mac with a VM running) | pass | 46 s |
| `test-go-upgrade-live` | pass | 48 s |
| `test-go-fresh-engine-live` | pass | 89 s |

Not run, by the machine-safety rules:
- `test-go-resolver-live` and `test-go-apple-container-live` (sudo, `/etc/resolver`);
- `test-go-package-install` (drives the user's Homebrew);
- `test-go-migration` (needs the user's legacy VM directory).

Guard tuning found on the first attempt: a running VM's `efi_vars.bin` is rewritten by Virtualization.framework (same content, new mtime), so it now counts as VM runtime state.

Unit gate (U1, real run outside the agent sandbox): **62.1 %** of 9822 statements with glue excluded. Every package threshold starts at its current floor in `coverage/thresholds.json`.

## Progress (2026-12-07)

| Step | Result |
| --- | --- |
| Wave 1 + U9 | unit 62.1 % → 70.2 % |
| Coverage pass 2 (P1–P14) | unit 77.7 %; Apple `container` and installer runners now panic in any test binary unless the executable is a temp-dir fake |
| E1 harness | private controller, cover-built `machd` + `mach-agent`, preflight refusals, private tmux, read-only APFS-clone image seeding |
| E2–E6 | 37 e2e tests; `just test-e2e` passes in 11 min under the guard, processes unchanged, no state left behind |
| Unit + e2e (`just coverage-all`, same file set as the unit gate) | **83.9 %** (1585 of 9869 statements uncovered) |
| E7 journeys | first run (create prompt, shell, reuse), controller restart survival with Docker, DNS + published port through the private listener, request-ID tracing of a failed dashboard job; upgrade stays with `just test-go-upgrade-live` |
| `just test-guest` | the Linux-only `internal/guest` tests cross-compiled and run in a private VM for the first time; coverage returns to `$GOCOVERDIR/guest-<run>` |
| Coverage pass 3 (K1 `cmd/mach`, K2 `internal/control`) | unit **80.1 %** (1963 of 9881 statements uncovered); `cmd/mach` 75.9 → 80.2 %, `control` 70.0 → 73.1 %; floors raised to 80 and 73; test seams only (`connectGuestWorker`, `machineBundledGuestAgent`, `ephemeralClientOnceCall`) |

E2e exclusions, each unit-tested through fakes and listed in `tests/e2e/commands_test.go`: `dns enable|disable` (sudo, `/etc/resolver`), `system start|stop|restart|install|uninstall` (real launchd labels), `container setup|dns|start|stop` (the system-wide Apple container service). `container status|doctor` run read-only.

The `control` and `dockerapi` floors were corrected from 70/93 to 69/92: pass 2 raised them from the rounded report value (69.96 %, 92.96 %), which put them above the measured coverage.

Linux-only guest tests that had never run before were stale and are fixed: the transfer test still assumed the old 64 KiB upload/download chunk (the limit is 256 KiB), and the retained-child signal fixture relied on bash resetting `trap '' TERM` in a subshell, which dash does not.

Product findings from the live runs (both fixed 2026-12-07 with regression tests, `c5f4a3d` and `c7ed2ee`; release as v0.27.0 pending):
- `mach` on a pty that reports 0×0 fails with "terminal dimensions must be between 1 and 65535" instead of using a default size.
- The dashboard sets a `✓ machctl …` status when a `:` job finishes, but the job's output pane does not show the status line, and the `q` that leaves the pane clears it, so the user never sees it.

## C9 final run (2026-12-07, `main` at the E7 merge)

| Gate | Result |
| --- | --- |
| `just coverage` (guarded) | pass, unit **77.7 %** (2200 of 9869 statements uncovered); no floor can rise, none above its measured value |
| `just test-e2e` (guarded, real VMs, user's `nabo` running) | pass: 42 tests in 14 min; 3 expected skips (gate self-test, `cmd/mach-agent` has no tests, fish not installed); processes unchanged, no state left |
| Command-coverage meta-test | zero uncovered public commands (11 reviewed exclusions) |
| `just coverage-all` (unit + 34 e2e runs + 1 in-VM guest run) | **84.0 %** on the unit gate's files (1582 of 9869 uncovered); Linux guest code, reached only in the VM, **61.3 %** (174 of 450) |
| `just check`, `just build`, `just go-check` | pass |

Excluded glue measured by e2e: `internal/worker/*_darwin_arm64.go` 74.8 % of 702, `internal/gen/**` 58.3 % of 2134, `internal/menu/appkit_darwin.go` 27.0 % of 152 (no e2e drives the menu bar), `cmd/mach-agent/main.go` 0 % (the harness builds the guest agent without `-cover`).

**Not yet met** from "Done means": packages under 95 % by unit tests: `internal/control` 70.0, `cmd/mach` 75.9, `internal/applecontainer` 81.3, `internal/machdns` 84.8, `internal/kubecontext` 85.1, `internal/worker` 86.3, `internal/legacy` 87.1, `internal/fdpass` 88.4, `internal/sshclient` 90.0, `internal/logx` 90.4, `internal/menu` 91.0, `internal/dockerapi` 93.0, `internal/portfwd` 93.0, `internal/kubeapi` 94.6. Largest remaining files: `cmd/mach/main.go`, `internal/control/{machines,workers,docker_import,launchd,machine_disks}.go`.

## Coverage policy

- `coverage/thresholds.json` lists a minimum per package (target 95, raised over time and never lowered), plus an **explicit, reviewed exclusion list** of files whose code only runs against real Apple frameworks:
  - `internal/worker/*_darwin_arm64.go`;
  - `internal/menu/appkit_darwin.go`;
  - `internal/gen/**`;
  - `cmd/mach-agent/main.go`.

  Excluded files must still be exercised by e2e, and `just coverage-all` reports them.
- Pure logic hidden inside glue files is **moved out** into testable files (no behaviour change) rather than excluded.
- Test seams are package-level `var` hooks or small interfaces, never build tags that change shipped behaviour.

## Waves

The coordinator lands G0 first, then does the setup (task C0), runs wave 1 (eleven agents in parallel) and wave 2 (seven agents, mostly parallel), then finishes (task C9). Each agent works in its own worktree off `main` with its own `TMPDIR`/`GOCACHE` under `/private/tmp/mg-<task>`. Agents leave their work uncommitted; the coordinator reviews, reruns, merges and commits.

| # | Task | Owns | Wave |
| --- | --- | --- | --- |
| G0 | Machine guard: `scripts/machine_guard.py`, hermetic `just test`, `TestMain` tripwires, guard-wrapped recipes | `scripts/machine_guard.py`, `justfile` test recipes, new `*/guard_test.go` | 0 (first) |
| C0 | Baseline: run every live suite, fix `just check` needing `CGO_ENABLED=0`, record failures | `justfile` | 0 |
| U1 | Coverage tooling: `just coverage`, thresholds, exclusions, HTML report, `coverage-all` merge | `scripts/coverage.py`, `coverage/`, the coverage recipes in `justfile` | 1 |
| U2 | `cmd/mach` admin dispatch and arg parsing | new `cmd/mach/admin_cov_test.go` | 1 |
| U3 | `cmd/mach` dashboard resources, status rendering, kube context | new `cmd/mach/resources_cov_test.go` | 1 |
| U4 | `cmd/mach` logs, completion, portal, render, output | new `cmd/mach/cli_cov_test.go` | 1 |
| U5 | `internal/control` machines, disks, images | new `internal/control/machines_cov_test.go` | 1 |
| U6 | `internal/control` workers, exec, transfer | new `internal/control/workers_cov_test.go` | 1 |
| U7 | `internal/control` ephemeral, server, launchd, logs, config, dns | new `internal/control/server_cov_test.go` | 1 |
| U8 | `internal/control` Docker and K3s engine paths | new `internal/control/engine_cov_test.go` | 1 |
| U9 | Small packages to ≥ 95 % | each package's new `*_cov_test.go` | 1 |
| U10 | `internal/tui` to ≥ 95 % | new `internal/tui/cov_test.go` | 1 |
| U11 | `internal/worker` and `internal/applecontainer`: move pure logic out of glue and test it | the files named in its handoff | 1 |
| E1 | E2e harness (Go, `//go:build e2e`): private controller, cover-built binaries, fixtures, cleanup, tmux driver | `tests/e2e/harness/*`, the `test-e2e` recipes | 2 (first) |
| E2 | E2e: every `machctl vm` command | `tests/e2e/vm_test.go` | 2 |
| E3 | E2e: `docker`, `k8s` and `container` commands, plus a real `docker run` with a published port | `tests/e2e/engine_test.go` | 2 |
| E4 | E2e: `network`, `dns`, `config`, `system`, `completion`, `version`, `help`, `logs`, `bundle`, plus the command-coverage meta-test | `tests/e2e/system_test.go`, `tests/e2e/commands_test.go` | 2 |
| E5 | E2e: the `mach` portal, all flags, tty and non-tty, stdin and stdout, signals, exit codes | `tests/e2e/portal_test.go` | 2 |
| E6 | E2e: dashboard journeys through tmux | `tests/e2e/tui_test.go` | 2 |
| E7 | E2e journeys: first run, restart survival, upgrade, DNS plus a published port end to end; Linux guest units in a Mach VM | `tests/e2e/journeys_test.go`, the `test-guest` recipe | 2 |
| C9 | Coordinator: merge, run `just coverage`, `just test-e2e` and `just coverage-all`, fix the gaps found, record results here (done 2026-12-07, see "C9 final run") | | |

E2 to E7 start once E1's harness API is merged; they build on it and touch disjoint files.

## Done means

- `scripts/machine_guard.py verify` passes after every run: unit, coverage and e2e.
- `just check test go-check coverage` is green, with every package at or above its threshold (≥ 95 % for logic packages).
- `just test-e2e` is green on a quiet Mac. The command-coverage meta-test lists zero uncovered public commands.
- `just coverage-all` (unit plus e2e) is reported in this file, with the excluded-file coverage measured by e2e.
- Every bug found gets a regression test.

Handoffs live in `docs/testing/handoffs/`. Each agent's prompt is `_common.md` followed by its task file.

## Launching an agent

```bash
T=U5-control-machines; tag=${T%%-*}
git worktree add -b test/$tag ../mach-test-$tag main && mkdir -p /private/tmp/mg-$tag
cat docs/testing/handoffs/_common.md docs/testing/handoffs/$T.md | sed "s/<TASK>/$tag/g" |
  GOFLAGS=-mod=mod GOPROXY=off GOMODCACHE=$HOME/go/pkg/mod \
  codex exec -m gpt-5.6-luna -c model_reasoning_effort='"medium"' -s workspace-write \
    --add-dir /private/tmp/mg-$tag -C ../mach-test-$tag -o /private/tmp/mg-$tag/report.md -
```

Run up to four or five at once. Merge order: U1 first, so the gate exists, then the rest in any order. Raise each package's threshold in `coverage/thresholds.json` as its task lands.
