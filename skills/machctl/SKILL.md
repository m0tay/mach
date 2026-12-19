---
name: machctl
description: Use Mach Linux VMs on an Apple Silicon Mac from scripts and agents. Use when a task needs to run a command in a Linux guest (`mach`), or to create, start, stop, inspect, or delete Mach VMs, move files in or out of a VM, use the Mach Docker engine or K3s cluster, reach published ports, or read Mach logs (`machctl`). Not for developing Mach itself.
---

# Using Mach (`mach` and `machctl`)

Mach runs Linux VMs on Apple Silicon. One binary answers to two names:

- `mach` is a portal into a guest. It owns only `-m MACHINE`, `-u USER`,
  `-C DIR`, `-e NAME[=VALUE]` and `--`. Every other argument goes to the guest
  unchanged, so `mach ls`, `mach stop` or `mach docker ps` run *in the VM*.
  It starts the VM if needed and exits with the guest command's status (0-255).
- `machctl` does all host administration: `vm`, `docker`, `k8s`, `network`,
  `builder`, `dns`, `config`, `system`, `container`, `skill`, `completion`,
  `version`.

Install or refresh this skill with `machctl skill install claude` (or
`codex`, or an absolute skills directory).

Run a guest command like this; always pass `-m` and `--` in scripts:

```sh
mach -m "$VM" -C /tmp -- uname -a
```

## Rules for non-interactive use

1. **Never run bare `machctl`.** With no arguments on a tty it opens an
   interactive dashboard that never returns; without a tty it prints usage and
   exits 2. Bare `mach` opens an interactive shell: always give it a command.
2. **Read the live command list, don't guess.** `machctl help` lists every
   verb; `machctl help GROUP` (for example `machctl help vm`) gives full flags.
   Prefer it over this file when they disagree.
3. **Prefer `--json`** on `ls`, `inspect`, `status`, `doctor`, `list`, `get`,
   `default`, `logs` and on `vm create|rm|clone|rename|export|import`. Field
   names are stable; human tables and message wording are not. Parse with
   `jq`. `vm start|stop|restart` and the Docker/DNS on-off verbs take no
   `--json`: use their exit status. See
   [references/contract.md](references/contract.md).
4. **Branch on exit codes**, not on message text:
   0 ok, 1 error, 2 usage, 3 not found, 4 conflict or failed precondition,
   5 unavailable/timeout/unsupported. `mach` returns the guest's own status.
5. **Stdout is data, stderr is diagnostics.** Warnings (for example a broken
   VM in `vm ls`) go to stderr; don't merge the streams when parsing.
6. **`machctl vm start` and `vm restart` wait until the VM is ready** (its
   guest agent answers; exit 5 if it stops first). Don't add sleeps or
   polling; use `--no-wait` only when you really don't want to wait.
7. If the controller isn't reachable (exit 5, "controller not reachable"), run
   `machctl system status`, then `machctl system start`. Don't run
   `machctl system stop` or `system restart` unless asked: they interrupt the
   controller that every VM and the Docker engine depend on.

## Safety

- **Only delete, stop, rename or reset VMs you created in this task.** Record
  `machctl vm ls --json` before you start and compare afterwards. Use unique
  names, e.g. `agent-$(date +%s)-$$`. Never touch `mach-system` (the protected
  Docker/K3s VM, listed only with `vm ls --system`).
- **Don't change the default VM** (`machctl vm default NAME`) unless asked or
  repairing a broken default the user agreed to fix.
- **Host sharing is opt-in.** `vm create ... --share-users` lets every guest
  command read and write the user's whole home. Prefer the narrowest share:
  `--share /Users/me/project` (one directory, writable) or
  `--share /Users/me/data:ro` (read-only, enforced by the host). The guest
  sees each at the same path. Shares are fixed at create time; leave them off
  unless the task needs host files, and prefer `vm upload`/`vm download`.
- Docker images and K3s images are separate stores: an image built with
  `docker --context mach` is not visible to Kubernetes.
- The opt-in Linux Nix builder uses the protected `mach-system` VM and keeps
  its Nix store separate from Docker and K3s. Enable it with
  `machctl builder enable`; `builder status --json` reports `running`,
  `unavailable`, or `disabled` in `engine.state` and any error in
  `engine.diagnostic`. `builder disable` closes the endpoint and retains the
  store; `builder gc` collects unused store paths. Do not treat this as a
  disposable user VM or run it without the owner's opt-in.
- `machctl onboarding` is an interactive first-run wizard for the owner; never run it
  yourself (it needs a TTY). Scripts use `config set default_distro|share_users`.
  `vm create` without a distro uses `default_distro` (Debian by default).
- `machctl docker enable`, `dns enable`, `system install|uninstall`,
  `container setup` and `config set` change the user's machine-wide setup.
  Ask before running them.

## Recipes

Full scripts are in [references/recipes.md](references/recipes.md):

- disposable VM lifecycle: `vm create`, `vm start`, `mach -m`, `vm stop`, `vm rm`;
  or one-shot `machctl vm run --rm debian -- CMD`;
- choosing or repairing the default VM (`broken` state, missing default);
- copying files: `machctl vm upload` (stdin to guest) and
  `machctl vm download` (guest to stdout);
- Docker via `docker --context mach`, Kubernetes via
  `machctl k8s kubeconfig`;
- published ports on `127.0.0.1` and `*.mach.local` names;
- logs: `machctl vm logs`, `machctl docker logs`, `machctl system logs`,
  `machctl system doctor`.
