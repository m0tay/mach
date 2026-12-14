# nix-darwin module for Mach. Declarative replacement for `machctl system install`:
# it installs the package and registers the same socket-activated controller job
# (and optional menu job) that internal/control/launchd.go writes, but pointing
# at the Nix store so `darwin-rebuild switch` keeps it current.
#
# Do not also run `machctl system install` or `system uninstall`: those manage
# ~/Library/LaunchAgents copies with the same labels.
#
# Minimal use:
#
#   programs.mach.enable = true;
#
# That installs mach/machctl (with man pages and completions), starts the
# controller on demand and the menu bar item at login, and leaves every
# `machctl config` value under runtime control.
{ self }:
{
  config,
  lib,
  pkgs,
  ...
}:

let
  inherit (lib) mkOption types literalExpression;
  cfg = config.programs.mach;
  machd = "${cfg.package}/libexec/mach/machd";
  machctl = "${cfg.package}/bin/machctl";
  machNetworkd = "${cfg.package}/libexec/mach/mach-networkd";
  defaultStateDir = "/Users/${cfg.user}/.mach";
  configuredUser = lib.attrByPath [ "users" "users" cfg.user ] null config;
  userUID = if configuredUser == null then null else configuredUser.uid or null;
  configuredUID = if cfg.networking.uid != null then cfg.networking.uid else userUID;
  networkSocket =
    if configuredUID == null
    then "/var/run/mach-network/unknown/control.sock"
    else "/var/run/mach-network/${toString configuredUID}/control.sock";

  ipv4 = value:
    if value == null
    then null
    else let
      parts = lib.splitString "." value;
      parsed = map (part: builtins.tryEval (lib.toInt part)) parts;
    in
      if builtins.length parts == 4
        && lib.all (part: part.success && part.value >= 0 && part.value <= 255) parsed
      then lib.foldl' (total: part: total * 256 + part.value) 0 parsed
      else null;

  cidr = value:
    if value == null
    then null
    else let
      parts = lib.splitString "/" value;
      address = if builtins.length parts == 2 then ipv4 (builtins.elemAt parts 0) else null;
      prefixResult = if builtins.length parts == 2 then builtins.tryEval (lib.toInt (builtins.elemAt parts 1)) else { success = false; value = null; };
      prefix = if prefixResult.success then prefixResult.value else null;
      width = if prefix != null && prefix >= 0 && prefix <= 32
        then lib.foldl' (size: _: size * 2) 1 (lib.range 1 (32 - prefix))
        else null;
    in
      if address != null && width != null
      then {
        start = (address / width) * width;
        end = (address / width) * width + width - 1;
      }
      else null;

  networkEntries = lib.mapAttrsToList (name: network:
    {
      inherit name;
      identity = network.identity;
      mode = network.mode;
      mtu = network.mtu;
    }
    // lib.optionalAttrs (network.cidr != null) {
      cidr = network.cidr;
      gateway = network.gateway;
      dhcp = {
        start = network.dhcp.start;
        end = network.dhcp.end;
      };
      pool = {
        start = network.pool.start;
        end = network.pool.end;
      };
    }
    // lib.optionalAttrs (network.interface != null) {
      interface = network.interface;
    }) cfg.networking.networks;

  networkConfig = pkgs.writeText "mach-networkd.json" (builtins.toJSON {
    version = 1;
    uid = configuredUID;
    socket = networkSocket;
    networks = networkEntries;
  });

  environment = {
    MACH_HOME = cfg.stateDir;
    MACH_DNS_ADDRESS = cfg.dns.listenAddress;
    MACH_PROXY_ADDRESS = cfg.proxy.listenAddress;
  }
  // lib.optionalAttrs cfg.networking.enable {
    MACH_NETWORK_SOCKET = networkSocket;
  }
  // cfg.environment
  // lib.optionalAttrs cfg.linuxBuilder.enable {
    MACH_LINUX_BUILDER = "1";
  };

  # programs.mach.settings name -> `machctl config` key.
  settingKeys = {
    bootConcurrency = "boot_concurrency";
    rosetta = "rosetta";
    restoreVms = "restore_vms";
    defaultCpus = "default_cpus";
    defaultMemoryMiB = "default_memory_mib";
    defaultDiskGiB = "default_disk_gib";
    defaultDistro = "default_distro";
    shareUsers = "share_users";
  };
  managedSettings = lib.filterAttrs (_: value: value != null) cfg.settings;
  # `machctl onboarding` reads this list and neither asks about nor writes these
  # keys: what nix-darwin sets wins.
  managedSettingsFile = pkgs.writeText "mach-managed-settings" (
    lib.concatMapStrings (name: "${settingKeys.${name}}\n") (lib.attrNames managedSettings)
  );
  renderSetting = value: if lib.isBool value then lib.boolToString value else toString value;

  nullOr =
    type: description: example:
    mkOption {
      type = types.nullOr type;
      default = null;
      inherit example;
      description = description + " `null` leaves the value under `machctl config` control.";
    };
