# Rust 0.15 to Go 0.16 CLI parity

This audit compares the Rust command definitions from the `v0.15.0` tag and
the installed Rust 0.15.0 `/opt/homebrew/bin/machctl --help` with the Go
command metadata, controller API, and manpages. The Go interface follows
`docs/GO_PORT_PLAN.md`; it does not preserve Rust command placement or obsolete
host integrations.

The installed help and all nested help pages were readable in the Codex
sandbox. Process inspection was blocked (`ps: operation not permitted`), so the
absence of a help-triggered Rust menu worker could not be verified. The Rust
help path exits before its menu-worker startup code.

Status meanings: **complete** is the same public capability, **redesigned** is
the retained capability under the Go contract, **internal** is no longer a
public command, **external** is delegated to a standard workload tool, and
**retired** is deliberately outside the Go product interface.

| Rust 0.15 command | Go 0.16 equivalent / status | Note |
| --- | --- | --- |
| `create` | `machctl vm create` — redesigned | Managed arm64 cloud VMs; omitted names still derive from the distro. |
| `list`, `ls` | `machctl vm ls [--system]` — complete | Protected infrastructure remains hidden by default. |
| `clone` | `machctl vm clone SOURCE NEW_NAME` — complete | Controller-owned stopped-VM APFS copy with a new identity. |
| `rename` | `machctl vm rename OLD NEW` — complete | Renames a stopped VM and updates the default pointer. |
| `export` | `machctl vm export MACHINE ABSOLUTE_RAW_DISK` — complete | Offline copy with digest verification and a schema-1 `.mach-meta` sidecar; existing destinations are preserved. |
| `import` | `machctl vm import ABSOLUTE_RAW_DISK NAME` — complete | Copy-only import with a new identity and agent seed; optional export metadata restores resources. This is distinct from `docker import`. |
| `start` | `machctl vm start [MACHINE]` — complete | The transparent `mach` portal also starts its selected VM as an implementation detail. |
| `stop` | `machctl vm stop [MACHINE]` — redesigned | One VM/default at a time; protected infrastructure is engine-owned. |
| `restart` | `machctl vm restart [MACHINE]` — complete | Controller serializes stop and start. |
| `default` | `machctl vm default [MACHINE]` — complete | Reads or sets the default; deleting the default clears it. |
| `delete` | `machctl vm rm MACHINE [--force]` — redesigned | Protected infrastructure cannot be deleted through the VM API. |
| `shell` | bare `mach [-m MACHINE]` — redesigned | The portal, not `machctl`, owns guest shells. |
| `run` | `mach [portal flags] COMMAND...` — redesigned | Exact guest argv and exit status; lifecycle-looking words are not intercepted. |
| `ssh` | transparent `mach` portal — redesigned | Direct public SSH details and `~/.ssh/config` mutation are retired; dedicated SSH is recovery/bootstrap-only. |
| `logs` | `machctl vm logs [MACHINE] [--console] [--previous\|--follow]` — complete | Adds bounded guest serial-console logs to worker logs. |
| `push` | `machctl vm upload MACHINE ABSOLUTE_GUEST_PATH` — partial | Atomic regular-file stream from stdin; recursive host-path copy is not retained. |
| `pull` | `machctl vm download MACHINE ABSOLUTE_GUEST_PATH` — partial | Regular-file stream to stdout; recursive host-path copy is not retained. |
| `doctor` | `machctl system doctor` — redesigned | Host/controller diagnostics; Apple-container checks also live under `container doctor`. |
| `info` | `machctl vm inspect [MACHINE]` — redesigned | Structured controller metadata replaces a second human-only inspector. |
| `inspect` | `machctl vm inspect [MACHINE] [--json]` — complete | Runtime state is controller-derived. |
| `dump` | retired | Raw state schemas are not a public interface; use `vm inspect`, `vm ls`, and `config list --json`. |
| `status` | `machctl system status`, `vm ls`, and engine statuses — redesigned | The ambiguous aggregate root command is split by owner. |
| `top` | retired | The live terminal dashboard is not a Go cutover gate. |
| `boot` | hidden signed `machd worker-*` checks — internal | Low-level hypervisor validation is not a product command. |
| `config show` | `machctl config list` — redesigned | Controller-owned supported keys only. |
| `config get KEY` | `machctl config get KEY` — complete |  |
| `config set KEY VALUE` | `machctl config set KEY VALUE` — complete |  |
| `debug` | standard `docker`/Apple `container` tools — external | The plan forbids duplicating workload CLIs. |
| `mount` | retired | Go shares host `/Users` into non-isolated guests with VirtioFS and provides upload/download; it has no guest-root NFS/Finder export contract. |
| `code` | VS Code Remote development tooling — external | Editor integration is not a Mach administration boundary. |
| `link` | retired | The Rust host-command bridge is outside the redesigned guest/control contracts. |
| `completion [SHELL]` | `machctl completion bash\|fish\|zsh` — complete | Emits completion only; it does not mutate shell configuration. |
| `menu` | installed `machd menu-worker` — internal | AppKit worker lifecycle belongs to the per-user system installation. |
| `version` | `machctl version`, `mach --version` — complete |  |
| `update` | package manager/release workflow — external | The product does not self-update. |
| `uninstall` | `machctl system uninstall` — redesigned | Removes per-user jobs while preserving user VM/state data. |
| hidden `init`, `setup` | first-use state plus explicit `system install` / `container setup` — internal | No Rust onboarding tour or broad host mutation. |
| hidden `run-vm` | isolated `machd worker-*` processes — internal | VMM workers are not public API. |

