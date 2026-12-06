# Go 1.27 Port: Apple Containers and gRPC

## Goal

Replace Mach's Rust host implementation with an idiomatic, performance-conscious Go 1.27 implementation on Apple Silicon and macOS 26+. Use the Rust product as a source of proven capabilities and domain knowledge, but implement the redesigned interfaces and runtime architecture described here rather than translating Rust line by line. The finished product has three workload paths:

- Mach owns persistent and ephemeral full Linux VMs through Virtualization.framework.
- Apple `container` is the default OCI microVM and new Kubernetes engine.
- Docker Engine remains an opt-in compatibility backend for Docker API, Compose, and existing `mach-system` data.

Keep the working Rust release available as a fallback until the Go implementation passes live VM, engine, packaging, and performance gates. Do not ship a mixed Rust/Go runtime. Existing disks, images, and other useful assets may be copied or explicitly imported, but automatic in-place Rust-state conversion, dual-runtime ownership, and rollback coordination are not release gates.

## Rewrite strategy

- Port capabilities, not source structure. Choose Go-native concurrency, ownership, error handling, and process boundaries.
- Preserve the deliberate product identities: `mach` is a transparent Linux portal and `machctl` is the administrative resource CLI.
- Prefer bounded goroutines, streaming I/O, pooled or reusable buffers where measurements justify them, and native framework data paths over Go copies.
- Treat Debian as the first complete vertical slice. Expand to Ubuntu and other supported distributions after the Debian VM, portal, lifecycle, and persistence gates pass.
- Reuse cloud images, raw disks, and assets through explicit copy/import paths. Do not make legacy metadata schemas or a running Rust installation part of normal Go startup.
- Retain migration helpers only when they are small, isolated import tools. They must not complicate the production controller or delay the Go cutover.

## User interface

### `mach`: transparent VM portal

```text
mach [-m MACHINE] [-u USER] [-C DIRECTORY] [-e KEY[=VALUE]] [--] [COMMAND...]
```

- No command opens a shell in the selected/default VM.
- Every other command is passed unchanged to Linux. Never intercept lifecycle words: `mach start` executes guest `start`.
- Preserve stdin, stdout, stderr, TTY dimensions, signals, environment selection, and the exact guest exit status.
- Automatically start a stopped VM.
- Map host working directories under `/Users` to the identical guest path.
- Default to a guest user matching the macOS username and UID/GID; allow `-u root`.
- Prompt to create the default Ubuntu VM only in an interactive terminal. Automation gets a clear error.
- Prefer the Virtio-socket agent and fall back to SSH for recovery or migrated guests awaiting upgrade.

### `machctl`: administration

```text
machctl vm create|ls|inspect|start|stop|restart|rm|clone|run|logs|ssh|default
machctl container setup|start|stop|status|doctor
machctl docker enable|disable|start|stop|restart|status|logs|reset
machctl system start|stop|restart|status|doctor|logs|install|uninstall|migrate
machctl config list|get|set
machctl network status
machctl completion
machctl version
```

- `machctl vm run --rm DISTRO -- COMMAND` creates an APFS copy-on-write ephemeral full VM.
- Use Apple's `container` CLI directly for OCI run/build/image/volume/network operations.
- Use `container cluster` and `kubectl` directly for new Kubernetes clusters.
- Use standard `docker` and `docker compose` after `machctl docker enable`.
- Do not duplicate workload CLIs inside `machctl`.
- Read operations support `--json`.
- `machctl completion bash|fish|zsh` emits a script for the staged command groups and subcommands. For zsh, load it after `compinit`.
- Exit codes are `0` success, `2` usage, `3` not found, `4` conflict, `5` unavailable, and `1` other failure.

## Engine policy

- Fresh installs use Apple container and do not create `mach-system`.
- Existing Docker/K3s installations remain intact and operational as a legacy compatibility backend.
- Never delete or silently convert Docker images, volumes, or K3s data.
- New Kubernetes clusters use Apple container clusters. Existing K3s remains available until explicitly migrated or removed.
- Document image export/import because Apple and Docker image stores are independent.
- Use `<name>.mach.local` for VMs, `<name>.container.mach.local` for Apple containers, and `<name>.docker.mach.local` for Docker containers.

Pin and validate Apple container 1.7.1 initially. Treat its signed installer and XPC helpers as an external runtime dependency. Record release URL, SHA256, package signature identity, and minimum version in a dependency lock. `machctl container setup` verifies these values before requesting installation authorization. Use only documented CLI and structured-output contracts; never bind undocumented XPC APIs.

## Runtime architecture

- Ship one multicall Go host binary for `mach`, `machctl`, the launchd controller, menu worker, and isolated VMM workers.
- Build a separate static `linux/arm64` guest-agent binary.
- Run an on-demand per-user launchd controller as the only metadata writer and lifecycle coordinator.
- Run every full VM in a separate worker process so native crashes cannot corrupt the controller.
- Bind libobjc, Virtualization.framework, AppKit, vmnet, and libdispatch directly from Go through `purego`.
- Use typed ownership wrappers, native-allocated Objective-C blocks, integer callback handles, autorelease pools, and locked native threads. Do not pass native pointers between arbitrary goroutines.
- Keep packet, disk, and filesystem data paths in VZ, vmnet, and VirtioFS. Native calls from Go remain control-plane-only.
- Use a macOS 26 vmnet network with DHCP reservations and native TCP/UDP forwarding. Remove DHCP lease-file scraping after the new network path is live.
- Configure one VZ Virtio socket device per VM for guest control, command streams, file transfer, Docker/Kubernetes relays, and host integration.
- Eliminate the public TCP host bridge once migrated guests use the authenticated Virtio channel.
- Retain raw disks and APFS cloning for migrated machines. Change disk formats only after separate measurements.

## gRPC contracts

Use protobuf and grpc-go over both transports:

- `mach.control.v1alpha1` over `~/.mach/run/machd.sock` mode `0600`.
- `mach.guest.v1alpha1` over VZ Virtio sockets.

The controller API covers system health/events, VMs, engines, configuration, and explicit import tooling. The guest API covers health, bidirectional exec, terminal resize, file transfer, socket relay, and shutdown.

