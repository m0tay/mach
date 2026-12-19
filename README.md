<div align="center">
  <img src="assets/mach_icon_512.png" width="120" height="120" alt="Mach Logo" />
  <h1>Mach</h1>
  <p>Linux virtual machines and container integration for Apple Silicon Macs.</p>
</div>

Mach is written in Go and uses Apple's Virtualization.framework through purego Objective-C bindings. It provides a transparent Linux command portal (`mach`), an administration tool (`machctl`), and optional Docker and Kubernetes services. Low overhead and interface parity with OrbStack are project goals; no reproducible performance comparison is published here.

v0.18.0 is the first published Go release (v0.16.0 was the Go cutover). Its gate record and remaining open items are in [docs/GO_PORT_PLAN.md](docs/GO_PORT_PLAN.md). Install it with the Nix flake and nix-darwin. NAT is the default network; named shared, host, and bridged networks are provided by the root `mach-networkd` helper installed by the nix-darwin module. The ad-hoc-signed Mach binary cannot use vmnet directly. The previous Rust implementation (v0.15.0) is no longer in this tree; its source is available from git history and the `v0.15.0` tag.

### Installation

Requires an Apple Silicon Mac running macOS Sonoma or later (the live suites require macOS 26). Building from source requires Go 1.27 (`nix develop` provides it) and the Apple command line tools.

#### nix-darwin

Add Mach as a flake input and enable its module:

```nix
# flake inputs
mach.url = "github:m0tay/mach";
mach.inputs.nixpkgs.follows = "nixpkgs"; # nixpkgs must provide go_1_27

# darwinSystem modules
mach.darwinModules.default
{ programs.mach.enable = true; }
```

Then apply your configuration with `sudo darwin-rebuild switch`. This is the supported installation path.

#### Manual archive and development staging

As a manual alternative, download the signed archive from the matching GitHub release and verify it with `just verify-go-package ARCHIVE` from a source checkout before staging it. For a local source build:

```bash
just install
```

This builds the signed archive and stages it under `~/.local` (override with `MACH_PREFIX`), linking `mach` and `machctl` into `~/.local/bin`. It does not touch launchd or `~/.mach`. Check `command -v mach` and `mach --version` to confirm which installation your shell uses; an earlier `PATH` entry wins. For a development build without installing, `just build` writes signed binaries to `.build/`. `just package` writes the distribution archive to `dist/`.

#### Developing beside an installed Mach

`just dev-controller` runs a dev build in the foreground with its own state in `~/.mach-dev`, its own DNS and proxy ports, and no named networks; `just dev vm create debian` and `just dev-mach -m debian` use it. The installed Mach and its VMs keep running untouched, which matters when you work inside a Mach VM.

#### nix-darwin configuration

The flake exposes `packages.aarch64-darwin.default` (signed `machd` with the virtualization entitlements, the guest agent, man pages, and completions), `overlays.default` (`pkgs.mach`), and `darwinModules.default`:

