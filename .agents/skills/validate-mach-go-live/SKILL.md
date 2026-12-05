---
name: validate-mach-go-live
description: Run, extend, or diagnose the signed live suites (test-live, test-go-live-isolated, test-go-legacy-bootstrap, test-go-migration), signed scratch builds, and private MACH_HOME runs. Use whenever correctness depends on real Apple Virtualization.framework guests or shared host services: VM boot, SSH, networking, VirtioFS, cloning, Docker/K3s, port forwarding, DNS, or Rosetta.
---

# Validate Mach Go Live

Validate Mach on real Virtualization.framework guests using private, task-owned state, without disturbing the user's machines, services, or `~/.mach`.

## Workflow

1. Read `AGENTS.md`, `docs/GO_PORT_PLAN.md`, and [references/env-and-pitfalls.md](references/env-and-pitfalls.md).
2. Record pre-existing machines, default selection, relevant services, containers, ports, and identified Mach processes with [references/host-snapshots.md](references/host-snapshots.md). Pick the smallest suite covering the changed behavior (see the matrix below).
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

Change-area matrix: CLI routing, arguments, user, working directory, transfers: `just test-cli`. VM boot, NAT, DNS, VirtioFS, clone isolation, Rosetta: `just test-live`. Infrastructure Docker or K3s: `machctl docker status`, host `docker --context mach version`, and the affected suite, without assuming Docker images are visible to K3s. Published ports: `./tests/test_go_portfwd_live.sh` or a task-owned container probed on host `127.0.0.1`. DNS/TLS: check controller and resolver state, then probe the exact name and protocol.

Also available: `just test-go-legacy-bootstrap` and `just test-go-migration <stopped-rust-machine-dir>` (needs a real stopped Rust-era disk; ask instead of faking one).

## Safety rules

- Run suites with a private signed scratch build; do not run `just install`, `just release`, or `install.sh` during validation. Stage with `scripts/stage_go_install.sh` and a temp `DESTDIR` if needed.
- Never assume a configured resolver, port, tunnel, or service is healthy; probe the relevant path. Treat guest commands as having access to shared host files under `/Users`, and do not claim untested distributions or host configurations are covered.
- Suites use a private `MACH_HOME` under `/tmp/mach-go-*`; never point them at `~/.mach`.
- No `pkill` or `killall`. Check a PID's command line (`ps -p PID -o command=`) before `kill PID`.
- Set `MACH_DNS_ADDRESS` to a task-owned port; the default `127.0.0.1:5354` can collide with a running controller or a Rust-era daemon.
- Do not load launchd jobs (`com.machvm.go.controller`, `com.machvm.go.menu`) during validation.
- Preserve failure logs before deleting. Delete with `find <exact-dir> -xdev -depth -delete`, task-owned dirs only.
- A passing compile or unit test is not live proof; state which suite actually ran.
