# Mach Agent Guide

## Project truth

Mach provides Linux VMs and container integration for Apple Silicon. It is written in Go 1.27 and reaches Apple's Virtualization.framework through purego Objective-C bindings. Low overhead, fast startup, and OrbStack interface parity are goals, not measured guarantees. Do not publish performance or competitor claims without reproducible evidence.

The current implementation includes a controller (`machd`) with a Linux guest agent (`mach-agent`), VirtioFS host sharing, SSH and agent-based guest execution, Docker and K3s relays, published-port forwarding, DNS, and an AppKit menu worker. Source presence does not prove live correctness; use the validation tiers below.

v0.16.0 was the Go cutover; v0.18.0 is the first Go release published to GitHub. `docs/GO_PORT_PLAN.md` holds the gate record and the remaining open items (performance). NAT is the default VM network. Named shared, host, and bridged networks use the root `mach-networkd` helper installed by the nix-darwin module through `programs.mach.networking`; the ad-hoc-signed Mach binary cannot use vmnet directly. The earlier Rust implementation (last release v0.15.0) is retired from this tree; its source lives in git history and the `v0.15.0` tag. Rust-era `~/.mach` state is user data: Mach imports disks, images, and assets explicitly (`machctl docker import`, `machctl system migrate`, legacy tooling) and never migrates or rolls it back automatically in place.

Docker and K3s share the protected `mach-system` infrastructure VM but use separate dockerd and K3s containerd image stores. Docker images are not automatically available to Kubernetes. Host shares (`--share-users`, `--share PATH[:ro]`) expose those host files to guest commands; read-only shares are enforced by the host.

## Interface contracts

- `mach` is a transparent Linux portal. With no command it opens a shell; otherwise every argument after Mach's own portal flags (`-m`, `-u`, `-C`, `-e`, `--`) is passed unchanged to the guest. Words such as `start`, `stop`, `docker`, and `list` are guest commands, not host administration.
- `mach` owns only portal flags, help, and version handling. It starts the selected VM as an implementation detail of entering the guest.
- Administration belongs exclusively to `machctl` (`vm`, `system`, `container`, `docker`, `k8s`, `network`, `dns`, `config`, `skill`, `completion`, `version`). Run `machctl help` for the current verbs.
- Never add host-administration command routing to `mach`; the corresponding operation belongs under `machctl`.
- `mach` and `machctl` are the same signed `machd` binary dispatching on its name.
- Infrastructure Docker clients use `docker --context mach` with `~/.mach/run/docker.sock`.
- Domain and published-port availability depends on controller, resolver, relay, and guest service health; configuration alone is not proof of reachability.

`skills/machctl/` is the shipped skill for agents that *use* Mach (installed to `share/mach/skills/machctl` and embedded in the binary for `machctl skill install`); `.agents/skills/` holds the skills for developing it. When a `machctl` verb or flag changes, update the user skill; `just agent-check` validates it against `machctl help`.

Use `$review-mach-architecture` before changing these boundaries, VM ownership, host sharing, Docker/K3s storage, networking, or public claims.

Use `$ship-mach-change` whenever user-facing behavior changes, to update docs, completion, and the shipped `machctl` skill.

## Canonical commands

Use the root `justfile`; its language-neutral recipe names are the stable human and agent interface.

| Task | Command |
| --- | --- |
| List commands | `just` |
| Build signed debug binaries into `.build/` | `just build` |
| Run the dev build beside the installed Mach | `just dev-controller`, then `just dev ARGS` / `just dev-mach ARGS` |
| Format | `just fmt` |
| Metadata, lint and type checks | `just check` |
| Unit and example tests | `just test` |
| Protobuf drift, script tests, full Go tests | `just go-check` |
| Live CLI primitives | `just test-cli` |
| Full live VM suite | `just test-live` (alias `just test-go-live`) |
| First live pass, no `/Users` share, Rosetta or vmnet | `just test-go-live-isolated` |
| Other live suites | `just --list` (`test-go-*` recipes) |
| Signed archive, staged under `~/.local` | `just install` |
| Signed archive without installing | `just package` |
| Verify and stage an archive under a temp DESTDIR | `just verify-go-package ARCHIVE`, `just install-go-staged ARCHIVE DESTDIR` |
| Build and verify a signed release archive | `just release` (alias `just release-go`) |
| Agent metadata | `just agent-check` |
| Version consistency | `just version-check` |
| Nix flake checks | `just nix-check` |
| Clone-mode Codex sandbox | `just agent-codex` or `just agent-codex sandbox` |
| Codex directly on the host | `just agent-codex host` |
| Clone-mode Claude sandbox | `just agent-claude` |

