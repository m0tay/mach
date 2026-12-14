# Mach recipes

All examples are POSIX `sh` with `jq`. Check `machctl help GROUP` for the
flags your installed version accepts.

## Disposable VM: create, start, run, stop, delete

```sh
set -eu
VM="agent-$(date +%s)-$$"            # unique, task-owned name
machctl vm ls --json >/tmp/vms-before.json   # record what existed

machctl vm create debian --name "$VM" --json | jq -r .operation.state
machctl vm start "$VM"               # returns once the guest agent is ready

mach -m "$VM" -C /tmp -- sh -c 'uname -m; cat /etc/os-release'
status=$?                            # the guest command's own exit status

machctl vm stop "$VM"                # guest poweroff; hard stop after ~50 s
machctl vm rm "$VM" --json          # a running VM is refused (exit 4): stop first
```

- `vm stop` is bounded: a guest that does not power off (even one still
  booting) is stopped hard within about 50 s. `vm stop --force` stops it at
  once without a guest shutdown; use it only for a VM that is stuck, since
  unsynced guest writes are lost.

- `vm create` accepts `debian`, `ubuntu`, `fedora`, `nixos` and `arch` (Arch
  Linux ARM, experimental, a Mach-built image), or no distro (the
  `default_distro` setting, Debian by default). Each downloads a
  checksum-verified image on first use. A fresh prebuilt NixOS guest has its
  own editable `/etc/nixos` flake laid out like stock NixOS: `flake.nix`,
  `flake.lock`, `configuration.nix` (imports, hostname, `stateVersion`),
  `hardware-configuration.nix` (disk, boot, network, the `mach` user with
  passwordless sudo, flakes, the agent; no SSH server) and `toolset.nix`
  (Neovim as editor, curl, wget, git, ripgrep, fd, jq, htop, unzip, make, gcc).
  Add packages in `toolset.nix`, then
  rebuild inside the guest:

  ```sh
  mach -m VM
  sudoedit /etc/nixos/toolset.nix
  sudo nixos-rebuild switch
  ```

  The lock pins the image's nixpkgs revision. The VM keeps its edits across
  rebuilds and reboots, and each new VM starts with the original image files.
  Use `--image PATH|URL` to boot a custom image (an HTTPS image also needs
  `--image-sha256 HEX`). NixOS guests support NAT and `--isolated`.
  Size with `--cpus N --memory MIB --disk GIB`.
- Without `--name`, the name is derived from the distro and auto-incremented;
  always pass `--name` so you know what you own.
- The first VM a user creates becomes their default. Deleting the default
  clears it.
- Clean up with a trap so a failed step still removes your VM:
  `trap 'machctl vm stop "$VM" >/dev/null 2>&1; machctl vm rm "$VM" >/dev/null 2>&1' EXIT`.

For a single throwaway command, one call does everything and leaves nothing
behind:

```sh
machctl vm run --rm debian -- sh -c 'apt-get --version | head -1'
```

## Inspect state

```sh
machctl vm ls --json | jq -r '.machines[] | [.name, .state, .default_machine] | @tsv'
machctl vm inspect "$VM" --json | jq -r .machine.ip_address
```

`state` is one of `running`, `stopped`, `starting`, `stopping`, `failed`, or
`broken` (see below). Exit 3 means the VM does not exist.

## Choose or repair the default VM

`mach` without `-m` uses the default VM. In scripts, prefer `-m` and leave the
default alone.

```sh
machctl vm default --json | jq -r .machine.name   # show it
machctl vm default "$VM"                          # set it (only if asked)
```

Failure modes:

- **No default.** `machctl vm default` and `mach` without `-m` fail with
  `no default machine configured` (exit 3). On a terminal `mach` may offer to
  create one; a script gets the error. Pass `-m`, or set a default the user
  chose.
- **Broken VM.** A VM whose metadata can't be read is listed with
  `"state": "broken"` and a `problem` field saying why; `vm ls` also prints
  `warning: NAME is broken: ...` on stderr. Using it fails with exit 4 and a
  message naming the directory to repair or remove. If the broken VM is the
  default, the message also suggests `machctl vm default NAME`.
- **Default points at a deleted VM.** `vm ls` warns on stderr; choose another
  default.

Don't delete or "repair" a broken VM's directory yourself: report the
`problem` to the user and let them decide.

```sh
machctl vm ls --json | jq -r '.machines[] | select(.state=="broken") | "\(.name): \(.problem)"'
```

