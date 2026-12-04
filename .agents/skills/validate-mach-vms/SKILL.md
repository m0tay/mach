---
name: validate-mach-vms
description: Plan and run safe live validation for Mach VM boot, SSH, networking, VirtioFS, cloning, Docker/K3s, port forwarding, DNS/proxy, or Rosetta changes. Use whenever correctness depends on real Apple Virtualization.framework guests or shared host services.
---

# Validate Mach VMs

Validate behavior on real task-owned VMs without disturbing user machines or services.

Go-port live validation uses `$validate-mach-go-live` instead; this skill's `just install` flow is for the Rust release.

## Workflow

1. Read `AGENTS.md` and [references/live-test-matrix.md](references/live-test-matrix.md).
2. Record pre-existing machines, default selection, relevant service state, containers, ports, and identified Mach processes.
3. Select the smallest live suite that covers the changed behavior. Use unique fixture names for any additional manual checks.
4. Build and sign through `just install` before exercising Virtualization.framework behavior.
5. Run the selected suite and retain exact commands, exits, and relevant output.
6. On failure, preserve logs and inspect the failing layer before cleanup.
7. Remove only task-owned fixtures and restore recorded state where practical.
8. Re-list state after cleanup and report both verification results and residual limitations.

## Safety boundaries

- Never use blanket process termination or machine deletion.
- Never assume a configured resolver, port, tunnel, or service is healthy; probe the relevant path.
- Treat guest commands as having access to shared host files under `/Users`.
- Do not claim untested distributions or host configurations are covered.
