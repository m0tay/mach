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
  defaultStateDir = "/Users/${cfg.user}/.mach";

  environment = {
    MACH_HOME = cfg.stateDir;
    MACH_DNS_ADDRESS = cfg.dns.listenAddress;
    MACH_PROXY_ADDRESS = cfg.proxy.listenAddress;
  }
  // cfg.environment;

  # programs.mach.settings name -> `machctl config` key.
  settingKeys = {
    bootConcurrency = "boot_concurrency";
    rosetta = "rosetta";
    restoreVms = "restore_vms";
    defaultCpus = "default_cpus";
    defaultMemoryMiB = "default_memory_mib";
    defaultDiskGiB = "default_disk_gib";
  };
  managedSettings = lib.filterAttrs (_: value: value != null) cfg.settings;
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
    };

    environment = mkOption {
      type = types.attrsOf types.str;
      default = { };
      example = {
        MACH_BOOT_CONCURRENCY = "2";
      };
      description = ''
        Extra environment for the controller and menu jobs. Entries override
        the values derived from the options above.
      '';
    };
  };

  config = lib.mkIf cfg.enable (
    lib.mkMerge [
      {
        environment.systemPackages = [ cfg.package ];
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
            assertion = builtins.stringLength "${cfg.stateDir}/run/machd.sock" < 104;
            message = "programs.mach.stateDir is too long for the controller's Unix socket path.";
          }
        ];
      }

      (lib.mkIf cfg.controller.enable {
        # launchd will not create the socket's parent directory. Settings go
        # through the controller (socket-activated on connect) so it validates
        # them; a failure warns instead of failing the switch.
        system.activationScripts.postActivation.text = ''
          install -d -m 0700 -o ${lib.escapeShellArg cfg.user} -g staff \
            ${lib.escapeShellArg cfg.stateDir} ${lib.escapeShellArg "${cfg.stateDir}/run"} ${lib.escapeShellArg "${cfg.stateDir}/logs"}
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
    ]
  );
}
