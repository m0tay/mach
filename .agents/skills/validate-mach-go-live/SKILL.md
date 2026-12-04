---
name: validate-mach-go-live
description: Run, extend, or diagnose the signed Go live suites (test-go-live, test-go-live-isolated, test-go-legacy-bootstrap, test-go-migration), signed scratch builds, and private MACH_HOME runs for the Go port. Use instead of validate-mach-vms for Go work.
---

# Validate Mach Go Live

Validate the Go port on real Virtualization.framework guests using private, task-owned state. The Rust release stays installed and untouched.

## Workflow

1. Read `AGENTS.md`, `docs/GO_PORT_PLAN.md`, and [references/env-and-pitfalls.md](references/env-and-pitfalls.md).
2. Write a host baseline with [references/host-snapshots.md](references/host-snapshots.md).
3. Run exactly one recipe, capture its exit code, and report before widening scope.
4. On failure, copy logs out of the retained scratch dir before any cleanup, then inspect the failing layer.
5. Delete only the exact task-owned scratch dirs, then write a post-run snapshot and diff it against the baseline.
6. Report the exit codes, the diff result, and residual limits.

## Widening order

1. `MACH_GO_DISTROS=debian just test-go-live-isolated`
2. `MACH_GO_DISTROS=debian just test-go-live`
3. `MACH_GO_DISTROS=ubuntu just test-go-live`
4. `MACH_GO_TEST_ROSETTA=1 MACH_GO_DISTROS=debian just test-go-live`
5. vmnet (blocked until an approved signing identity exists)

Also available: `just test-go-legacy-bootstrap` and `just test-go-migration <stopped-rust-machine-dir>` (needs a real stopped Rust disk; ask instead of faking one).

## Safety rules

- Never run `just install` or `install.sh` for Go work; they overwrite the Rust fallback. Use `scripts/stage_go_install.sh` with a temp `DESTDIR` if staging is needed.
- Suites use a private `MACH_HOME` under `/tmp/mach-go-*`; never point them at `~/.mach`.
- No `pkill` or `killall`. Check a PID's command line (`ps -p PID -o command=`) before `kill PID`.
- Set `MACH_DNS_ADDRESS` to a task-owned port; the default `127.0.0.1:5354` collides with the Rust release.
- Do not load launchd jobs (`com.machvm.go.controller`, `com.machvm.go.menu`) during validation.
- Preserve failure logs before deleting. Delete with `find <exact-dir> -xdev -depth -delete`, task-owned dirs only.
- A passing compile or unit test is not live proof; state which suite actually ran.