```nix
# flake inputs
mach.url = "git+file:///path/to/mach";   # or a GitHub URL once published
mach.inputs.nixpkgs.follows = "nixpkgs"; # nixpkgs must provide go_1_27

# darwinSystem modules
mach.darwinModules.default
{
  programs.mach.enable = true;   # everything else has a working default

  # Optional, shown with their defaults or an example:
  # programs.mach.menu.enable = true;                      # menu bar item at login
  # programs.mach.stateDir = "/Users/me/.mach";            # MACH_HOME
  # programs.mach.dns.listenAddress = "127.0.0.1:5354";    # MACH_DNS_ADDRESS
  # programs.mach.proxy.listenAddress = "127.0.0.1:28080"; # MACH_PROXY_ADDRESS
  # programs.mach.settings = {        # each null by default: left to `machctl config`
  #   bootConcurrency = 3; rosetta = true; restoreVms = true;
  #   defaultCpus = 2; defaultMemoryMiB = 2048; defaultDiskGiB = 20;
  #   defaultDistro = "debian"; shareUsers = false;   # onboarding skips keys set here
  # };
  # programs.mach.environment = { };  # extra controller env, overrides the above

  # Optional named vmnet networks. Stop named-network VMs before applying a
  # change: darwin-rebuild switch restarts mach-networkd and disconnects them.
  # programs.mach.networking = {
  #   enable = true;
  #   uid = 501;   # `id -u` of programs.mach.user, unless users.users.<user>.uid is set
  #   networks.dev = {
  #     mode = "shared";
  #     cidr = "192.168.106.0/24";
  #     gateway = "192.168.106.1";
  #     dhcp.start = "192.168.106.2"; dhcp.end = "192.168.106.99";
  #     pool.start = "192.168.106.100"; pool.end = "192.168.106.254";
  #   };
  #   networks.lan = { mode = "bridged"; interface = "en0"; };
  # };
}
```

The module registers the same `com.machvm.go.controller` and `com.machvm.go.menu` agents as `machctl system install`, pointing at the Nix store, so `darwin-rebuild switch` keeps them current. Do not also run `machctl system install` or `system uninstall`. `controller.enable` defaults to on, because `mach` and `machctl` need the controller, and `menu.enable` follows it. Each non-null `settings` value is applied with `machctl config set` on every switch (a failure warns rather than failing activation), so it overrides runtime changes to that key; leave a key `null` to manage it with `machctl config`. A non-default `stateDir` is exported to shells as `MACH_HOME`. The flake's `vendorHash` must be refreshed when Go imports change; `just nix-check` prints the expected value.

`programs.mach.networking.enable` installs the root-owned `mach-networkd`
LaunchDaemon and an immutable Nix-store configuration. Shared and host networks
require a private CIDR, DHCP range, and static pool; bridged networks require a
host interface and use LAN DHCP. The helper is deliberately separate from the
controller and no sudoers rule or user LaunchAgent is installed. Stop VMs using
named networks before `darwin-rebuild switch`, because updating the helper
disconnects their NICs; restart those VMs afterward if they become degraded.
Then create VMs on a network with `machctl vm create debian --network dev`;
`machctl network ls` shows the helper's networks and health. VMs without
`--network` keep using NAT.

#### Optional Linux Nix builder

The opt-in builder installs a pinned official upstream `aarch64-linux` Nix
tarball and runs a Mach-managed systemd Nix daemon inside the existing protected
`mach-system` VM. It advertises `aarch64-linux` with `big-parallel` and sizes
its job limit to the VM's vCPU count, up to 32. On a fresh Mach installation,
`machctl docker enable` initializes that infrastructure. Set
`programs.mach.linuxBuilder.enable = true;` to start the builder with the
controller. For nix-darwin-managed Nix, the module enables distributed builds
and configures Nix to read `/etc/nix/machines` and the generated
`$MACH_HOME/linux-builder/machines` record (default `~/.mach`).

For Determinate Nix (`nix.enable = false`), enable the Mach option and add the
record explicitly to Determinate's configuration. If the Determinate
nix-darwin module manages this setting, put it in your Nix configuration:

```nix
determinateNix.customSettings.builders = "@/Users/OWNER/.mach/linux-builder/machines";
```

Otherwise replace the old `builders = ...` line in
`/etc/nix/nix.custom.conf` with the actual state path, for example:

```conf
builders = @/Users/OWNER/.mach/linux-builder/machines
```

Use the Mach owner's state directory. If the daemon has yet to pick up the
change, reload `systems.determinate.nix-daemon` with
`sudo launchctl kickstart -k system/systems.determinate.nix-daemon`.
Update the source configuration if it generates the old entry. The daemon
runs as root and reads the machines record and its Mach-generated SSH key.