## Docker, Kubernetes, daemon, DNS, and TLS groups

| Rust 0.15 command | Go 0.16 equivalent / status | Note |
| --- | --- | --- |
| `docker start`, `enable` | `machctl docker enable`, `docker start` — redesigned | Requires explicit copied-state import and Go-owned policy/context marker. |
| `docker stop`, `disable` | `machctl docker stop`, `docker disable` — complete | Preserves the imported VM and data. |
| `docker restart` | `machctl docker restart` — complete |  |
| `docker status` | `machctl docker status [--json]` — complete | Probes the Go-owned relay. |
| hidden `docker setup` | `machctl docker import ...` then `docker enable` — redesigned | No implicit adoption of Rust state. |
| `docker logs` | missing promised surface | The plan names it, but worker/console logs are not Docker guest-journal logs. A fixed engine diagnostic RPC is still needed. |
| `docker shell` | retired | Protected infrastructure is not exposed as a regular user VM. |
| `docker destroy` | retired | Rust's destructive behavior conflicts with the preservation policy; the plan's undeveloped `docker reset` must not silently delete imported data. |
| `k8s status` | `machctl k8s status [--json]` — complete | Reports legacy K3s relay reachability, not cluster health. |
| `k8s enable`, `start`, `disable`, `stop`, `restart` | Apple `container cluster` / `kubectl` — external | Legacy shared infrastructure follows the explicit Docker compatibility lifecycle. |
| `k8s logs`, `k8s shell` | retired | Use `kubectl` for new clusters; protected legacy infrastructure is not a user VM. |
| `daemon start`, `stop`, `status` | `machctl system start`, `stop`, `status` — redesigned | The launchd controller owns background services. |
| hidden `daemon run` | `machd` — internal |  |
| `dns enable`, `disable`, `status` | same under `machctl dns` — complete | Setup/remove aliases are retired. |
| `tls install`, `uninstall`, `status` | retired | The Go DNS/proxy architecture does not promise a local wildcard CA. |

## Go-only and renamed surfaces

- `machctl container setup|start|stop|status|doctor` owns the pinned Apple
  container dependency; workload operations remain in `container` and
  `kubectl`.
- `machctl docker import ABSOLUTE_STOPPED_MACHINE_DIRECTORY` is a protected,
  copy-only Rust-engine import, not a generic VM disk import.
- `machctl network status`, `dns ...`, and `system migrate` expose Go-specific
  controller state and explicit migration tooling.
- `machctl vm run --rm`, `upload`, `download`, `rename`, disk `export`, and disk
  `import` are part of the current Go surface even though the older synopsis in
  `GO_PORT_PLAN.md` did not list all of them.

## Remaining contract decisions

- `docker logs` is still named in `GO_PORT_PLAN.md` and needs an engine-owned
  guest-journal implementation or removal from that synopsis.
- `docker reset` is named in the plan but has no safe defined behavior. The
  imported engine and its Docker/K3s data must be preserved by default.
- Public direct SSH is treated as superseded by `mach`; if `vm ssh` remains in
  the plan, it needs a managed-guest authentication contract rather than reuse
  of the controller's recovery-only SSH client.

No live VM claim is made by this audit. Source, generated API, deterministic
tests, and the plan's recorded live gates are distinct evidence levels.