`just install` never touches launchd or `~/.mach`; an earlier `mach` on `PATH` still wins. It warns if a nix-darwin `mach` is already on `PATH`.

## Developing beside the installed Mach

`just dev-controller` builds and runs `.build/machd` in the foreground with private state (`~/.mach-dev`, override with `MACH_DEV_HOME`), private DNS and proxy addresses, a private `HOME`/`DOCKER_CONFIG`/`KUBECONFIG`, and no root network helper, the same isolation as the e2e harness. `just dev ARGS` and `just dev-mach ARGS` talk only to it. The installed Mach, its launchd controller, its VMs and the user's `mach` Docker context are never touched, so a broken dev build cannot take down the machine the developer works in. `scripts/dev.sh` refuses `~/.mach` as the dev root.

## Validation tiers

- Documentation, agent metadata, or workflow-only changes: run `just agent-check`, the directly affected checks, and `git diff --check`. They do not require a product version bump or binary release.
- Go changes (`cmd/`, `internal/`, `api/`): run `just check`, `just test`, and `just build`. Protobuf or script changes also need `just go-check`. Compilation and unit tests are not live proof.
- CLI behavior: additionally run `just test-cli` and verify real exit codes and output.
- VM, SSH, networking, VirtioFS, Docker/K3s, port forwarding, DNS, or Rosetta behavior: use `$validate-mach-go-live` and run the relevant signed live suite with private state.
- Docker/K3s import or legacy state loading: use `$validate-mach-engine-import` for the copied-state gate.
- Go cutover work: use `$coordinate-mach-go-port` to resume, partition, and verify until v0.16.0 ships.
- Product release/version work: use `$release-mach`. `VERSION` is authoritative; do not hand-edit version consumers independently.

Never treat `go build`, `go vet`, or source inspection as proof of live VM behavior.

## Safety and cleanup

- Record pre-existing machines, services, containers, and relevant processes before live tests.
- Use unique task-owned fixture names and a private `MACH_HOME`. Stop or delete only state created by the task.
- Never use blanket `killall mach`, broad `pkill`, or delete user machines.
- Preserve failure logs before cleanup and restore prior service/default-machine state where practical.
- Do not expose or commit credentials, private keys, `.env` files, machine data, or local agent settings.
- Treat guest commands as able to access every host path the VM shares (`/Users` with `--share-users`).
- Treat Rust-era `~/.mach` contents as user data; never modify them in tests or tooling except through explicit import.

## Technical invariants

- `/var/db/dhcpd_leases` `lease=0x...` is an expiration timestamp, not a creation time. Record previous MAC/name timestamps before spawning the VMM, match hardware MAC first, and fall back to name only when necessary (`internal/legacy/dhcp.go`, `internal/control/workers.go`).
- Cloud-init networking must request MAC-based DHCP identity for systemd-networkd (`dhcp-identifier: mac` in `internal/control/seed.go`).
- Internal SSH uses the dedicated `<state root>/ssh/id_ed25519` identity with agent and config isolation, built in `internal/sshclient`.
- Omitted machine names derive from the distro and auto-increment on collisions; the first managed machine becomes the default and deleting the default clears it (`machctl vm default` changes it).
- The infrastructure Docker socket is relayed to `~/.mach/run/docker.sock`; published ports bind on `127.0.0.1` (`internal/control/portfwd.go`).
- Rosetta uses a Virtualization.framework Linux Rosetta directory share with VirtioFS tag `rosetta` and guest `binfmt_misc` registration.
- Unix socket paths are length-limited; use a short `TMPDIR` such as `/private/tmp/mg` for tests (`just test` does).

## Version and Git policy

- Root `VERSION` is the canonical stable SemVer value. Use `just version-set X.Y.Z`, then complete `$release-mach`; never update only manpages independently.
- Product changes increment the minor version unless the user explicitly chooses another SemVer transition. Workflow/docs-only changes keep the current product version.
- Batch product changes: land them on `main` unreleased and cut one minor release per coherent set (for example a finished feature), not one per commit.
- Preserve unrelated working-tree changes. Review exact targets before staging.
- Use conventional commits. Do not force-push, rewrite unrelated history, or publish a release without the required remote/auth checks.
- Keep the repository free of task-owned scratch files and abandoned VM fixtures.

## Parallel work

Partition agents by non-overlapping subsystems. Agents may run focused checks, but one coordinator owns `just install`, live integration suites, version synchronization, final staging, and release actions to avoid binary locks and shared-state races.