- Verify Unix peer credentials in addition to filesystem permissions.
- Use bidirectional streams for exec, transfer, and proxy operations.
- Use server streams for logs and lifecycle events.
- Enable gRPC health and reflection only on the same-user local socket.
- Require deadlines for unary operations.
- Default to 4 MiB control messages and 64 KiB stream chunks.
- Do not compress local or Virtio traffic unless benchmarks justify it.
- Use Buf for lint, generation, and breaking-change checks.
- Keep the API experimental as `v1alpha1`; do not promise compatibility until it graduates.

## State and asset import

- The Go controller is the sole writer of Go state and reconciles runtime state from its workers rather than trusting stale files.
- Fresh Go state is the production default. Preserve default-machine and protected infrastructure rules inside that state.
- Provide explicit, offline import or copy paths for useful raw disks, cloud-image caches, and user-selected assets.
- Imported disks must receive a Go seed and guest agent through a task-owned copy or another explicit conversion step; never mutate the source implicitly.
- The existing experimental metadata migration and SSH bootstrap code may remain as optional tooling while useful, but it is not a production cutover prerequisite and must not shape normal worker ownership.

## Nix and build policy

- Target `aarch64-darwin` and pin nixpkgs in `flake.lock`.
- Use Go 1.27.4. If pinned nixpkgs lags, temporarily overlay the official Go source and remove the overlay when nixpkgs catches up.
- The development shell owns Go, protobuf, Buf, protoc plugins, gopls, golangci-lint, gotestsum, govulncheck, just, shellcheck, and packaging tools.
- Xcode Command Line Tools/macOS SDK 26 remain host prerequisites.
- Use `go 1.27`, `toolchain go1.27.4`, `go.mod`, `go.sum`, and `buildGoModule` with a fixed vendor hash.
- Build with `-trimpath`, deterministic version injection, reproducible archives, and entitlement signing after linking.
- Keep Apple's signed runtime package outside the Nix store so its signatures and launchd/XPC layout remain intact.

## Performance gates

Record Rust baselines before replacing it. Targets are acceptance criteria, not current performance claims:

- `machctl status` and `vm ls` p95 no slower than Rust, targeting under 25 ms.
- Warm `mach true` host overhead under 50 ms.
- VM boot-to-agent no more than 5% slower than the Rust boot-to-SSH baseline.
- File/socket relay throughput at least 95% of baseline.
- Idle controller below 0.1% CPU and 50 MiB RSS.
- No unbounded goroutines, queues, buffers, or Apple-container polling.
- Benchmark Apple container separately from Mach VMs; do not assume it is faster.

The Rust v0.15.0 baseline was captured on 2026-12-05 on a MacBookPro18,1 (macOS build 26B123) with the signed Homebrew cask, in a private state root built by `scripts/perf_fixture_rust.sh`, against a Debian VM with 2 CPUs, 2048 MiB, and 20 GiB. The matching Go fixture comes from `scripts/perf_fixture_go.sh`. Characterization matched every synthetic fixture. Warm commands took 50 samples each; boot, transfer, and idle were measured with `scripts/port_perf_extra.py` (5 boots, 3 × 256 MiB each way, 60 s idle). First Go run against that baseline:

| Gate | Rust | Go | Result |
| --- | --- | --- | --- |
| `status` p95 | 13.7 ms | 11.2 ms | pass |
| `vm ls` p95 | 11.9 ms | 11.4 ms | pass |
| warm `mach true` end-to-end p95 | 160.8 ms | 110.1 ms | overhead not yet isolated |
| boot to ready, median | 5266 ms | 3043 ms | pass |
| push, median | 449 MiB/s | 169 MiB/s | fail |
| pull, median | 452 MiB/s | 220 MiB/s | fail |
| idle controller CPU / RSS | — | 0.0% / 81 MiB | RSS fail |

The idle RSS was sampled right after the transfer bursts; the same controller was at 26 MiB a few minutes later. The run also found that Go uploads land root-owned with mode 0600, that one `vm stop` returned `context deadline exceeded` while still succeeding, and that Go boot samples sit within 8 ms of 3.04 s, which suggests a fixed wait. The Rust fixture avoids `machctl stop`/`delete` during teardown because Rust stop terminates every host Docker SSH tunnel, including the real `mach-system` one; no tunnel was running during the boot samples.

## Implementation sequence

1. Capture Rust capability characterization and performance baselines using the [Rust baseline procedure](GO_PORT_BASELINE.md); do not preserve obsolete CLI quirks as requirements.
2. Establish the pinned flake, Go module, Buf configuration, protobuf APIs, and generated bindings.
3. Implement the multicall CLI, controller, Go state loader, optional import adapters, versioned API, and event model.
4. Implement controller-only Go state ownership and explicit asset/disk import boundaries.
5. Implement direct Go Objective-C runtime bindings and isolated VZ/vmnet workers.
6. Implement the Linux guest agent and transparent `mach` streaming behavior.
7. Integrate Apple container 1.7.1, dependency verification, DNS, status, and Kubernetes visibility.
8. Port Docker/K3s compatibility without enabling it on fresh installations.
9. Implement ephemeral full VMs, menu integration, crash recovery, and cleanup.
10. Pass all acceptance gates, cut packaging to Go, remove Rust from the shipped product, and release as Mach v0.16.0.

### Current status

The Debian-first VM core is live, not merely compile-tested. A production-mode Go controller now owns fresh managed VMs and separate native worker processes. The signed task-owned Debian suite passes create, automatic start, transparent command execution, UID/GID mapping, writable `/Users` sharing, binary transfer, exact exit codes, restart persistence, independent cloning, disposable VMs, default NAT DHCP, and live IPv4 reporting. Isolated Debian passed first in its own scoped run. These tests use a private temporary `MACH_HOME` and leave the installed Rust release untouched.

The repository also has the Go protobuf/controller/guest contracts, same-user Unix sockets, cloud-image acquisition and NoCloud provisioning, persistent EFI state, explicit vmnet reservations and forwarding code, Apple container dependency verification, bounded lifecycle polling, read-only DNS visibility, legacy Docker/K3s discovery, an explicit copy-only Docker import path, metadata-driven `machctl` help/completion, Go manpages, and deterministic construction and verification of the package-only Go release archive. The Docker import, opt-in lifecycle/context, Docker API/Compose, named-volume preservation, and K3s relay/PVC preservation paths have deterministic coverage and passed their Debian copied-state live gate. A controller-backed AppKit menu worker refreshes a sorted status snapshot and routes regular-VM lifecycle actions through controller RPCs without reading state files directly. Its package and launchd install, restart, stop, start, and uninstall lifecycle passes with a private state root; isolated-account GUI interaction validation remains pending.