## Copy files in and out

Guest paths must be absolute. Data flows through stdin/stdout, so it works
without `/Users` sharing.

```sh
machctl vm upload "$VM" /tmp/input.tar <input.tar
mach -m "$VM" -C /tmp -- tar -xf input.tar
mach -m "$VM" -- tar -C /tmp/out -cf - . >output.tar   # or:
machctl vm download "$VM" /tmp/result.json >result.json
```

## Environment, user and working directory

```sh
mach -m "$VM" -u root -- apt-get update
mach -m "$VM" -e DEBUG=1 -e HOME -C /srv -- ./run.sh   # -e NAME inherits the host value
```

## Docker engine

Mach's Docker engine runs in the protected `mach-system` VM. Use the host
Docker CLI with the `mach` context (socket `~/.mach/run/docker.sock`):

```sh
machctl docker status --json | jq -r .engine.state   # exit 0 and "running" when usable
docker --context mach run --rm alpine uname -a
```

If Docker isn't enabled, ask the user before running `machctl docker enable`
(it creates the infrastructure VM and downloads the engine).
`mach docker ...` is different: it runs Docker *inside the selected user VM*.

## Linux Nix builder

The optional remote builder installs a pinned upstream Nix release and runs a
Mach-managed daemon inside the existing protected `mach-system` VM. An owner
opts in explicitly:

```sh
machctl builder enable
machctl builder status --json | jq -r '.engine | [.state, .diagnostic] | @tsv'
```

The generated machines record is `~/.mach/linux-builder/machines` by default
(or `$MACH_HOME/linux-builder/machines`). Configure the host Nix daemon to
use it before expecting Nix builds to be dispatched remotely. With
nix-darwin-managed Nix, the Mach module enables distributed builds and
configures Nix to read both `/etc/nix/machines` and this generated record.
With Determinate Nix (`nix.enable = false`), configure the record in
`determinateNix.customSettings.builders` when that nix-darwin module manages
the setting:

```nix
determinateNix.customSettings.builders = "@/Users/OWNER/.mach/linux-builder/machines";
```

Otherwise replace the old `builders = ...` entry in
`/etc/nix/nix.custom.conf` with:

```conf
builders = @/Users/OWNER/.mach/linux-builder/machines
```

Use the actual Mach state directory and reload the Determinate Nix daemon.
If the daemon has not noticed the change, the documented reload for the
`systems.determinate.nix-daemon` service is
`sudo launchctl kickstart -k system/systems.determinate.nix-daemon`.
Mach does not edit Nix host configuration. The daemon must be able to read the
private builder key and machines record. `disable` closes the builder and
removes the record while retaining the store; `gc` collects unused store
paths while enabled. The record advertises `aarch64-linux` and `big-parallel`.
Update any user-owned dotfile that generates the old builder setting so it
does not restore that value.

## Kubernetes (K3s)

```sh
machctl k8s status --json | jq -r .engine.state
machctl k8s kubeconfig >"$TMPDIR/mach-kubeconfig"   # standalone kubeconfig on stdout
KUBECONFIG="$TMPDIR/mach-kubeconfig" kubectl get nodes
```

When `kubectl` is installed, Mach also maintains a kube context named `mach`
(`kubectl --context mach ...`) without changing the current context. K3s does
not see Docker images.

## Published ports

Ports published by Mach Docker containers are forwarded on the host at
`127.0.0.1` only, never on other interfaces:

```sh
docker --context mach run -d --name "web-$$" -p 8080:80 nginx:alpine
curl -fsS http://127.0.0.1:8080/
docker --context mach rm -f "web-$$"
```

With DNS enabled (`machctl dns status --json` shows `"enabled": true`), a
container with a published port is also reachable as `NAME.mach.local:PORT`,
and HTTP through the controller proxy at `NAME.mach.local:28080`.
`machctl network status` lists current forwards. Configuration alone doesn't
prove reachability: check with `curl`.

## Logs and diagnosis

```sh
machctl vm logs "$VM"                 # worker log; --console for the guest console
machctl vm logs "$VM" --previous      # the log of the previous run
machctl docker logs --lines 200
machctl system logs --lines 200 --level error
machctl system status --json
machctl system doctor --json
```

`vm logs --json` and `system logs --json` emit one JSON object per line.
`--follow` streams until interrupted; don't use it in a script that must
finish.