Use `machctl builder status` to check readiness and `machctl builder gc` to
collect unused store paths. Outside nix-darwin, opt in with `machctl builder
enable`. Disable by clearing the module option or running `machctl builder
disable` for a CLI-managed builder. The guest store persists across restarts
and disable. After host registration, build a fresh derivation on the Linux
builder and verify the resulting file contains `aarch64`.

```sh
out=$(nix build --impure --max-jobs 0 --no-link --print-out-paths --expr '
  let pkgs = (builtins.getFlake "nixpkgs").legacyPackages.aarch64-linux;
  in pkgs.runCommand "mach-builder-smoke-${toString builtins.currentTime}" {}
    "uname -m > $out"')
cat "$out"
```

Mach keeps its state under `~/.mach`. Disks and Docker/K3s state from a Rust-era (v0.15 and older) installation are user data and are never changed in place; import them explicitly (see `machctl docker import` and `machctl system migrate`).

### Known limitations

- Upgrading Mach restarts running VMs: the controller stops its workers on `SIGTERM` and restores them after restart. This is accepted for now and planned to change.
- File upload throughput is about 300–400 MiB/s and download throughput about 450–495 MiB/s. This is accepted for now.

### First use

The first time you run `mach` or `machctl` in a terminal, Mach opens a short onboarding. Press `enter` to accept the recommended defaults (a Debian VM, 2 CPUs, 2 GiB, 20 GiB, no host file sharing), or `c` to choose: the default distro, VM size, sharing `/Users`, Rosetta, `*.mach.local` DNS, the Docker and K3s engine, and whether to create your first VM now. `esc` cancels without changing anything. Run it again any time with `machctl onboarding`, or `:onboarding` inside the dashboard. Scripts, `--json`, `CI=1` and `MACH_NO_ONBOARDING=1` never see it.

```bash
mach                         # Open a shell in the default VM (first run: onboarding, then your first VM)
mach uname -a                # Run a Linux command
mach -m debian -u root whoami
machctl vm create            # Create a VM of your default distro
machctl vm create fedora     # ...or name one: debian, ubuntu, fedora, nixos, arch
machctl                      # The dashboard: n creates a VM, S shows Mach's own system VM
```

| Distro | Image | Notes |
| --- | --- | --- |
| `debian` | Debian 12 genericcloud, SHA512SUMS | The default, and the system VM's distro |
| `ubuntu` | Ubuntu 24.04 LTS cloud image, SHA256SUMS | |
| `fedora` | Fedora Cloud Base, CHECKSUM | SELinux enforcing |
| `nixos` | Mach-built, pinned SHA-256 | Your config lives in `/etc/nixos` |
| `arch` | Mach-built from the signed Arch Linux ARM rootfs, pinned SHA-256 | Experimental |

