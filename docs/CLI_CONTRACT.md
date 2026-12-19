# CLI contract from v1.0

Mach follows Semantic Versioning. Within v1.x, the interfaces below remain
compatible: existing flags, commands, exit statuses, and JSON field names remain
stable unless a command explicitly documents a retired compatibility field.
New commands and JSON fields may be added.

## `mach` portal

| Stable flags | Meaning |
| --- | --- |
| `-m MACHINE` | Select a VM. |
| `-u USER` | Select the guest user. |
| `-C DIR` | Set the guest working directory. |
| `-e NAME[=VALUE]` | Set or inherit a guest environment variable. |
| `--` | End portal options. |

With no guest command, `mach` opens a shell. After its portal flags (or after
`--`), every argument is passed to the guest unchanged. `mach` does not route
host administration commands; use `machctl` for those.

## `machctl` commands

With no command, `machctl` opens the interactive dashboard. Use `machctl help`
for the command overview. `vm ls` lists a VM whose metadata cannot be read with state `broken` and warns
on stderr; it also warns when the default names a VM that no longer exists.
`mach` without `-m` and `vm default` then fail with that reason and exit
non-zero; `vm default NAME` (or `*` in the dashboard) chooses another default.
In the dashboard, `esc` (or `C-[`) and `ctrl+c` close
any view, prompt, or form; `q` closes views where it is not typed text; and
`:q` closes the innermost view from the command line. On the main view `q`,
`:q`, and `ctrl+c` quit (`ctrl+c` first interrupts a running job).

`vm create [DISTRO] [--name NAME] [--image PATH|URL [--image-sha256 HEX]] ...`
accepts `debian`, `ubuntu`, `fedora`, `nixos` and `arch` (Arch Linux ARM,
experimental); without DISTRO it uses the `default_distro` setting (Debian
until changed), and `--share-users` defaults to the `share_users` setting
unless `--isolated` is given. Without `--image`, each uses a checksum-verified
prebuilt image (NixOS and Arch: Mach's pinned `nixos-image-*` and
`arch-image-*` GitHub releases). HTTPS images require a 64-character lowercase
SHA-256 checksum.

`vm create` and `vm import` take `--share PATH[:ro]`, repeatable (at most 8):
the VM sees the absolute host directory PATH at the same path, writable, or
read-only with `:ro`, which the host enforces (a path that really ends in
`:ro` is written with a trailing `/`). `--share-users` means `--share /Users`.
The controller rejects relative, missing, non-directory, duplicate and
overlapping paths, paths on or under Linux system directories (`/etc`, `/nix`,
`/tmp`, `/home`, `/usr`, `/var`, ...), and shares with `--isolated`; an
explicit `--share` turns off the `share_users` default for that VM. Shares are
fixed at create time and kept by `vm clone`; `vm import` takes its own. The
guest mounts each share when its agent starts; a share whose host directory
is gone is skipped and `vm inspect` marks it `missing`.

`vm stop [MACHINE] [--force]` asks the guest to power off and is bounded: the
worker gives the guest 30 seconds, then up to 15 seconds for a hard VM stop,
and the controller kills a worker still running 50 seconds after the stop, so
a VM stopped while still booting cannot stay `stopping`. `--force` stops the
VM at once without a guest shutdown.

### Onboarding

`machctl onboarding` is an interactive wizard that also runs on first use (bubbletea; needs a TTY on stdin and
stdout, else exit 2). On the first screen `enter` accepts the recommended
defaults (Debian, current CPU/memory/disk, no `/Users` share, current Rosetta
and DNS, no Docker/K3s, create the first VM), `c` customizes one
question at a time (`up`/`down`, `y`/`n`, `enter`, `left` to go back), and
`esc`/`q` cancels without writing anything. Choices are applied through the
existing paths: `config set default_distro|default_cpus|default_memory_mib|
default_disk_gib|share_users|rosetta` (only values that changed), `dns
enable|disable`, `docker enable`, and `vm create DISTRO`. The optional Linux
Nix builder is not part of onboarding; enable it later with `machctl builder enable`.

Completion is a marker file `<state root>/onboarding` (`completed` or `skipped`), not
a config key: it needs no controller, is not blocked by the "no running VMs"
rule for config writes, and nix-darwin cannot overwrite it. First-run offer:
`machctl` (any command except `help`, `version`, `completion`, `skill`,
`setup`, `system start|stop|restart|install|uninstall`, `container setup|dns`)
and a bare `mach` with no default VM open onboarding once, only when stdin and
stdout are terminals, `--json` is absent, `MACH_NO_ONBOARDING` and `CI` are unset,
no marker exists and the state root has no user VM. Cancelling that automatic
offer records `skipped`; cancelling an explicit `machctl onboarding` records nothing.
Everything else never prompts and uses the defaults (Debian).

