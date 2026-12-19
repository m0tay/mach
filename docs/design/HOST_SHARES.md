# Per-path and read-only host shares

Status: implemented (phases 1–4). New NixOS VMs mount `--share` paths once the NixOS image is rebuilt with the updated module.

## Why

Today a VM either sees all of the host's `/Users`, writable, or nothing. When a
Mach VM is the daily development environment, every guest process (a package
install script, a compromised dependency) can read the host user's `~/.ssh`
and `~/.gnupg` and write anywhere in the host home. Writing matters most: a
guest that can edit a host Nix configuration gets root on the host the next
time the user runs `sudo darwin-rebuild switch`.

Goal: let a VM see only chosen host directories, each writable or read-only,
with read-only enforced by the host.

## Current behavior (source-backed)

- **CLI:** `machctl vm create|import ... --share-users` sets
  `CreateMachineRequest.share_users` / `ImportMachineRequest.share_users`
  (`cmd/mach/main.go`). `config share_users` makes it the default for create
  unless `--isolated` (`internal/control/machines.go`).
- **State:** the controller records the choice as an empty marker file
  `mach-share-users` in the machine directory (`internal/control/seed.go`,
  `hostShareMarker`). Clone, import and status read the same marker
  (`machines.go`, `machine_disks.go`, `cmd/mach/status.go`).
- **Worker:** when the marker exists, the controller starts the worker with
  `--share-users` (`internal/control/workers.go`). The worker attaches one
  `VZVirtioFileSystemDeviceConfiguration` with tag `mach_share`: a
  `VZSingleDirectoryShare` of `/Users` created with `readOnly: false`
  (`internal/worker/share_darwin_arm64.go`). Rosetta is a separate device
  (`rosetta`).
- **Guest, cloud-init distros:** the seed writes `/etc/systemd/system/Users.mount`
  and makes `mach-agent.service` `RequiresMountsFor=/Users`
  (`agentUserData` in `seed.go`).
- **Guest, NixOS:** `services.mach-guest.shareUsers` makes the agent unit run a
  best-effort `ExecStartPre=-` script (`mountUsers` in
  `nix/nixos-guest/hardware-configuration.nix`, imported by
  `nix/guest-module.nix`) that mounts tag `mach_share` at `/Users` with a 5 s
  timeout and does nothing when the share is absent. There is no
  `fileSystems."/Users"` entry, so a VM without the share has no failed units.
- **Infrastructure:** `mach-system` (Docker/K3s) is created with
  `ShareUsers: true` so bind mounts of host paths work
  (`internal/control/engine_provision_flow.go`).
- **Contract:** "VirtioFS host `/Users` sharing gives guest processes access to
  host files available through the share" (`review-mach-architecture`
  contracts).

## Proposal

### Interface

```
machctl vm create [DISTRO] ... [--share-users | --share PATH[:ro]]...
machctl vm import RAW_DISK NAME [--share-users | --share PATH[:ro]]...
```

- `--share PATH` shares one absolute host directory, writable. `PATH:ro`
  shares it read-only. Repeatable.
- `--share-users` stays and means exactly `--share /Users` (writable), so
  scripts, `config share_users` and the e2e harness keep working.
- **The guest path equals the host path.** `--share /Users/me/.dotfiles:ro`
  appears at `/Users/me/.dotfiles` in the guest. Path identity keeps working
  what already depends on it: `mach -C` / cwd mapping, Nix flake paths, and
  editor paths shared between host and guest.
- Validation, at create time: absolute, exists, is a directory, no duplicates,
  no share nested inside another, at most 8 shares, rejected together with
  `--isolated`. A trailing `:ro` is the only suffix accepted (paths that really
  end in `:ro` need a trailing `/`).
- `vm inspect` (and `--json`) lists the shares and their mode.
- Changing an existing VM's shares is out of scope for the first version:
  `vm clone` / recreate instead. A later `machctl vm share` verb would need to
  rewrite the seed, so it gets its own design.

### State

- New file `mach-shares.json` in the machine directory:
  `[{"path": "/Users/me/.dotfiles", "read_only": true}]`.
- Reading: if `mach-shares.json` exists, use it. Otherwise, the legacy
  `mach-share-users` marker means `[{"path": "/Users", "read_only": false}]`.
  Existing VMs therefore need no migration, and a downgrade still sees the
  marker they kept.
- Writing: new VMs get `mach-shares.json`. A VM whose shares are exactly the
  writable `/Users` also gets the legacy marker, so the previous release can
  still boot it with its share.
- Clone, import and export copy the shares the same way they copy the marker
  today.

### Worker

- Arguments: `--share ro:PATH` or `--share rw:PATH`, repeatable. The mode
  comes first so any path, including one ending in `:ro`, round-trips.
  `--share-users` stays accepted as an alias, for workers started by an older
  controller during an upgrade.
