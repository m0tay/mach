# Mach Agent Guide

## Project truth

Mach provides Linux VMs and container integration for Apple Silicon through Rust and Objective-C bindings to Apple's Virtualization.framework. Low overhead, fast startup, and OrbStack interface parity are goals, not measured guarantees. Do not publish performance or competitor claims without reproducible evidence.

The current implementation includes VirtioFS host sharing, APFS clone attempts with copy fallbacks, SSH guest execution, a Docker socket tunnel, port forwarding, DNS/proxy services, and optional K3s. Source presence does not prove live correctness; use the applicable validation tier below.

The Go 1.27 rewrite is specified in `docs/GO_PORT_PLAN.md`. Rust is a behavioral and implementation reference while the Go product is built, not a runtime that the Go release must coordinate with. Keep the Rust release available until the Go live, engine, packaging, and performance gates pass; do not infer that the Go path is production-ready from scaffolding or compilation. Importing useful disks, images, and assets is in scope, but automatic in-place Rust-state migration and rollback are not release gates.

Docker and K3s share the protected `mach-system` infrastructure VM but use separate dockerd and K3s containerd image stores. Docker images are not automatically available to Kubernetes. The host bridge listens on `0.0.0.0:32222` and validates peers. Host `/Users` sharing exposes host files to guest commands.

## Interface contracts

- `mach` is a transparent Linux portal. With no command it opens a shell; otherwise every argument after Mach's own selection/environment flags is passed unchanged to the guest. Words such as `start`, `stop`, `docker`, and `list` are guest commands, not host administration.
- `mach` owns only portal flags, help, and version handling. It automatically starts the selected VM as an implementation detail of entering the guest.
- Administration belongs exclusively to `machctl`, including inspection, diagnostics, configuration, daemons, Docker/Kubernetes control, mounts, export/import, clone, and rename.
- Never add host-administration command routing to `mach`; the corresponding operation belongs under `machctl`.
- Infrastructure Docker clients use `docker --context mach` with `~/.mach/run/docker.sock`.
- Domain and published-port availability depends on daemon, resolver, tunnel, and guest service health; configuration alone is not proof of reachability.

Use `$review-mach-architecture` before changing these boundaries, VM ownership, host sharing, Docker/K3s storage, networking, or public claims.

## Canonical commands

Use the root `justfile`; its language-neutral recipe names are the stable human and agent interface.

| Task | Command |
| --- | --- |
| List commands | `just` |
| Build signed debug binary | `just build` |
| Format | `just fmt` |
| Metadata + type checks | `just check` |
| Unit and doc tests | `just test` |
| Live CLI primitives | `just test-cli` |
| Full live VM suite | `just test-live` |
| Signed install + package | `just install` |
| Agent metadata | `just agent-check` |
| Version consistency | `just version-check` |
| Go/protobuf checks | `just go-check` |
| Nix flake checks | `just nix-check` |
| Clone-mode Codex sandbox | `just agent-codex` or `just agent-codex sandbox` |
| Codex directly on the host | `just agent-codex host` |
| Clone-mode Claude sandbox | `just agent-claude` |

## Validation tiers

- Documentation, agent metadata, or workflow-only changes: run `just agent-check`, the directly affected checks, and `git diff --check`. They do not require a product version bump or binary release.
- Rust or Objective-C changes: run `just check`, `just test`, and `just install`. The install step provides the entitlements required by Virtualization.framework.
- CLI behavior: additionally run `just test-cli` and verify real exit codes and output.
- VM, SSH, networking, VirtioFS, Docker/K3s, port forwarding, DNS, proxy, or Rosetta behavior: use `$validate-mach-vms` and run the relevant live suite.
- Go port work: use `$coordinate-mach-go-port` to resume, partition, and verify; `$validate-mach-go-live` for signed Go live suites (never `just install`, which replaces the Rust fallback); and `$validate-mach-engine-import` for the copied-state Docker/K3s gate.
- Product release/version work: use `$release-mach`. `VERSION` is authoritative; do not hand-edit version consumers independently.

Never treat `cargo check` or source inspection as proof of live VM behavior.

## Safety and cleanup

- Record pre-existing machines, services, containers, and relevant processes before live tests.
- Use unique task-owned fixture names. Stop or delete only state created by the task.
- Never use blanket `killall mach`, broad `pkill`, or delete user machines.
- Preserve failure logs before cleanup and restore prior service/default-machine state where practical.
- Do not expose or commit credentials, private keys, `.env` files, machine data, or local agent settings.
- Treat guest commands as able to access shared host paths under `/Users`.

## Technical invariants

- `/var/db/dhcpd_leases` `lease=0x...` is an expiration timestamp, not a creation time. Record previous MAC/name timestamps before spawning the VMM, match hardware MAC first, and fall back to name only when necessary.
- Cloud-init networking must request MAC-based DHCP identity for systemd-networkd.
- Internal SSH uses the dedicated `~/.mach/ssh/id_ed25519` arguments from `crate::ssh::mach_ssh_args()`; both the Mach key and host public keys are injected through cloud-init.
- The first created machine becomes the default. Deleting the default clears it. Omitted names derive from the distro and auto-increment on collisions.
- `machctl docker start` tunnels the infrastructure guest socket to `~/.mach/run/docker.sock`; dynamic forwarding binds published ports on `127.0.0.1`.
- Rosetta uses `VZLinuxRosettaDirectoryShare`, VirtioFS tag `rosetta`, and guest `binfmt_misc` registration.

## Version and Git policy

- Root `VERSION` is the canonical stable SemVer value. Use `just version-set X.Y.Z`, then complete `$release-mach`; never update only Cargo, manpages, or Homebrew definitions.
- Product changes increment the minor version unless the user explicitly chooses another SemVer transition. Workflow/docs-only changes keep the current product version.
- Preserve unrelated working-tree changes. Review exact targets before staging.
- Use conventional commits. Do not force-push, rewrite unrelated history, or publish a release without the required remote/auth checks.
- Keep the repository free of task-owned scratch files and abandoned VM fixtures.

## Parallel work

Partition agents by non-overlapping subsystems. Agents may run focused checks, but one coordinator owns `just install`, live integration suites, version synchronization, final staging, and release actions to avoid binary locks and shared-state races.