The controller now serves an authoritative `mach.local` DNS zone on loopback when `dns.enabled` is set. `machctl dns enable|disable|status [--json]` manages that policy, and the controller rolls the persisted setting back if the listener cannot start. Running VMs resolve as `NAME.mach.local` to their live IPv4 address. `machctl dns enable` also installs `/etc/resolver/mach.local` for that address and `dns disable` removes a Mach-shaped file, through `/usr/bin/sudo` when stdin is a terminal and otherwise by printing the exact commands; foreign resolver files are reported and left unchanged, and `dns status` reports the resolver state. A Rust-written file for the same port counts as configured. `just test-go-resolver-live` passed on 2026-12-04 in an interactive terminal with the user's sudo: against a private controller on `127.0.0.1:38120`, `dns enable` wrote the resolver, `dns status` reported it configured and reachable, macOS (`dscacheutil`) resolved a running Debian VM's `NAME.mach.local` to its live IPv4, and `dns disable` removed the file. The script refuses to run without a terminal or over an existing resolver file. The Rust release binds the same default address, `127.0.0.1:5354`, so live Go runs must set `MACH_DNS_ADDRESS` to a task-owned port while the Rust daemon is installed.

While the managed Docker compatibility relay runs, the controller polls it each second, binds every Docker-published TCP port on `127.0.0.1`, and relays connections to the same port on guest loopback through the agent proxy stream. It also serves a loopback HTTP proxy at `MACH_PROXY_ADDRESS` (default `127.0.0.1:28080`) that routes only `*.mach.local` Host headers, by container name, Compose `service.project` or `project-service`, or image repository, to the container's first published port; a lone container answers any `*.mach.local` name. Listeners are dropped after three consecutive failed polls, bind outcomes are reported once per change as `portforward.*` events, and a busy port or proxy address is reported rather than fatal. Coverage is deterministic only. The Rust daemon binds `0.0.0.0:28080` and the same `127.0.0.1` published ports, so live Go runs must set `MACH_PROXY_ADDRESS` to a task-owned port and use containers publishing task-owned ports while it is installed.

Forwarding and the proxy passed live on Apple Silicon on 2026-12-04 against a copy of the stopped Rust `mach-system` imported into private Go state (proxy `127.0.0.1:38101`, published ports 38102 and 38103, DNS `127.0.0.1:38104`). `tests/test_go_portfwd_live.sh` is an assertion-only script for a private controller whose copied Docker engine is already running. It passed on the first start, after `machctl docker restart`, after graceful controller replacement, and after private-controller `SIGKILL` recovery. Each pass covered host-port and `*.mach.local` proxy delivery for two containers, 404s for `evil.com`, `localhost`, and unknown names, port release after container removal while the other port kept serving, a 5 MiB body checksum, and a `portforward.bound` event. The source descriptor, disk, and EFI hashes were unchanged, and the post-run host snapshot matched the baseline except for a Rust menu that the baseline's own Rust `machctl` call had started; that process was stopped. Immediately after a `SIGKILL`, the first `machctl docker start` failed with `a worker still holds the VM disk lease` while the orphaned worker was still shutting the VM down; a retry seconds later succeeded. Worker start now waits up to a minute, within the request deadline, for that lease; clone and delete still fail fast. The wait has deterministic coverage only and has not been rerun live. The Rust daemon still owns `28080` and `5354` while installed.

Progress on 2026-12-05. The Rust implementation is gone from the tree (`v0.15.0` stays tagged as the reference); `just build|check|test|install|package|release` now drive the Go product, and `just install` stages into `~/.local` without touching Homebrew. Live on Apple Silicon:

- `just test-go-package-install`: the rendered Go formula, installed keg-only from a throwaway local tap beside the Rust cask, passed signature, entitlement, layout, man page, completion, `brew test`, and controller-smoke checks; the Rust cask was unchanged.
- `tests/test_go_lease_recovery_live.sh`: three controller `SIGKILL` cycles, each overlapping a still-running orphaned worker, restarted the same VM with exactly one worker.
- `tests/test_cli_primitives.sh` (rewritten for the Go contract): help/version/usage exit codes, portal pass-through, exact guest exit codes, upload/download with portal-user ownership, auto-start, restart persistence, clone, and the new `machctl vm rename`.
- `just test-live` (Debian, Ubuntu, clone, crash recovery, disposable VMs) passed with the day's runtime changes, which also added guest console capture (`machctl vm logs NAME --console`).
- `just test-go-apple-container-live`: `machctl container dns enable` set Apple's `[dns] domain`, created `container.mach.local` through sudo and restarted the service. `NAME.container.mach.local` resolved through the system resolver, and the suite restored `config.toml` and the domain list. The opt-in cluster path was not run.
- Rust cutover rehearsal on an APFS clone of the real `~/.mach` (Rust v0.15.0 state: `debian`, `ubuntu`, `mach-system`): a Go controller lists the Rust inventory but refuses to run Rust disks in place, as designed. Into a fresh Go root, `machctl vm import` (with a `.mach-meta` sidecar written from the Rust `machine.yaml`) imported `debian`, which booted in 27 s with its data and `/Users` share; Go adds a host-matching guest user (uid 501) beside the untouched Rust-era homes. `machctl docker import` of the stopped `mach-system`, `docker enable` and `docker start` brought up Docker 26.1.4 with all 12 images and 15 containers, a new container ran, `machctl docker logs` returned the dockerd journal (bad `--lines` exits 2), and K3s was reachable. Rehearsal hazards found and fixed or queued: Rust `config.yaml` absolute paths made a copied root reach the original machines (fixed: paths outside the state root are refused), and import wrote disks fully allocated (sparse/clone copy in progress). `docker enable` also rewrites the host `mach` Docker context, so rehearsals must set a private `DOCKER_CONFIG`.

