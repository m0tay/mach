# Mach output contract (stable within v1.x)

## Exit status

| Code | `machctl` meaning |
| ---: | --- |
| 0 | success |
| 1 | failure |
| 2 | usage error (bad verb or flag; also bare `machctl` without a tty) |
| 3 | not found (VM, config key, no default VM) |
| 4 | conflict or failed precondition (name taken, VM running, broken VM) |
| 5 | unavailable, timeout, or unsupported (controller down, engine off) |

`mach` exits with the guest command's status (0-255); its own failures to
reach a guest use the codes above.

## Streams

Stdout carries command data only. Stderr carries diagnostics, warnings,
prompts and errors. Error lines usually end with the next command to run,
e.g. `...; run 'machctl system start'`. The wording isn't stable: branch on
the exit status and JSON, and show the message to the user.

## JSON

Field names are protobuf snake_case. 64-bit integers (`memory_mib`,
`disk_gib`, `minimum_memory_bytes`, ...) are JSON *strings*. `vm logs` and
`system logs` emit one object per line; everything else emits one object.

| Command | Top-level fields |
| --- | --- |
| `vm ls`, `network status` | `machines` (array of machine) |
| `vm inspect`, `vm default` | `machine` |
| `vm create`, `vm rm`, `vm clone`, `vm rename`, `vm export`, `vm import` | `operation`: `id`, `resource`, `state`, `error` |
| `docker status`, `k8s status`, `container status`, `container doctor` | `engine`: `name`, `kind`, `version`, `state`, `diagnostic`, `primary`, `compatible`, `clusters` |
| `builder status` | `engine`: `name`, `state`, `diagnostic` (`state`: `disabled`, `unavailable`, or `running`) |
| `docker logs` | `text` |
| `system status` | `version`, `state`, `socket_path`, `started_at`, `managed_vm_creation` |
| `system doctor` | `minimum_cpus`, `maximum_cpus`, `minimum_memory_bytes`, `maximum_memory_bytes` |
| `config list`, `config get` | `entries`: `key`, `value` |
| `config set` | `entry` |
| `dns status` | `enabled`, `reachable`, `address`, `resolver` |
| `network ls`, `network inspect` | `helper`, `networks` / `network` |

A machine has `id`, `name`, `distro`, `architecture`, `state`, `ip_address`,
`cpus`, `pid`, `memory_mib`, `disk_gib`, `isolated`, `system`,
`default_machine`, `network` (when attached) and `problem` (set when `state`
is `broken`). New fields may appear; ignore ones you don't know.

## Not stable

Human tables, key/value layout, message wording, socket paths other than
`~/.mach/run/docker.sock`, and the gRPC API.
