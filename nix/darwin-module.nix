# nix-darwin module for Mach. Declarative replacement for `machctl system install`:
# it installs the package and registers the same socket-activated controller job
# (and optional menu job) that internal/control/launchd.go writes, but pointing
# at the Nix store so `darwin-rebuild switch` keeps it current.
#
# Do not also run `machctl system install` or `system uninstall`: those manage
# ~/Library/LaunchAgents copies with the same labels.
{ self }:
{
  config,
  lib,
  pkgs,
  ...
}:

let
  cfg = config.programs.mach;
  machd = "${cfg.package}/libexec/mach/machd";
  defaultStateDir = "/Users/${cfg.user}/.mach";
  environment = { MACH_HOME = cfg.stateDir; } // cfg.environment;
in
{
  options.programs.mach = {
    enable = lib.mkEnableOption "Mach, Linux VMs and container integration for Apple Silicon";

    package = lib.mkOption {
      type = lib.types.package;
      default = self.packages.${pkgs.stdenv.hostPlatform.system}.default;
      defaultText = lib.literalExpression "mach.packages.\${system}.default";
      description = "The Mach package providing mach, machctl and machd.";
    };

    user = lib.mkOption {
      type = lib.types.str;
      default = config.system.primaryUser;
      defaultText = lib.literalExpression "config.system.primaryUser";
      description = "User who owns the Mach state directory and runs its launchd jobs.";
    };

    stateDir = lib.mkOption {
      type = lib.types.str;
      default = defaultStateDir;
      defaultText = lib.literalExpression ''"/Users/''${config.programs.mach.user}/.mach"'';
      example = "/Users/me/.mach-go";
      description = ''
        Mach state root (MACH_HOME). Never point Rust-era Mach (v0.15 and older)
        and this Go release at the same root. When this differs from the
        default, MACH_HOME is exported to shells so mach and machctl find it.
      '';
    };

    environment = lib.mkOption {
      type = lib.types.attrsOf lib.types.str;
      default = { };
      example = {
        MACH_DNS_ADDRESS = "127.0.0.1:38120";
        MACH_PROXY_ADDRESS = "127.0.0.1:38080";
      };
      description = ''
        Extra controller environment. Override MACH_DNS_ADDRESS (default
        127.0.0.1:5354) and MACH_PROXY_ADDRESS (default 127.0.0.1:28080) while a
        Rust Mach daemon still owns those ports.
      '';
    };

    controller.enable = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = ''
        Register the socket-activated machd controller launchd agent. mach and
        machctl need it; it is off by default so enabling the package alone
        never starts a Go controller beside an existing Rust installation.
      '';
    };

    menu.enable = lib.mkOption {
      type = lib.types.bool;
      default = false;
      description = "Run the AppKit menu bar worker at login (requires controller.enable).";
    };
  };

  config = lib.mkIf cfg.enable (lib.mkMerge [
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
          assertion = lib.hasPrefix "/" cfg.stateDir;
          message = "programs.mach.stateDir must be an absolute path.";
        }
      ];
    }

    (lib.mkIf cfg.controller.enable {
      # launchd will not create the socket's parent directory.
      system.activationScripts.postActivation.text = ''
        install -d -m 0700 -o ${lib.escapeShellArg cfg.user} -g staff \
          ${lib.escapeShellArg cfg.stateDir} ${lib.escapeShellArg "${cfg.stateDir}/run"}
      '';

      launchd.user.agents.mach-controller.serviceConfig = {
        Label = "com.machvm.go.controller";
        Program = machd;
        ProgramArguments = [ "machd" ];
        EnvironmentVariables = environment;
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
  ]);
}