- First-boot hang, characterized with `just test-go-concurrent-boot-live`: 4 concurrent fresh boots never hung; 8 concurrent hung 4–6 of 8 per round at 1 GiB and 512 MiB, so the trigger is the number of simultaneous boots, not memory. A hung guest's single vCPU sits in Hypervisor `wait_for_interrupt` with near-zero CPU and recovers on the next boot, so the fault is below Mach. Mitigated: the controller admits at most 3 simultaneous boots (`boot_concurrency`, `MACH_BOOT_CONCURRENCY`, 1–16) and retries once a first boot whose agent never came up (worker exit 75). The first live run found that the gate leaked the worker-registry lock on every successful start (fixed, with a regression test), and that `vm start`/`vm restart` used the 5 s request deadline while queued (now 5 min). The gated suite then passed 8 concurrent × 2 rounds with no hangs, and after the deadline fix another round with no hangs and no failed `vm start`.
- Root cause of the first-boot hang (2026-12-05): disks were attached with `VZDiskImageCachingModeAutomatic` (the plain `initWithURL:readOnly:error:`), which can serve stale reads of a sparse image. A fresh managed disk is an APFS clone of a just-written cache image extended with truncate, so new Debian 12 VMs hung with an empty console and no agent (4 of 5 trials), or booted with ext4 checksum errors and kernel oopses. A disk cloned from an older cache, a fresh plain copy, and every host-side read of the fresh clone were fine. F_FULLFSYNC did not help. Root and seed disks now use explicit `cached` caching with full synchronization (`internal/worker/disk.go`, as UTM, apple/container and Lima do). With the fix: fresh-clone boots 3 of 3, Debian isolated and full `just test-go-live`, Ubuntu `just test-go-live`, and `just test-go-concurrent-boot-live` with the gate opened (`MACH_BOOT_CONCURRENCY=16`, 8 concurrent × 2 rounds, 150 s deadline) with 0 of 16 hung. The boot gate and retry remain as defense in depth. VMs started by the installed v0.16.0 binary are still exposed until it is replaced.
- `just test-go-export-import-live` passed after a fix: the portal's implicit host working directory under `/Users` is now optional (`working_directory_optional`), so isolated and imported guests fall back to the home directory; an explicit `-C` still fails when absent.
- Rust cutover on this Mac (2026-12-05): the Rust daemon and menu were stopped, `brew uninstall --cask mach` ran without zap (its uninstall hook, Rust `machctl uninstall --keep-data`, removed `cache/`, `logs/`, `run/`, and the `mach` Docker and kube contexts), and `~/.mach` was moved to `~/.mach-rust-0.15`. The Go controller and menu were registered with `machctl system install` from `~/.local`. `debian` was imported from an APFS clone with a sidecar and booted with `/Users` sharing in about 20 s; `mach-system` was imported and Docker 26.1.4 came up with its 10 images and 15 containers; the `mach` Docker context is current again; the `mach` kube context was rebuilt from the guest's `k3s.yaml` (port 26443) and the 48-day K3s node is Ready. The Rust `ubuntu` machine had metadata but no disk (none in any snapshot), so a fresh `ubuntu` (Ubuntu 24.04) was created with the same 2 CPU / 2 GiB / 20 GiB shape. DNS was not enabled under Rust and stays disabled (`machctl dns enable` needs sudo).
- Menu: the Go menu worker runs under launchd in the user's own account and its `Mach` item appears and opens in the menu bar. Its first launch after `system install` exits 5 when the controller is not ready yet and launchd restarts it. Screen capture tools cannot see the menu contents of a bundle-less process, so the item list was not visually inspected.
- Boot time and late IP (2026-12-06). The NoCloud network-config marked the NIC `optional: true`, so `systemd-networkd-wait-online` never succeeded and timed out after 120 s, holding back `network-online.target`, dockerd, K3s and cloud-init's final stage on every boot; `machctl docker start` took 2:36. The NIC is now required for online (`agentNetworkConfig`); repaired in place, the installed `mach-system` starts Docker in 36 s. The guest agent was base64-embedded in user-data, which cloud-init re-parses on every boot (about 15 s); it now ships as a `mach-agent` file on the seed ISO that provisioning installs. A fresh Debian guest reaches userspace in 4.6 s. Because the agent can be ready before the DHCP lease, the controller now polls a ready guest for its address for up to a minute and probes on demand when inspect or list sees a running VM with no address; this fixes the empty `ip_address` seen in `test-cli` and `test-go-live`. Passed: `just check`, `just test`, Debian and Ubuntu `just test-go-live`, and `just test-cli` three times. Not yet released or installed. Separately, `mach-system` had lost nine systemd unit files to the earlier disk corruption; `apt-get install --reinstall systemd` in the guest restored them.
- Stale seeds (2026-12-06). Seeds were built once at create time, so VMs created before a seed fix kept the old one: the installed `debian` still re-parsed a 14 MB user-data on every boot (47 s). Managed worker start now compares a `mach-seed-stamp` (seed format plus bundled-agent hash) and, when it differs, rebuilds `cidata.iso` with the current user-data and agent while keeping the seed's own network-config verbatim (`refreshAgentSeed`; a failure is reported as `worker.seed_refresh_failed` and the old seed still boots). This also delivers agent updates to existing VMs. Live: a VM created by v0.17.0 (20 MB user-data) was started by the new controller; the seed was rebuilt once (5.9 KB user-data), the guest installed the new agent, and the next boot finished in 4.5 s. On that one transition boot cloud-init still parsed its cached old user-data (13.5 s), and the agent upgrade restarted the agent 12 s in, ending a command that was already running. A VM created before the netplan fix also keeps `optional: true` until it is edited in the guest.

Open:

- vmnet: retired on 2026-12-06. It needs the restricted `com.apple.vm.networking` entitlement (an Apple Developer Program identity and Apple's approval); an ad-hoc binary claiming it is killed at launch. `machctl vm create --vmnet*` and `CreateMachine` now reject it with that reason, help and completions no longer offer it, and the live suite refuses `MACH_VMNET_*`. NAT is the networking. The internal vmnet code remains, unused.
- Performance (2026-12-06): the controller now keeps one identity-verified guest connection per worker generation, so warm `mach true` fell from 54.2 ms to about 11 ms median (p95 under 14 ms) on a Debian 2 CPU/2 GiB fixture, and Docker requests reuse it (`docker ps` 31 ms through the relay; `docker run --rm alpine true` is guest-bound at about 590 ms vs 570 ms natively). Controller RSS settles after 200 back-to-back execs; idle CPU is unchanged within measurement noise (0.7-0.9 %). Transfers: when stdin (upload) or stdout (download) is a regular file, `machctl vm upload/download` passes the open descriptor to the controller over the same-user socket `run/machd-fd.sock` and sends only a token in `TransferStart.host_fd_token`; the controller copies between that file and the guest, so the CLI-to-controller byte hop is gone. Pipes and older controllers keep the streaming path. Same Debian 2 CPU/2 GiB fixture, 256 MiB and 2 GiB, two runs each: upload 340-400 MiB/s (streaming 250-285), download 450-495 MiB/s (streaming 280-317), checksums identical; append (`>>`) and nonzero input offsets are honored. VirtioFS on the same Debian 2 CPU/2 GiB fixture (`/Users` mounted `virtiofs rw,relatime`, three runs): 256 MiB fsync write 1.4-1.9 GiB/s, cold read 2.5-3.2 GiB/s; 2000 empty-file creates about 540 ms and deletes about 230 ms (guest disk: 18 ms and 8 ms), so per-file metadata round trips (about 0.27 ms per create) are the remaining gap. This is not compared to OrbStack (different fixture size and method), and Virtualization.framework exposes no VirtioFS cache or DAX tuning. Remaining floors: about 8 ms CLI process start, and a cold first guest connection of about 36 ms.
- CLI (2026-12-06): `machctl` reports facts instead of prose: tables with headers for lists, aligned `key: value` blocks for objects (paths, sockets, contexts, versions, counts, IPs, human sizes), doctor rows with a closed result set and `next:` remediation, one-line errors with the next command, grouped help under 80 columns, and documented exit codes. `--json` is unchanged.
- Fresh install (2026-12-06): `machctl docker enable` with no imported infrastructure now provisions `mach-system` (pinned Docker 26.1.4 with SHA-256 check, K3s v1.36.5+k3s1, separate image stores) and records a `mach-engine-provisioned` marker that `selectLegacyDockerMachine` accepts alongside import provenance; a failed provision leaves the VM for an idempotent retry. Docker enable/start also write the `mach` kube context; `machctl k8s kubeconfig` prints one. `just test-go-fresh-engine-live` passed (enable 64-68 s, Docker run and published port, K3s node Ready through the product-written context, separate stores, stop/start).
- Upgrade (2026-12-06): `just test-go-upgrade-live` upgraded a private controller from v0.18.0 to the tree with a running VM: state, a guest token, restart and a 64 MiB transfer survived. The VM reboots during the upgrade because a SIGTERM'd controller stops its workers; users should expect running VMs to restart when Mach is upgraded.
- Gates re-measured (2026-12-06): idle controller 14.5 MiB with no VMs and 36 MiB after 200 execs plus 30 s idle (gate 50 MiB: pass), 0.0 % CPU. Upload stays below the 95 % of Rust gate (about 300-400 MiB/s vs 449); a guest receive/write pipeline gave no gain and was reverted. Download meets it.
- Menu: item list factored into `internal/menu.Items` and pinned by tests; the worker now stops on SIGTERM. CI (`.github/workflows/ci.yml`) runs vet, build, unit tests, gofmt, buf lint and generated-code drift on push; live suites stay local. `docs/CLI_CONTRACT.md` defines the v1.0 CLI/JSON stability promise.
- Release: v0.18.0 (cached disk attachment, required-online NIC, seed-file agent, late guest IP, stale seed refresh, connection reuse, factual CLI, vmnet retired) is the first Go release published to GitHub. v0.16.0 and v0.17.0 were tagged locally only and are pushed as tags without releases.
- Nix: the flake package signs `machd` with the virtualization entitlements (sigtool, verified with `codesign`) in the `.mach-real` libexec layout and passes its version install check; `overlays.default` and `darwinModules.default` (`programs.mach`) are exported. A throwaway nix-darwin system built with the module produced controller and menu plists matching `machctl system install`, the state-dir activation step, and the `MACH_HOME` export. The Nix-built `machd` booted an ephemeral Debian VM (`machctl vm run --rm debian -- uname -m` → `aarch64`, 50 s) under a private state root. Switched into the live nix-darwin system on 2026-12-06 (generation 100, `programs.mach.enable` with the menu): launchd runs the controller and menu from the store `mach-0.17.0`, the `~/.local` copy was removed, and `debian`, Docker 26.1.4 (10 images, 15 containers) and the K3s node came back on it. The module now has typed `dns`/`proxy` listen addresses and nullable `settings` for the `machctl config` keys. The slow `machctl docker start` (about 2.5 min) is fixed in source on 2026-12-06 (see the boot-time entry above); the installed system still runs the older seed until it is rebuilt from a newer revision.

### Parallel execution

The coordinator should delegate up to three non-overlapping workstreams in separate Git worktrees. Give each agent the same integration commit, its owned paths and interfaces, and the checks it must run. Agents return a commit, test results, and any platform assumptions or unresolved integration points.

| Owner | Workstream | Integration boundary |
| --- | --- | --- |
| Agent 1 | Native VM workers, vmnet, and SSH bootstrap for cloned legacy guests | Worker and guest packages. Agree on endpoint and identity contracts with the coordinator. |
| Agent 2 | Apple container DNS and legacy Docker/K3s lifecycle, context handoff, and preservation tests | Apple container and engine-specific code and fixtures. Use the agreed VM and relay contracts. |
| Agent 3 | AppKit menu worker and CLI acceptance gaps | Menu and CLI code. Use the controller API for VM and engine state. |
| Coordinator | Shared protobuf and generated bindings, controller integration, import boundaries, and benchmarks | Assign shared files before work starts. Integrate interface changes first and publish the updated commit for dependent agents. |

Agents can run focused tests and cross-builds in their own worktrees. The coordinator owns signed installs, live suites, final state/import integration, version synchronization, release, and push operations. Keep phase commits separate. Feed Mac failures back to the owning agent while other agents continue work that does not depend on the failure.

### First signed run on macOS

Run one command from a dedicated checkout at the commit under test:

```sh
just test-go-live-isolated
```

Use a standard macOS account. To run the recipe through Codex, launch `just agent-codex host` from macOS Terminal in the dedicated checkout. The default `just agent-codex` launches the clone-mode sandbox. The test recipe builds and ad-hoc signs binaries in a fresh private directory under `/tmp`, points those binaries at their own `MACH_HOME`, and runs Debian and Ubuntu as isolated fixtures. It disables Rosetta and skips configured vmnet forwarding checks. This first run can download the cloud images into its private cache. It verifies guest identity, command execution, file transfer, persistence, and crash recovery. The intentional crash targets only the controller started by the script. The script removes its temporary directory after success and prints its location for diagnosis after failure.

For this first pass, the coordinator's host scope is that one recipe, inspection of its checkout and scratch logs, and diagnosis of its own processes. Keep the installed Rust binaries, default `~/.mach`, host services, launchd jobs, Docker/K3s contexts, and resolver settings outside that scope. The recipe needs no `sudo` or `just install`. Review the command and exit status after the run. Run full host sharing, vmnet, engine, and optional import checks as separately scoped passes using the fixtures below. Keep the Rust release in place until all acceptance gates pass.

## Staged controller and optional import checkpoint

The installed Rust release still owns its VM lifecycle and CLI entry points. The Go controller can be exercised in a separate state directory with a foreground `machd`, or through the staged per-user launchd management commands after isolated validation, with the same Go binary invoked as `machctl`. Build `./cmd/mach`, keep the adjacent Linux `mach-agent`, create the invocation symlinks in a scratch directory, and set `MACH_HOME` to copied metadata or the synthetic fixture layout described in the baseline procedure.

The staged `system status`, `vm ls [--system]`, and `vm inspect [MACHINE]` commands accept `--json`. The controller checks same-user credentials on the local socket and requires unary deadlines. Its machine API exposes static metadata. Runtime state is unknown until the worker reconciliation path exists. The controller retains up to 128 startup, metadata migration, and engine confirmation events in memory. The cursor is local to that process. `machctl system logs` prints a snapshot of retained events. Add `--follow` to stream new events and `--json` for one JSON object per event. Reconnect using the last received sequence, or reconnect with sequence zero to replay the retained window.

Complete the Rust performance baselines on the dedicated Mac before cutover work. The staged controller currently includes experimental `machctl system migrate` and rollback commands; treat them as optional offline tooling against copied metadata, not as production startup or release gates. Never run Rust and Go against the same state root.

Migration writes schema 2 to `config.yaml` and retains a private timestamped copy of the source configuration. A legacy JSON source remains in place. Rollback requires matching configuration and backup digests, restores the original YAML bytes and mode or removes the generated YAML, and retains the backup. Destructive Go-only disk operations must durably create `migration-rollback-blocked` in the state root before changing a disk. Rollback refuses to proceed while that marker exists.

The native worker phase is active. The staged Go `machctl system doctor [--json]` launches a short-lived subprocess that loads the Objective-C runtime and Virtualization.framework, checks host support, and reports CPU and memory limits. The worker can also build and validate an EFI configuration using an aligned raw disk attached read-only and one Virtio socket device. On the dedicated Mac, build the staged binary with `go build -trimpath -o /path/to/scratch/machd ./cmd/mach`, sign it with `codesign --force --entitlements entitlements.plist --sign - /path/to/scratch/machd`, and run `/path/to/scratch/machd worker-validate /path/to/copied/disk.raw 2 2048`. Verify the copied disk hash before and after the command. Run the same signed binary with `worker-boot` in place of `worker-validate` to exercise Virtualization.framework start and forced stop callbacks. This smoke test measures the hypervisor lifecycle and uses a read-only disk attachment. Linux userspace readiness and graceful shutdown require the guest agent and a writable fixture. The staged `worker-network-check DISK CPUS MEMORY_MIB PRIVATE_IPV4_SUBNET RESERVED_GUEST_IP` configures a macOS 26 host-only vmnet attachment with a DHCP reservation. Use a test-owned, unused private /24 and sign with `entitlements-vmnet.plist` plus a real identity authorized for `com.apple.vm.networking`; ad-hoc signing cannot validate this restricted entitlement. Production controller ownership and default NAT networking have passed the Debian live slice; signed vmnet validation and packaging remain active rewrite gates. Run `just test-go-migration STOPPED_RUST_MACHINE_DIRECTORY` only when validating the optional copied-state import tooling.

## Staged guest agent

Build the static Linux arm64 agent with `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o mach-agent ./cmd/mach-agent`. In a test guest, invoke it with `--machine-id ID --user USER`. It listens on Virtio socket port 10240 and accepts the host CID. Health and command streams, including PTY resize and named signals, can be exercised locally through the gRPC integration tests. The staged `mach` portal now sends the selected user, working directory, environment, stdin, terminal size, and signals over the control API. It returns the command's exact exit status. A signed worker can exercise the Virtio health path with `machd worker-agent-check DISK CPUS MEMORY_MIB EXPECTED_MACHINE_ID` using a fixture that boots with its raw disk attached read-only and has the agent configured at port 10240. With `worker-agent-serve` in place of `worker-agent-check`, the signed worker keeps the fixture running and exposes its guest stream on a same-user Unix socket keyed by the fixture UUID. Run the staged controller and portal with the same isolated `MACH_HOME` and the matching descriptor. The controller verifies the guest identity before relaying commands. On macOS, an explicitly opted-in `machd --fixture-workers` with a separate `MACH_HOME` can start copied read-only fixtures through `machctl vm start` or the first `mach` command and stop controller-owned processes through `machctl vm stop`. It verifies readiness through the guest agent and records worker logs and lifecycle events. The staged `machctl system install` and `system uninstall` commands register or remove per-user, socket-activated controller and menu jobs on Apple Silicon macOS. The controller job uses a distinct label and a mode-0600 control socket. `machctl system stop` unloads both jobs and keeps their registration files. `machctl system start` loads them and waits for the status RPC, and `machctl system restart` unloads and reloads them before checking readiness. The complete launchd lifecycle has passed with a private state root and a new controller start timestamp after restart. Persistent fixture workers hold a per-VM runtime lease while they are alive. A replacement controller cannot start another worker or delete the VM until the lease is released. Debian production worker startup, controller crash recovery, and legacy SSH bootstrap have passed live; isolated-account GUI interaction remains pending. Use `machctl vm upload MACHINE ABSOLUTE_GUEST_PATH < LOCAL_FILE` for atomic guest uploads and `machctl vm download MACHINE ABSOLUTE_GUEST_PATH > LOCAL_FILE` for regular-file downloads. Transfers run with the guest agent’s privileges. The guest agent also supports Unix or loopback TCP socket relay. The Nix package builds the static Linux arm64 agent alongside the host binary. On controlled stop, a worker with a verified agent asks the guest init system to shut down, waits for VZ to report the VM stopped, and logs any forced-stop fallback. Live shutdown and transport validation remain.

### Newly created Go fixtures

Run `just test-go-live` on Apple Silicon macOS 26+ to check Debian and Ubuntu first boot, guest identity, default NAT DHCP, VirtioFS mount and isolation, exit-code propagation, binary file transfer, disk persistence across restarts, controller crash recovery, and disposable disk cleanup. The crash check kills only the test-owned controller, then checks for a new guest kernel boot ID and the original file contents. The suite signs a staged binary in a private scratch directory and prints the path to retained state and logs if it fails. The Debian-only nonisolated slice has passed with a global guest IPv4 address and default route. The nonisolated Ubuntu slice (`MACH_GO_DISTROS=ubuntu just test-go-live`) passed on 2026-12-04 with the disposable Debian checks, using private state and a task-owned DNS port.

On Apple Silicon macOS, build the staged host binary and static Linux arm64 agent into the same scratch directory as `machd` and `mach-agent`. Sign `machd` using the worker instructions above and create `machctl` and `mach` symlinks beside it. Start `machd --fixture-workers` with a fresh, short `MACH_HOME` path. Leave the Rust state root and installed binaries out of this run.

From a second terminal with the same `MACH_HOME`, run `machctl vm create debian --name go-first-boot`, then `mach -m go-first-boot -C /home/"$(id -un)" id -un`. Expect the host username on stdout. Compare guest `id -u` and `id -g` with the host IDs. Write a guest file, run `machctl vm restart go-first-boot`, and verify the file is still present once the agent is ready. Run `machctl vm logs go-first-boot` to read the latest worker log, then stop and remove the test VM. The `--json` option emits one JSON object per chunk with base64-encoded log bytes. Repeat for Ubuntu with a distinct fixture name.

For the VirtioFS check, create a disposable host directory under `/Users` with a world-readable test file. From that directory, run `mach -m go-first-boot pwd` and `mach -m go-first-boot cat TEST_FILE` to check working-directory mapping and contents. Use a task-owned file for write verification. Create a separate VM with `--isolated` and verify `mach -m ISOLATED_VM -C /home/"$(id -un)" mountpoint -q /Users` exits nonzero. Remove the task-owned host directory after stopping both fixtures.

For an automatically acquired image, the opted-in controller creates a NoCloud seed containing the agent, a default guest account matching the controller user’s name, UID and GID, and a systemd service bound to the machine ID. The worker can write only the new fixture disk and keeps the seed read-only. New non-isolated fixtures mount the host’s writable `/Users` via VirtioFS before starting the agent and receive a default Virtualization.framework NAT attachment. The controller derives a stable locally administered MAC from the machine identity and cloud-init requests DHCP using that MAC; clones receive a new identity and MAC. Isolated fixtures receive neither host sharing nor a network device. The optional `--vmnet PRIVATE_SUBNET RESERVED_GUEST_IP` on `machctl vm create` replaces default NAT with a host-only vmnet network. Use a dedicated unused private /24. The worker derives a stable locally administered MAC from the machine ID, reserves the requested IP, and the NoCloud seed requests DHCP using that MAC. Signed testing requires a host and worker signing identity accepted by vmnet. Use `machctl vm inspect --json` to read one configured reservation or `machctl network status --json` to list all fixture reservations and worker states and verify that `ip -4 addr` in the guest shows the reserved address and probe it from the host, then repeat after restart. Add `--vmnet-shared` alongside `--vmnet` to opt in to NAT and verify guest DNS and outbound connectivity in addition to the reservation. Existing reservations default to host-only mode. Repeat `--vmnet-forward HOST_PORT:GUEST_PORT/tcp` or `--vmnet-forward HOST_PORT:GUEST_PORT/udp` to configure native forwarding on a shared-mode fixture. vmnet receives an outside port and has no bind-address option for these rules. On the dedicated Mac, set `MACH_VMNET_SUBNET`, `MACH_VMNET_GUEST_IP`, `MACH_VMNET_TCP_PORT`, and `MACH_VMNET_UDP_PORT` to a test-owned subnet, reserved address, and unused outside ports before running `just test-go-live`. The optional network subtest binds task-owned TCP and UDP responders on the reserved guest address and exchanges a unique token directly and through both outside ports before and after restart. Set `MACH_VMNET_PROBE_HOST` if the intended outside address differs from the default `127.0.0.1`. Live native forwarding validation remains pending. The explicit `--image` path still uses prepared fixtures and their existing configuration.

### Rosetta in Go guests

New managed cloud fixtures and cloud-backed disposable VMs can attach an existing Rosetta installation through the read-only VirtioFS tag `rosetta`. Cloud-init installs a guest startup script that mounts the runtime and registers its x86-64 ELF interpreter with `binfmt_misc`. ARM64 boot remains available when Rosetta is absent. The existing `rosetta: false` setting skips the share on the next boot. Change it with `machctl config set rosetta false`.

On a test Mac with Rosetta installed, build a static Linux amd64 test executable with `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /path/to/scratch/amd64-agent ./cmd/mach-agent`. Stream it into a fresh fixture through the portal and run `amd64-agent --version` to check x86-64 execution. Repeat after restart, then verify first boot on a host without Rosetta.

The Debian Rosetta gate passed on Apple Silicon on 2026-12-04. The private live harness built and uploaded a static Linux amd64 `mach-agent`, executed it through the transparent portal before and after guest restart, and then completed controller crash recovery, cloning, and disposable-VM cleanup. The resolver snapshot, installed Rust services and stopped engine state, and real Docker/Kubernetes contexts remained unchanged.

## Staged Apple container integration

The dependency lock records the signed Apple container 1.7.1 installer. `machctl container setup --verify-only` checks the package size, SHA256, leaf installer identity, and macOS trust policy. Setup accepts `--package PATH` to use an existing copy of that exact package. Invoking setup without `--verify-only` calls the macOS installer after verification and requests authorization through the terminal.

The staged controller delegates container start, stop, and status to the documented Apple CLI. `machctl container doctor --json` includes cluster IDs and states when the service is running and diagnoses a missing `container.mach.local` Apple-container DNS domain through the documented read-only JSON command. Keep using Apple `container` and `kubectl` for workload operations. DNS configuration, exact-name reachability, and signed runtime validation are still pending.

## Staged legacy engine compatibility

The controller lists legacy Docker and K3s only when matching infrastructure metadata exists. The original Rust state remains outside Go ownership and must not be modified in place. To stage Docker compatibility, stop the Rust-owned infrastructure first and run `machctl docker import ABSOLUTE_STOPPED_MACHINE_DIRECTORY` against a copied source directory. Import rejects active, symlinked, overlapping, ambiguous, or unprotected sources; copies the disk and optional EFI state into the isolated Go state root; verifies source and destination disk digests; assigns a new managed identity and seed; and records private provenance containing the canonical source path and descriptor/disk digests. The source descriptor, disk, and EFI state are never changed. Import alone does not opt in to or start Docker and does not modify the host Docker context.

After an import, `machctl docker enable|disable|start|stop|restart` controls only infrastructure with matching import provenance and an explicit Go-owned policy. The managed relay binds `$MACH_HOME/run/docker.sock` with mode 0600, validates the client UID, and forwards to the guest Docker socket over Virtio. For imported `mach-system`, the same lifecycle binds only the configured host K3s loopback port and relays it to guest `127.0.0.1:6443`; this preserves the existing kubectl transport but does not prove cluster health. The CLI creates or updates only a Docker context named `mach` carrying Mach's exact ownership marker; a foreign context with that name is preserved. Disable and stop preserve the imported VM, Docker disks, and K3s state. These ownership, policy, lifecycle, relay, and context rules are unit-tested.

The staged `machctl docker status [--json]` reports opt-in policy and probes the Mach-owned relay with Docker's read-only ping. `machctl k8s status [--json]` checks the configured K3s loopback port and reports TCP reachability. Use `kubectl --context mach` to verify the cluster itself. Do not treat successful import, unit tests, or status output as proof that Docker workloads are ready.

The Debian copied-state engine gate passed on Apple Silicon on 2026-12-04. A stopped Rust `mach-system` copy imported without changing its descriptor, 20 GiB disk, or EFI hashes. The Go-owned copy preserved Docker 26.1.4, all ten baseline image IDs, existing stopped containers, Compose execution, and the 46-day K3s cluster with its Ready node and system workloads. Docker restart, graceful controller replacement, and controller `SIGKILL` recovery restored both Docker and K3s. A follow-up data-bearing run preserved the exact contents of a non-empty Docker named volume and an existing bound K3s local-path PVC; both remained readable after Go import and Docker restart, and were reverified on the restored Rust engine before the exact fixtures were deleted. The task used private Go state, Docker configuration, and kubeconfig; the installed Rust source remained byte-for-byte unchanged while stopped, and its stopped/disabled state and real CLI contexts were restored. The live runs found and fixed Rust enum-state normalization, protected-engine retry routing, repeated-boot agent provisioning, and the controller/worker shutdown deadline. The installed Rust release remains the fallback until the remaining release gates pass; the Go compatibility path is not yet production-ready.

## Staged ephemeral disks

On the dedicated Mac, run the signed `machd worker-ephemeral-check SOURCE_RAW CPUS MEMORY_MIB SCRATCH_DIRECTORY` against a copied EFI fixture. The scratch directory must be on the same APFS volume. The worker uses `clonefile`, verifies a distinct disk, boots with only that clone writable, and removes its temporary directory on exit. This command exercises VM startup and teardown. With an opted-in controller, `machctl vm run --rm DISTRO -- COMMAND` looks up `$MACH_HOME/templates/DISTRO/disk.raw` and `template.json`. Use a test-owned base image with the guest agent enabled. The template specifies its agent identity and resources, for example `{"machine_id":"fixture-alpine","cpus":2,"memory_mib":2048}`. The controller gives each request its own socket and APFS clone, forwards the command after verifying the guest identity, and waits for worker teardown before returning. Controller-owned workers inherit a one-way liveness pipe; controller death cancels the worker VM context so the disposable clone is removed. Each new scratch directory has a lease inherited by the worker. On startup, the fixture controller reclaims leased scratch only after the lock is free and the guest socket is absent or stale. Older scratch directories without a lease can be reclaimed only when empty. When there is no prepared Debian or Ubuntu template, the opted-in controller uses the cache of official arm64 cloud images and generates a per-run cloud-init seed with a unique agent identity. These disposable guests have no network or host directory sharing. If the worker is still shutting down when recovery runs, its scratch directory remains eligible for recovery at the next controller start.

VM creation inherits configured CPU, memory, and disk defaults and accepts the legacy memory and disk keys. Explicit dimensions take precedence. The staged `machctl config list|get|set` commands manage `default_cpus`, `default_memory_mib`, and `default_disk_gib` through the controller. Managed persistent Go VMs retain `efi_vars.bin` alongside their writable disk. Workers validating prepared fixtures copy any existing EFI store to a private temporary directory. Disposable VM workers use their own temporary EFI store.

## Acceptance tests

- Golden tests for CLI parsing/output/exit codes, JSON output, completion, and old YAML fixtures.
- Buf lint and breaking-change checks; gRPC malformed-input, deadline, peer-identity, and reconnect tests.
- Controller restart, concurrent lifecycle, stale PID, worker crash, and event-resume tests.
- Native ownership, block callback, delegate, thread, VZ startup, vmnet, and graceful-stop tests.
- Live VM tests for create/start/exec/TTY/signals/files/VirtioFS/Rosetta/network/clone/ephemeral cleanup.
- Offline asset/disk import tests that never mutate their sources; retain copied-metadata migration tests only for the optional legacy tool.
- Apple container run/build/volume/port/Rosetta and cluster tests against the pinned release.
- Docker API/Compose and volume-persistence tests when compatibility mode is enabled.
- Existing K3s preservation tests with no destructive automatic conversion.
- Signed live and performance suites on dedicated macOS 26 Apple Silicon hardware.

Do not remove Rust or declare the port complete based only on compilation, unit tests, or source inspection.
