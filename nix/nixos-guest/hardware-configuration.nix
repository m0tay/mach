# Hardware of this Mach VM: disk, boot, network, the default user and the
# Mach agent. Like any NixOS hardware-configuration.nix, leave it alone and put
# your own settings in configuration.nix; every value here is a default you
# can override there.
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.services.mach-guest;
  launcher = pkgs.writeShellScript "mach-agent-launch" ''
    set -eu
    mountpoint=/run/mach-cidata
    device=
    for _ in $(${pkgs.coreutils}/bin/seq 1 30); do
      device=$(${pkgs.util-linux}/bin/blkid -L cidata 2>/dev/null || true)
      if [ -n "$device" ]; then
        break
      fi
      ${pkgs.coreutils}/bin/sleep 1
    done
    if [ -z "$device" ]; then
      echo "Mach cidata device was not found" >&2
      exit 1
    fi
    ${pkgs.coreutils}/bin/mkdir -p "$mountpoint"
    if ! ${pkgs.coreutils}/bin/timeout --kill-after=1s 5s ${pkgs.util-linux}/bin/mount -o ro,nosuid,nodev,noexec "$device" "$mountpoint"; then
      echo "Mach cidata device could not be mounted" >&2
      exit 1
    fi
    identity=$mountpoint/mach-instance-id
    machine_id=$(${pkgs.coreutils}/bin/cat "$identity" 2>/dev/null || true)
    if ! printf '%s\n' "$machine_id" | ${pkgs.gnugrep}/bin/grep -Eq '^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$'; then
      ${pkgs.coreutils}/bin/timeout --kill-after=1s 5s ${pkgs.util-linux}/bin/umount "$mountpoint" || true
      echo "Mach cidata identity is invalid" >&2
      exit 1
    fi
    marker=/var/lib/mach/agent-provisioned
    ${pkgs.coreutils}/bin/mkdir -p "''${marker%/*}"
    temporary=$marker.tmp.$$
    printf '%s\n' "$machine_id" > "$temporary"
    ${pkgs.coreutils}/bin/chmod 0600 "$temporary"
    ${pkgs.coreutils}/bin/mv -f "$temporary" "$marker"
    ${lib.optionalString cfg.shareUsers mountShares}
    ${pkgs.coreutils}/bin/mkdir -p -m 0700 /run/mach
    ${pkgs.coreutils}/bin/install -m 0755 "$mountpoint/mach-agent" /run/mach/mach-agent
    if ! ${pkgs.coreutils}/bin/timeout --kill-after=1s 5s ${pkgs.util-linux}/bin/umount "$mountpoint"; then
      echo "Mach cidata device could not be unmounted" >&2
      exit 1
    fi
    exec /run/mach/mach-agent --machine-id "$machine_id" --user "${cfg.user}"
  '';
  # Host shares, best effort: the host lists them on cidata as "TAG MODE
  # PATH" lines. A share the host could not attach is logged and skipped so it
  # never keeps the agent down.
  mountShares = ''
    if [ -f "$mountpoint/mach-shares" ]; then
      while IFS=' ' read -r tag mode path; do
        case $mode in ro | rw) ;; *) continue ;; esac
        case $path in /*) ;; *) continue ;; esac
        ${pkgs.util-linux}/bin/mountpoint -q "$path" 2>/dev/null && continue
        if ${pkgs.coreutils}/bin/mkdir -p "$path" 2>/dev/null &&
          ${pkgs.coreutils}/bin/timeout --kill-after=1s 5s ${pkgs.util-linux}/bin/mount -t virtiofs -o "$mode" "$tag" "$path" 2>/dev/null; then
          continue
        fi
        echo "Mach host share $path is not available" >&2
      done < "$mountpoint/mach-shares"
    fi
  '';
  mountUsers = pkgs.writeShellScript "mach-mount-users" ''
    ${pkgs.util-linux}/bin/mountpoint -q /Users && exit 0
    ${pkgs.coreutils}/bin/mkdir -p /Users
    ${pkgs.coreutils}/bin/timeout --kill-after=1s 5s ${pkgs.util-linux}/bin/mount -t virtiofs mach_share /Users 2>/dev/null || ${pkgs.coreutils}/bin/rmdir /Users 2>/dev/null || true
  '';
  enableRosetta = pkgs.writeShellScript "mach-enable-rosetta" ''
    set -eu
    ${pkgs.coreutils}/bin/mkdir -p /media/rosetta
    if ! ${pkgs.util-linux}/bin/mountpoint -q /media/rosetta; then
      ${pkgs.coreutils}/bin/timeout --kill-after=1s 5s ${pkgs.util-linux}/bin/mount -t virtiofs rosetta /media/rosetta 2>/dev/null || exit 0
    fi
    test -x /media/rosetta/rosetta
    binfmt=/proc/sys/fs/binfmt_misc
    if [ ! -e "$binfmt/register" ]; then
      ${pkgs.util-linux}/bin/mount -t binfmt_misc binfmt_misc "$binfmt"
    fi
    if [ ! -e "$binfmt/rosetta" ]; then
      printf '%s\n' ':rosetta:M::\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x3e\x00:\xff\xff\xff\xff\xff\xfe\xfe\x00\xff\xff\xff\xff\xff\xff\xff\xff\xfe\xff\xff\xff:/media/rosetta/rosetta:CF' > "$binfmt/register"
    fi
  '';
  consoleLog = pkgs.writeShellScript "mach-console-log" ''
    exec ${pkgs.systemd}/bin/journalctl -b -n all -f --no-pager -o short-monotonic > /dev/hvc0
  '';
in
{
  options.services.mach-guest = {
    enable = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Configure this system as a Mach guest. On by default in a Mach VM's hardware-configuration.nix; off when imported as nixosModules.mach-guest until enabled.";
    };

    user = lib.mkOption {
      type = lib.types.str;
      default = "mach";
      description = ''
        User for portal commands run by mach-agent. It is created as a normal
        wheel user with passwordless sudo unless the configuration already
        defines it.
      '';
    };

    shareUsers = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Mount the host shares this VM was created with (/Users with --share-users, and each --share).";
    };

    rosetta = lib.mkOption {
      type = lib.types.bool;
      default = true;
      description = "Enable the optional Rosetta VirtioFS share.";
    };
  };

  config = lib.mkIf cfg.enable {
    nixpkgs.hostPlatform = lib.mkDefault "aarch64-linux";

    # Defaults only: a user the configuration already defines keeps its own
    # settings. No password; enter with Mach.
    users.users.${cfg.user} = {
      isNormalUser = lib.mkDefault true;
      extraGroups = lib.mkDefault [ "wheel" ];
    };
    security.sudo.wheelNeedsPassword = lib.mkDefault false;

    nix.settings.experimental-features = lib.mkDefault [
      "nix-command"
      "flakes"
    ];

    services.cloud-init.enable = lib.mkForce false;

    networking.useNetworkd = lib.mkDefault true;
    networking.useDHCP = lib.mkDefault false;
    systemd.network.networks."10-mach" = {
      matchConfig.Name = "en*";
      networkConfig.DHCP = "ipv4";
      dhcpV4Config.ClientIdentifier = "mac";
    };

    boot.initrd.availableKernelModules = [
      "virtio_pci"
      "virtio_blk"
      "virtio_net"
      "virtiofs"
      "virtio_console"
    ];
    boot.kernelParams = [ "console=hvc0" ];
    boot.loader.systemd-boot.enable = lib.mkDefault true;
    boot.loader.efi.canTouchEfiVariables = lib.mkDefault false;
    boot.growPartition = lib.mkDefault true;
    fileSystems."/" = {
      device = lib.mkDefault "/dev/disk/by-partlabel/nixos";
      fsType = lib.mkDefault "ext4";
      autoResize = lib.mkDefault true;
    };
    fileSystems."/boot" = {
      device = lib.mkDefault "/dev/disk/by-partlabel/ESP";
      fsType = lib.mkDefault "vfat";
      options = lib.mkDefault [ "umask=0077" ];
    };
    systemd.services.mach-agent = {
      description = "Mach guest agent";
      after = [
        "local-fs.target"
        "systemd-binfmt.service"
      ];
      conflicts = [ "shutdown.target" ];
      before = [ "shutdown.target" ];
      wantedBy = [ "multi-user.target" ];
      unitConfig.DefaultDependencies = false;
      serviceConfig = {
        # Both shares are optional per VM; a VM created without one boots
        # without a failed unit.
        ExecStartPre =
          lib.optional cfg.shareUsers "-${mountUsers}" ++ lib.optional cfg.rosetta "-${enableRosetta}";
        ExecStart = launcher;
        Restart = "on-failure";
      };
    };

    # The Virtio console carries the journal to the host's console log. A
    # login getty on it would hang up the line and stop that mirror.
    systemd.services."serial-getty@hvc0".enable = false;

    systemd.services.mach-console-log = {
      description = "Mirror the system journal to the host console log";
      after = [ "systemd-journald.service" ];
      conflicts = [ "shutdown.target" ];
      before = [ "shutdown.target" ];
      wantedBy = [ "sysinit.target" ];
      unitConfig.DefaultDependencies = false;
      serviceConfig = {
        ExecStartPre = [
          "-${pkgs.kmod}/bin/modprobe virtio_console"
          "${pkgs.runtimeShell} -c 'for _ in $(${pkgs.coreutils}/bin/seq 1 100); do [ -c /dev/hvc0 ] && exit 0; ${pkgs.coreutils}/bin/sleep 0.1; done; exit 1'"
        ];
        ExecStart = consoleLog;
        Restart = "on-failure";
        RestartSec = 2;
      };
    };
  };
}