- One VirtioFS device per share, each a `VZSingleDirectoryShare` of a
  `VZSharedDirectory` created with `readOnly:` set from the share. **The host
  enforces read-only**: verified live, creating a file fails with `EPERM` and
  appending with `EACCES`; a guest `mount -o remount,rw` succeeds as a guest
  flag, but writes still fail afterwards.
- Tags: the writable `/Users` share keeps tag `mach_share`, so existing guests
  (old seeds, old NixOS modules) keep mounting it. Other shares use
  `mach_share_1`…`mach_share_8` in the order given.

### Guest

- The seed gains a share table, `mach-shares` on the cidata volume: one line
  per share, `TAG MODE PATH` (`MODE` is `ro` or `rw`; the path comes last so
  it may contain spaces). Paths with control characters or trailing
  whitespace are rejected at create time.
- **Both launchers** (the cloud-init `mach-agent-launch` and the NixOS
  module's launcher) already mount cidata to read the machine ID. Before
  unmounting it they mount each row: `mount -t virtiofs -o MODE TAG PATH`
  with a 5 s timeout, skipping a path that is already a mount point. A share
  that fails is logged (`Mach host share PATH is not available`) and skipped;
  it never keeps the agent down. The guest `ro` option makes writes fail with
  `EROFS`; the host's read-only flag is what actually enforces it.
- The existing `/Users` paths stay as they are: cloud-init distros keep
  `Users.mount` for writable `/Users`, and NixOS keeps its `mountUsers`
  pre-start script, so old guests and the current NixOS image are unchanged.
  The table's `/Users` row is then already a mount point and skipped.
- **NixOS:** `services.mach-guest.shareUsers` stays the switch for mounting
  shares at all. Existing NixOS VMs keep the module in their own
  `/etc/nixos/hardware-configuration.nix`, so they mount new-style shares only
  after updating that file. Shares cannot be added to an existing VM anyway,
  so this matters only for new VMs, which need a NixOS image rebuilt with the
  new module.
- cloud-init writes the launcher once per instance, so existing cloud-init VMs
  keep their launcher. Again only new VMs (and clones, which get a new
  instance) can have new-style shares.
- **Reserved paths.** The guest path equals the host path, so a share on or
  under a Linux system directory (`/bin /boot /dev /etc /home /lib /lib64 /nix
  /proc /root /run /sbin /srv /sys /tmp /usr /var`) is rejected: it would hide
  the guest's own directory. macOS `/tmp` is reachable as `/private/tmp`.

### Unchanged

- `mach-system` keeps writable `/Users`; Docker and K3s bind mounts depend on it.
  Restricting the engine VM is a separate decision.
- Rosetta keeps its own device and tag.
- `--isolated` VMs get no shares.

## Compatibility and failure modes

- **Old VM, new Mach:** marker → writable `/Users`, same tag. No change.
- **New VM, old Mach** (downgrade): only `/Users`-exactly VMs keep their share
  (via the marker). Other VMs boot without shares, because the old controller
  ignores `mach-shares.json`. Documented in the release notes.
- **Host path deleted or renamed** after create: the worker skips that share
  with a warning in its run log, the VM boots without it, and `vm inspect`
  marks it `missing`. Tags are assigned over the full recorded list, so the
  other shares keep their tags.
- **UID mapping:** files on any share appear as they do on `/Users` today. This
  change does not alter ownership mapping.
- **Contracts reference:** the `/Users` sentence becomes "VirtioFS host shares
  give guest processes access to the shared host paths; read-only shares are
  enforced by the host."

## Validation (per AGENTS.md tiers)

- **Unit:** flag parsing and validation; `mach-shares.json` read/write and
  marker fallback; seed rendering (share table, `Users.mount` kept for
  writable `/Users`); reserved paths; worker argument rendering.
- **CLI:** `just test-cli` for the new flags, errors and exit codes; completion
  and `machctl help` (`just agent-check` checks the shipped skill against it).
- **Live** (`$validate-mach-go-live`, private `MACH_HOME`), as a new e2e test:
  - a read-only share: reading works, writing fails (`EPERM`/`EACCES`), and
    still fails after `mount -o remount,rw`;
  - a writable share works;
  - an unshared host path is absent;
  - shares survive restart, clone and export/import;
  - a legacy-marker VM keeps its `/Users`;
  - the same on the NixOS guest image.

## Documentation and skill (per `$ship-mach-change`)

`README.md`, `docs/CLI_CONTRACT.md`, `man/`, `cmd/mach/complete.go`, the
shipped `skills/machctl/` (`SKILL.md` and `references/`), and the contracts
reference. Product change: minor version bump at release.

## Phases

1. State and CLI: `mach-shares.json`, the marker fallback, the `--share` flag,
   validation, `vm inspect`. Unit tests.
2. Worker: per-share devices with host-enforced read-only. Unit tests.
3. Guest: seed share table, cloud-init mount units, the NixOS module reading
   the table.
4. Live e2e test, docs, completion, man pages and the shipped skill.