FreeBSD and Plan 9 are not offered yet: neither has virtio-vsock (Mach's guest agent channel) or VirtioFS under Apple's Virtualization.framework, and 9front does not boot with its EFI firmware.

```
$ machctl vm ls
NAME     STATE     DISTRO   CPUS   MEMORY   DISK     IP              DEFAULT
debian   running   debian   2      2 GiB    20 GiB   192.168.64.12   yes
$ machctl docker status
state:      running
socket:     /Users/you/.mach/run/docker.sock
context:    mach
engine vm:  mach-system (running, 192.168.64.3)
version:    26.1.4
containers: 2 running / 15 total
images:     10
```

Read commands print aligned tables or `key: value` lines; add `--json` for the controller's structured response. Errors go to stderr as one line with the command to run next.

First use may download a cloud image, create a disk, boot Linux, and wait for the guest agent. It requires network access and takes longer than connecting to an already running VM.

### Docker and Kubernetes

```bash
machctl docker enable
machctl docker start
# With the host Docker CLI installed:
docker --context mach ps
docker --context mach run --rm --name web -p 8080:80 nginx:alpine
# From another terminal: curl http://localhost:8080
machctl docker status

# With kubectl installed:
machctl k8s status
kubectl --context mach get nodes
```

On a fresh install, the first `machctl docker enable` creates the protected `mach-system` infrastructure VM (4 CPUs, 4 GiB, 64 GiB) and installs Docker 26.1.4 (checksum-pinned static build) and K3s v1.36.5+k3s1 inside it; this needs network access and took about a minute on the test Mac. It also writes the `docker` context `mach` and, when `kubectl` is installed, the kube context `mach` (never changing the current context); `machctl k8s kubeconfig` prints a standalone kubeconfig instead. Docker and K3s use the protected `mach-system` infrastructure VM. Docker uses dockerd; K3s uses its own containerd. Images built in Docker are not automatically available in Kubernetes. Published Docker ports are forwarded by the controller on `127.0.0.1`; domain routing depends on the controller, the macOS resolver (`machctl dns enable`), and guest service health. Use `machctl system doctor`, `machctl system status`, and `machctl dns status` to diagnose integration failures.

### NixOS guests

```bash
machctl vm create nixos --name dev --cpus 4 --memory 8192 --disk 40 --share-users
mach -m dev
```

With no `--image`, Mach downloads its prebuilt NixOS guest from a `nixos-image-*` GitHub release, checks it against the SHA256 pinned in Mach's source, and caches it under `~/.mach/cache`. The fresh guest includes its own editable `/etc/nixos` flake, laid out like a stock NixOS install: `flake.nix`, `flake.lock`, `configuration.nix`, `hardware-configuration.nix` (disk, boot, network, user `mach` with passwordless sudo, flakes and the Mach agent) and `toolset.nix` (Neovim as the default editor, curl, wget, git, ripgrep, fd, jq, htop, unzip, make and gcc). There is no SSH server, the guest runs no cloud-init, and the agent binary comes from the VM's seed, so it always matches the installed `machd` and a Mach upgrade needs no guest rebuild.

Edit the guest's configuration and rebuild from inside the guest:

```bash
sudoedit /etc/nixos/toolset.nix
sudo nixos-rebuild switch
```

```nix
# /etc/nixos/configuration.nix
{ lib, ... }:
{
  imports = [
    ./hardware-configuration.nix
    ./toolset.nix
  ];

  networking.hostName = lib.mkDefault "nixos";

  system.stateVersion = "26.11";
}
```

The lock file pins the same nixpkgs revision used to build the image. If you change the guest hostname, select the local configuration explicitly with `sudo nixos-rebuild switch --flake /etc/nixos#default`. Edits persist on the VM's disk across rebuilds and reboots. Each new VM starts with the image's original configuration, and packages come from cache.nixos.org.

You can also keep configuration on the Mac (visible in the guest under `/Users` with `--share-users`) and extend the example, or import the module into any NixOS configuration:

```nix
# flake.nix on the Mac; inputs.mach.url = "github:m0tay/mach";
nixosConfigurations.dev = mach.nixosConfigurations.nixos-guest-example.extendModules {
  modules = [ ({ pkgs, ... }: {
    networking.hostName = "dev";
    environment.systemPackages = with pkgs; [ git neovim ];
  }) ];
};
# or, in your own configuration:
#   imports = [ mach.nixosModules.mach-guest ];
#   services.mach-guest = { enable = true; user = "you"; };   # created unless you define it
```

```bash
mach -m dev sudo nixos-rebuild switch --flake /Users/you/config#dev
```

To boot your own image, build a raw EFI disk on aarch64 Linux and pass it with `--image`. The example uses systemd-repart and needs no KVM:

```bash
nix build .#nixosConfigurations.dev.config.system.build.image
machctl vm create nixos --name dev --image ./result/nixos-guest.raw
```

`--image` also accepts an `https://` URL, which then needs `--image-sha256 HEX`. NixOS guests use the default NAT network (DHCP) or `--isolated`; named networks are not supported for them yet, and each VM has one disk.

### DNS

With `machctl dns enable`, a running Docker container with a published port also resolves through `mach.local`: use its container name, `service.project`, `project-service`, or image repository. For example, `curl http://web.mach.local:8080` uses the published port; HTTP clients can use the controller proxy at `http://web.mach.local:28080`. These names resolve to `127.0.0.1`, and the Docker engine and controller route supervisor must be healthy.

`mach docker ...` runs the guest's Docker command in the selected user machine. Use the host `docker --context mach ...` for the infrastructure engine and `machctl docker ...` to manage it.

### Command boundaries

`mach` opens a Linux shell or runs a guest command. It owns only its portal flags: `-m MACHINE`, `-u USER`, `-C DIRECTORY` (guest working directory), `-e KEY[=VALUE]`, `--`, `--help`, and `--version`. Everything else is passed literally to the guest, so `mach stop` runs a guest program named `stop`; it never stops a VM. Without `-C`, a host working directory under `/Users` is used when it exists in the guest. Use `mach -- <command> ...` for a guest command that begins with a hyphen, and `mach sh -c '...'` when shell expansion is needed. Administration belongs to `machctl`:

```bash
machctl vm inspect dev --json
machctl vm clone dev dev-backup
machctl vm stop dev
machctl vm logs dev
machctl system doctor
```

VMs can opt into host sharing at create time: `machctl vm create --share-users` shares all of `/Users`, and `--share PATH[:ro]` (repeatable) shares one directory at the same path in the guest, writable or read-only (`:ro`, enforced by the host). For example, `machctl vm create debian --share ~/src/app --share ~/.config/nvim:ro` lets the VM edit one project and read your editor config, but not `~/.ssh`. Shares use VirtioFS, so guest access includes the shared host files. Treat guest commands as having access to those shared files. APFS cloning can share disk blocks, but subsequent writes consume storage. Guest RAM allocations, VM processes, and background services all contribute to total host memory use.

Run `mach --help`, `machctl help`, or `machctl help GROUP` for options. Unix documentation is installed as `man mach` and `man machctl`.

### Agent skill

Mach ships a `machctl` skill that teaches coding agents (Claude Code, Codex) to use Mach from scripts: portal versus administration, `--json`, exit codes, disposable VMs, file transfer, Docker, K3s, ports, logs, and what not to touch. Install the copy embedded in your `machctl` into an agent's skill directory; rerun after upgrading Mach:

```bash
machctl skill install claude    # ~/.claude/skills/machctl (or $CLAUDE_CONFIG_DIR)
machctl skill install codex     # ~/.codex/skills/machctl (or $CODEX_HOME)
```

`machctl skill install /abs/dir` installs into another skills directory, for example a project's `.claude/skills`. An edited copy or a symlink is left alone (exit 4) unless you pass `--force`. The same files are also installed at `share/mach/skills/machctl` (with nix-darwin, `/run/current-system/sw/share/mach/skills/machctl`) if you prefer a symlink that follows upgrades.

The source is `skills/machctl/`; `just agent-check` fails if it names a `machctl` group, verb, or flag that `machctl help` does not list.

### Development and validation

Read [AGENTS.md](AGENTS.md) before changing the project. The root `justfile` is the stable command interface for humans and coding agents:

```bash
just build       # signed debug binaries in .build/
just check       # metadata, lint and type checks
just test        # unit and example tests
just install     # signed archive staged under ~/.local
just test-cli    # live CLI primitive suite
just test-live   # full live virtualization suite
```

Project-specific agent skills live under `.agents/skills`; `just agent-codex` and `just agent-claude` start clone-mode Docker Sandboxes. Live tests create task-owned machines in a private state root and require a working macOS virtualization environment. A passing build or unit test alone does not establish that VM boot, NAT, Docker forwarding, or Rosetta works.

MIT License.