in
{
  options.programs.mach = {
    enable = lib.mkEnableOption "Mach, Linux VMs and container integration for Apple Silicon";

    package = mkOption {
      type = types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      defaultText = literalExpression "mach.packages.\${system}.default";
      description = "The Mach package providing mach, machctl and machd.";
    };

    user = mkOption {
      type = types.str;
      default = config.system.primaryUser;
      defaultText = literalExpression "config.system.primaryUser";
      description = "User who owns the Mach state directory and runs its launchd jobs.";
    };

    stateDir = mkOption {
      type = types.str;
      default = defaultStateDir;
      defaultText = literalExpression ''"/Users/''${config.programs.mach.user}/.mach"'';
      example = "/Users/me/.mach-go";
      description = ''
        Mach state root (MACH_HOME). When this differs from the default,
        MACH_HOME is also exported to shells so mach and machctl find it.
        Keep it short: it holds the controller's Unix socket.
      '';
    };

    controller.enable = mkOption {
      type = types.bool;
      default = true;
      description = ''
        Register the socket-activated machd controller launchd agent. It starts
        on the first mach or machctl call. mach and machctl need it.
      '';
    };

    linuxBuilder.enable = lib.mkEnableOption "the controller-managed Linux Nix builder";

    menu.enable = mkOption {
      type = types.bool;
      default = cfg.controller.enable;
      defaultText = literalExpression "config.programs.mach.controller.enable";
      description = "Run the AppKit menu bar item at login. Requires the controller.";
    };

    dns.listenAddress = mkOption {
      type = types.str;
      default = "127.0.0.1:5354";
      example = "127.0.0.1:38120";
      description = ''
        Loopback address of the controller's `mach.local` DNS responder
        (MACH_DNS_ADDRESS). It answers only when `machctl dns enable` has
        turned DNS on; that command also writes /etc/resolver/mach.local
        for this address.
      '';
    };

    proxy.listenAddress = mkOption {
      type = types.str;
      default = "127.0.0.1:28080";
      example = "127.0.0.1:38080";
      description = "Loopback address of the controller's HTTP domain proxy (MACH_PROXY_ADDRESS).";
    };

    settings = {
      bootConcurrency = nullOr (types.ints.between 1 16) ''
        How many VMs may boot at once (`boot_concurrency`; the controller defaults to 3).
      '' 4;
      rosetta = nullOr types.bool ''
        Give new VM boots the Rosetta share for x86_64 Linux binaries (`rosetta`; default true).
      '' false;
      restoreVms = nullOr types.bool ''
        Restore VMs that were running when the controller stopped (`restore_vms`; default true).
      '' true;
      defaultCpus = nullOr types.ints.positive ''
        vCPUs for `machctl vm create` without --cpus (`default_cpus`; default 2).
      '' 4;
      defaultMemoryMiB = nullOr types.ints.positive ''
        Memory in MiB for `machctl vm create` without --memory (`default_memory_mib`; default 2048).
      '' 4096;
      defaultDiskGiB = nullOr types.ints.positive ''
        Disk size in GiB for `machctl vm create` without --disk (`default_disk_gib`; default 20).
      '' 40;
      defaultDistro = nullOr (types.enum [ "debian" "ubuntu" "fedora" "nixos" "arch" ]) ''
        Distro for `machctl vm create` and the first-run setup without one (`default_distro`; default debian).
      '' "ubuntu";
      shareUsers = nullOr types.bool ''
        Share host /Users with new VMs by default (`share_users`; default false).
      '' false;
    };

    environment = mkOption {
      type = types.attrsOf types.str;
      default = { };
      example = {
        MACH_BOOT_CONCURRENCY = "2";
      };
      description = ''
        Extra environment for the controller and menu jobs. Entries override
        the values derived from the options above, except that an enabled
        linuxBuilder always sets MACH_LINUX_BUILDER=1.
      '';
    };

    networking = {
      enable = lib.mkEnableOption "the Mach vmnet helper and named networks";

      uid = mkOption {
        type = types.nullOr types.int;
        default = null;
        example = 501;
        description = ''
          Numeric UID of programs.mach.user, the only user the root helper
          accepts. Defaults to users.users.<user>.uid; set it here when
          nix-darwin does not manage that user (check with `id -u`).
        '';
      };

      networks = mkOption {
        type = types.attrsOf (types.submodule ({ name, ... }: {
          options = {
            mode = mkOption {
              type = types.enum [ "shared" "host" "bridged" ];
              description = "vmnet mode for this named network.";
            };

            identity = mkOption {
              type = types.str;
              default = "${name}-v1";
              description = "Stable identity used when matching persisted attachments.";
            };

            cidr = mkOption {
              type = types.nullOr types.str;
              default = null;
              description = "Private IPv4 CIDR for shared and host networks.";
            };

            gateway = mkOption {
              type = types.nullOr types.str;
              default = null;
              description = "Private IPv4 gateway for shared and host networks.";
            };

            dhcp = {
              start = mkOption {
                type = types.nullOr types.str;
                default = null;
                description = "Beginning of the vmnet DHCP range.";
              };
              end = mkOption {
                type = types.nullOr types.str;
                default = null;
                description = "End of the vmnet DHCP range.";
              };
            };

            pool = {
              start = mkOption {
                type = types.nullOr types.str;
                default = null;
                description = "Beginning of Mach's static address pool.";
              };
              end = mkOption {
                type = types.nullOr types.str;
                default = null;
                description = "End of Mach's static address pool.";
              };
            };

            interface = mkOption {
              type = types.nullOr types.str;
              default = null;
              description = "Host interface for a bridged network.";
            };

            mtu = mkOption {
              type = types.ints.positive;
              default = 1500;
              description = "Maximum transmission unit for attached guests.";
            };
          };
        }));
        default = { };
        description = "Declarative vmnet networks keyed by name.";
      };
    };
  };

  config = lib.mkMerge [
    {
      assertions = [ {
        assertion = cfg.linuxBuilder.enable -> (cfg.enable && cfg.controller.enable);
        message = "programs.mach.linuxBuilder.enable requires programs.mach.enable and programs.mach.controller.enable.";
      } ];
    }
    (lib.mkIf cfg.enable (lib.mkMerge [
      {
        environment.systemPackages = [ cfg.package ];
        # Exposes share/mach/skills/machctl (the agent skill for using Mach)
        # at /run/current-system/sw/share/mach.
        environment.pathsToLink = [ "/share/mach" ];
        environment.variables = lib.mkIf (cfg.stateDir != defaultStateDir) {
          MACH_HOME = cfg.stateDir;
        };
        assertions = [
          {
            assertion = cfg.menu.enable -> cfg.controller.enable;
            message = "programs.mach.menu.enable requires programs.mach.controller.enable.";
          }
          {
            assertion = managedSettings != { } -> cfg.controller.enable;
            message = "programs.mach.settings are applied through the controller; enable programs.mach.controller.";
          }
          {
            assertion = lib.hasPrefix "/" cfg.stateDir;
            message = "programs.mach.stateDir must be an absolute path.";
          }
          {
            assertion = !cfg.linuxBuilder.enable || builtins.match ".*[[:space:]#;].*" cfg.stateDir == null;
            message = "programs.mach.stateDir must not contain whitespace, #, or ; when the Linux builder is enabled.";
          }
          {
            assertion = builtins.stringLength "${cfg.stateDir}/run/machd.sock" < 104;
            message = "programs.mach.stateDir is too long for the controller's Unix socket path.";
          }
        ];
      }

      (lib.mkIf cfg.networking.enable {
        assertions = [
          {
            assertion = configuredUID != null;
            message = "programs.mach.networking.enable needs the UID of ${cfg.user}: set programs.mach.networking.uid (see `id -u`) or users.users.${cfg.user}.uid.";
          }
          {
            assertion = lib.all (network: let
              private = network.mode != "bridged";
            in
              (private
                && network.cidr != null
                && network.gateway != null
                && network.dhcp.start != null
                && network.dhcp.end != null
                && network.pool.start != null
                && network.pool.end != null
                && network.interface == null)
              || (!private && network.cidr == null && network.gateway == null
                && network.dhcp.start == null && network.dhcp.end == null
                && network.pool.start == null && network.pool.end == null
                && network.interface != null)) (lib.attrValues cfg.networking.networks);
            message = "shared and host networks require cidr, gateway, dhcp, and pool fields and forbid interface; bridged networks require interface and forbid private fields.";
          }
          {
            assertion = lib.all (network:
              network.mode == "bridged"
              || (cidr network.cidr != null
                && ipv4 network.gateway != null
                && ipv4 network.dhcp.start != null
                && ipv4 network.dhcp.end != null
                && ipv4 network.pool.start != null
                && ipv4 network.pool.end != null)) (lib.attrValues cfg.networking.networks);
            message = "shared and host network addresses must be valid IPv4 values and CIDRs.";
          }
          {
            assertion = lib.all (network:
              network.mode == "bridged" || (let
                subnet = cidr network.cidr;
                gateway = ipv4 network.gateway;
                dhcpStart = ipv4 network.dhcp.start;
                dhcpEnd = ipv4 network.dhcp.end;
                poolStart = ipv4 network.pool.start;
                poolEnd = ipv4 network.pool.end;
              in
                subnet != null && gateway != null && dhcpStart != null && dhcpEnd != null
                && poolStart != null && poolEnd != null
                && gateway >= subnet.start && gateway <= subnet.end
                && dhcpStart >= subnet.start && dhcpEnd <= subnet.end && dhcpStart <= dhcpEnd
                && poolStart >= subnet.start && poolEnd <= subnet.end && poolStart <= poolEnd
                && dhcpEnd < poolStart)) (lib.attrValues cfg.networking.networks);
            message = "shared and host DHCP and static pools must be ordered and contained in their CIDR without overlap.";
          }
          {
            assertion = lib.all (network:
              let current = cidr network.cidr; in
              network.mode == "bridged" || current == null || lib.all (other:
                other.name == network.name || other.mode == "bridged" || (let candidate = cidr other.cidr; in
                candidate == null || current.end < candidate.start || candidate.end < current.start)
              ) (lib.mapAttrsToList (name: value: value // { inherit name; }) cfg.networking.networks))
              (lib.mapAttrsToList (name: value: value // { inherit name; }) cfg.networking.networks);
            message = "shared and host network CIDRs may not overlap.";
          }
        ];
      })

      (lib.mkIf (cfg.linuxBuilder.enable && config.nix.enable) {
        nix.distributedBuilds = true;
        nix.settings.builders = "@/etc/nix/machines; @${cfg.stateDir}/linux-builder/machines";
      })

      (lib.mkIf cfg.networking.enable {
        launchd.daemons.mach-networkd.serviceConfig = {
          Label = "com.machvm.go.networkd";
          Program = machNetworkd;
          ProgramArguments = [ "${machNetworkd}" "--config" "${networkConfig}" ];
          UserName = "root";
          RunAtLoad = true;
          KeepAlive = true;
          StandardErrorPath = "/var/log/mach-networkd.log";
          StandardOutPath = "/var/log/mach-networkd.log";
        };
      })

      (lib.mkIf cfg.controller.enable {
        # launchd will not create the socket's parent directory. Settings go
        # through the controller (socket-activated on connect) so it validates
        # them; a failure warns instead of failing the switch.
        system.activationScripts.postActivation.text = ''
          install -d -m 0700 -o ${lib.escapeShellArg cfg.user} -g staff \
            ${lib.escapeShellArg cfg.stateDir} ${lib.escapeShellArg "${cfg.stateDir}/run"} ${lib.escapeShellArg "${cfg.stateDir}/logs"}
          install -m 0644 -o ${lib.escapeShellArg cfg.user} -g staff ${managedSettingsFile} ${lib.escapeShellArg "${cfg.stateDir}/nix-managed-settings"}
        ''
        + lib.concatStrings (
          lib.mapAttrsToList (name: value: ''
            if ! /usr/bin/sudo -u ${lib.escapeShellArg cfg.user} /usr/bin/env MACH_HOME=${lib.escapeShellArg cfg.stateDir} \
                ${machctl} config set ${settingKeys.${name}} ${lib.escapeShellArg (renderSetting value)} >/dev/null; then
              echo "warning: programs.mach.settings.${name}: machctl config set ${settingKeys.${name}} failed" >&2
            fi
          '') managedSettings
        );

        launchd.user.agents.mach-controller.serviceConfig = {
          Label = "com.machvm.go.controller";
          Program = machd;
          ProgramArguments = [ "machd" ];
          EnvironmentVariables = environment;
          RunAtLoad = lib.mkIf cfg.linuxBuilder.enable true;
          KeepAlive = lib.mkIf cfg.linuxBuilder.enable { SuccessfulExit = false; };
          StandardErrorPath = "${cfg.stateDir}/logs/machd.stderr.log";
          StandardOutPath = "${cfg.stateDir}/logs/machd.stderr.log";
          Sockets.Control = {
            SockPathName = "${cfg.stateDir}/run/machd.sock";
            SockPathMode = 384; # 0600
          };
        };
      })

      (lib.mkIf cfg.menu.enable {
        launchd.user.agents.mach-menu.serviceConfig = {
          Label = "com.machvm.go.menu";
          Program = machd;
          ProgramArguments = [
            "machd"
            "menu-worker"
          ];
          EnvironmentVariables = environment;
          ProcessType = "Interactive";
          RunAtLoad = true;
          KeepAlive.SuccessfulExit = false;
        };
      })
    ]))
  ];
}