nix-darwin: `programs.mach.settings` keys (now including `defaultDistro` and
`shareUsers`) are listed in `<state root>/nix-managed-settings` at activation.
The wizard skips those questions, labels them "managed by nix-darwin" in the
summary, and never writes them, so nix-darwin wins.

| Noun | Stable verbs |
| --- | --- |
| `vm` | `create`, `ls`, `inspect`, `start`, `stop`, `restart`, `rm`, `default`, `logs`, `run`, `clone`, `rename`, `upload`, `download`, `export`, `import` |
| `docker` | `enable`, `disable`, `start`, `stop`, `restart`, `import`, `status`, `logs` |
| `builder` | `enable`, `disable`, `status`, `gc` |
| `k8s` | `status` |
| `network` | `ls`, `inspect`, `status` |
| `dns` | `enable`, `disable`, `status` |
| `config` | `list`, `get`, `set` |
| `system` | `status`, `logs`, `doctor`, `start`, `stop`, `restart`, `install`, `uninstall`, `migrate` |
| `container` | `setup`, `dns`, `start`, `stop`, `status`, `doctor` |
| `onboarding` | (no verb) |
| `skill` | `install` |
| `completion` | `bash`, `fish`, `zsh` |
| `version` | (no verb) |

## Status and streams

| Exit status | Meaning |
| ---: | --- |
| 0 | success |
| 1 | failure |
| 2 | usage error |
| 3 | not found |
| 4 | conflict or failed precondition |
| 5 | unavailable, timeout, or unsupported service |

Stdout contains command data. Stderr contains diagnostics, warnings, prompts,
and errors. `mach` preserves the guest command's exit status (0--255).
`network inspect` uses status 1 when the requested declarative network is not
found.

## `--json`

JSON uses protobuf field names (snake case). Integer fields marked `string`
are JSON strings because they are 64-bit protobuf integers. `vm logs` and
`system logs` emit one JSON object per line; the others emit one object.

| Command | Top-level JSON fields |
| --- | --- |
| `vm ls` | `machines` (`array<machine>`) |
| `network ls` | `helper`, `networks` (`array<network_definition>`) |
| `network inspect` | `helper`, `network` (`network_definition`) |
| `network status` | `helper`, `machines` (`array<machine>`) |
| `vm inspect` | `machine` (`machine`) |
| `vm default` | `machine` (`machine`) |
| `vm create`, `vm rm`, `vm clone`, `vm rename`, `vm export`, `vm import` | `operation` (`operation`) |
| `vm logs` | `data` (`base64 string`), one object per chunk |
| `docker status`, `k8s status`, `container status`, `container doctor` | `engine` (`engine`) |
| `builder status` | `engine` (`engine`; `name`, `state`, `diagnostic`) |
| `docker logs` | `text` (`string`) |
| `system status` | `version` (`string`), `state` (`string`), `socket_path` (`string`), `started_at` (RFC 3339 `string`), `managed_vm_creation` (`boolean`) |
| `system doctor` | `minimum_cpus`, `maximum_cpus`, `minimum_memory_bytes`, `maximum_memory_bytes` (all `string`) |
| `system logs` | `sequence` (`string`), `occurred_at` (RFC 3339 `string`), `kind`, `resource`, `message` (all `string`), one object per event |
| `config list`, `config get` | `entries` (`array<config_entry>`) |
| `config set` | `entry` (`config_entry`) |
| `dns status` | `enabled` (`boolean`), `reachable` (`boolean`), `address` (`string`), `resolver` (`string`) |

| Object | Fields |
| --- | --- |
| `machine` | `id`, `name`, `distro`, `architecture`, `state`, `ip_address` (`string`); `cpus`, `pid` (`number`); `memory_mib`, `disk_gib` (`string`); `isolated`, `system`, `default_machine` (`boolean`); `network` (`network_attachment`, when attached); `problem` (`string`, set when `state` is `broken`); `shares` (array of `{path: string, read_only: boolean}`, empty when the VM has none) |
| `network_attachment` | `name`, `identity`, `mac_address`, `address`, `state` (`string`) |
| `helper` | `available` (`boolean`); `socket`, `version`, `generation`, `message` (`string`) |
| `network_definition` | `name`, `identity`, `mode`, `cidr`, `gateway`, `dhcp_start`, `dhcp_end`, `pool_start`, `pool_end`, `bridge_interface` (`string`); `mtu` (`number`); `healthy` (`boolean`); `machines` (`array<machine>`) |
| `engine` | `name`, `kind`, `version`, `state`, `diagnostic` (`string`); `primary`, `compatible` (`boolean`); `clusters` (`array<cluster>`) |
| `cluster` | `id`, `state` (`string`) |
| `config_entry` | `key`, `value` (`string`) |
| `operation` | `id`, `resource`, `state`, `error` (`string`) |

## Not stable

Human table and key/value layout; diagnostic and message wording; `docs/`
internals; the gRPC/protobuf `v1alpha1` API; and socket paths other than
`~/.mach/run/docker.sock` are not stable interfaces.
