---
name: validate-mach-engine-import
description: Prove the Go Docker/K3s compatibility path against a copy of the user's Rust mach-system state, then restore the Rust engine. Use when changing docker import, the Docker/K3s relays, legacy state loading, or the engine gate in docs/GO_PORT_PLAN.md.
---

# Validate Mach Engine Import

Exercise `machctl docker import|enable|start|status` and `machctl k8s status` on a copy of the installed Rust `mach-system`, with private Go state, Docker config, and kubeconfig. The original must stay byte-identical and the real contexts untouched.

## Workflow

1. Read `AGENTS.md`, the "Staged legacy engine compatibility" section of `docs/GO_PORT_PLAN.md`, and [references/engine-import-procedure.md](references/engine-import-procedure.md).
2. Use `$validate-mach-go-live` for the host baseline and the scratch build, ad-hoc signing, and controller start. Do not duplicate them here.
3. Ask the user for explicit approval before stopping the Rust engine. Without it, stop after unit tests (`just go-check`); do not touch the engine.
4. Record the original hashes (`machine.yaml`, `disk.raw`, `efi_vars.bin`), the real Docker context, the kube context, and the Rust engine's enabled/running state. Check free disk space: import is a full copy, so budget the disk size roughly twice.
5. Copy the stopped source, import into a private `MACH_HOME`, then enable and start. Keep `DOCKER_CONFIG` and `--kubeconfig` private.
6. Prove data with a labeled Docker volume and a non-writing reader pod on an existing PVC. Then run graceful controller restart and `SIGKILL` recovery of the private controller only.
7. Re-hash the original and the copy. Any mismatch is a failure; preserve logs before cleanup.
8. Stop the private controller, delete only the exact fixtures and scratch directories, restore the recorded Rust engine state, and re-list contexts and processes.

## Safety boundaries

- Never modify, move, or delete anything under `~/.mach`. Never set the real Docker or kube context.
- Never use `pkill` or `killall`; check a PID's command line before signaling it.
- Do not claim production readiness from this gate; report what was and was not proven.
