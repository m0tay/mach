{ self, pkgs }:

let
  lib = pkgs.lib;
  module = import ./darwin-module.nix { inherit self; };
  testPackage = pkgs.runCommand "mach-network-module-test-package" { } ''
    mkdir -p $out/bin $out/libexec/mach
  '';

  stub = { config, ... }: {
    options = {
      nix.enable = lib.mkOption { type = lib.types.bool; default = true; };
      nix.distributedBuilds = lib.mkOption { type = lib.types.bool; default = if config.nix.enable then false else throw "unmanaged nix.distributedBuilds was accessed"; };
      nix.settings = lib.mkOption { type = lib.types.attrsOf lib.types.anything; default = if config.nix.enable then { } else throw "unmanaged nix.settings was accessed"; };
      assertions = lib.mkOption {
        type = lib.types.listOf lib.types.unspecified;
        default = [ ];
      };
      system.primaryUser = lib.mkOption {
        type = lib.types.str;
        default = "alice";
      };
      users.users = lib.mkOption {
        type = lib.types.attrsOf (lib.types.submodule {
          options.uid = lib.mkOption {
            type = lib.types.nullOr lib.types.int;
            default = null;
          };
        });
        default = { };
      };
      environment.systemPackages = lib.mkOption {
        type = lib.types.listOf lib.types.package;
        default = [ ];
      };
      environment.variables = lib.mkOption {
        type = lib.types.attrsOf lib.types.str;
        default = { };
      };
      environment.pathsToLink = lib.mkOption {
        type = lib.types.listOf lib.types.str;
        default = [ ];
      };
      system.activationScripts = lib.mkOption {
        type = lib.types.attrsOf (lib.types.submodule {
          options.postActivation.text = lib.mkOption {
            type = lib.types.lines;
            default = "";
          };
        });
        default = { };
      };
      launchd.user.agents = lib.mkOption {
        type = lib.types.attrsOf lib.types.anything;
        default = { };
      };
      launchd.daemons = lib.mkOption {
        type = lib.types.attrsOf lib.types.anything;
        default = { };
      };
    };
  };

  base = {
    programs.mach = {
      enable = true;
      package = testPackage;
      user = "alice";
      networking = {
        enable = true;
        networks = {
          dev = {
            mode = "shared";
            cidr = "192.168.106.0/24";
            gateway = "192.168.106.1";
            dhcp.start = "192.168.106.2";
            dhcp.end = "192.168.106.99";
            pool.start = "192.168.106.100";
            pool.end = "192.168.106.254";
          };
          lan = {
            mode = "bridged";
            interface = "en0";
          };
        };
      };
    };
    users.users.alice.uid = 501;
  };

  evaluate = extra: lib.evalModules {
    modules = [ stub module extra { _module.args.pkgs = pkgs; } ];
  };

  good = evaluate base;
  goodAssertions = lib.all (assertion: assertion.assertion) good.config.assertions;
  goodConfig = builtins.fromJSON (builtins.readFile (builtins.elemAt good.config.launchd.daemons.mach-networkd.serviceConfig.ProgramArguments 2));
  goodDaemon = good.config.launchd.daemons.mach-networkd.serviceConfig;
  disabled = evaluate {
    programs.mach.enable = true;
    programs.mach.package = testPackage;
    programs.mach.networking.enable = false;
  };
  bad = extra: builtins.tryEval (let
    evaluated = evaluate (lib.recursiveUpdate base extra);
  in
    builtins.deepSeq evaluated.config.assertions
      (lib.all (assertion: assertion.assertion) evaluated.config.assertions));
  # A bad network is rejected when evaluation throws or any assertion fails.
  rejected = extra: let result = bad extra; in !(result.success && result.value);

  builder = evaluate {
    programs.mach.enable = true;
    programs.mach.package = testPackage;
    programs.mach.linuxBuilder.enable = true;
    programs.mach.stateDir = "/Users/alice/mach-alt";
    programs.mach.environment.MACH_LINUX_BUILDER = "0";
  };
  unmanaged = evaluate {
    nix.enable = false;
    programs.mach.enable = true;
    programs.mach.package = testPackage;
    programs.mach.linuxBuilder.enable = true;
  };
  invalidBuilder = extra: let
    evaluated = evaluate (lib.recursiveUpdate {
      programs.mach.enable = true;
      programs.mach.package = testPackage;
      programs.mach.linuxBuilder.enable = true;
    } extra);
  in !(lib.all (entry: entry.assertion) evaluated.config.assertions);

  checks = [
    (!disabled.config.nix.distributedBuilds)
    (!(disabled.config.nix.settings ? builders))
    (!(disabled.config.launchd.user.agents.mach-controller.serviceConfig ? RunAtLoad))
    (!(disabled.config.launchd.user.agents.mach-controller.serviceConfig ? KeepAlive))
    (!(disabled.config.launchd.user.agents.mach-controller.serviceConfig.EnvironmentVariables ? MACH_LINUX_BUILDER))
    (builder.config.launchd.user.agents.mach-controller.serviceConfig.RunAtLoad)
    (!builder.config.launchd.user.agents.mach-controller.serviceConfig.KeepAlive.SuccessfulExit)
    (builder.config.launchd.user.agents.mach-controller.serviceConfig.EnvironmentVariables.MACH_LINUX_BUILDER == "1")
    (builder.config.nix.distributedBuilds)
    (builder.config.nix.settings.builders == "@/etc/nix/machines; @/Users/alice/mach-alt/linux-builder/machines")
    (unmanaged.config.launchd.user.agents.mach-controller.serviceConfig.RunAtLoad)
    (invalidBuilder { programs.mach.enable = false; })
    (invalidBuilder { programs.mach.controller.enable = false; programs.mach.menu.enable = false; })
    (invalidBuilder { programs.mach.stateDir = "/Users/alice/a b"; })
    (invalidBuilder { programs.mach.stateDir = "/Users/alice/a#b"; })
    (invalidBuilder { programs.mach.stateDir = "/Users/alice/a;b"; })
    goodAssertions
    # The machctl agent skill is linked into /run/current-system/sw/share/mach.
    (lib.elem "/share/mach" good.config.environment.pathsToLink)
    (goodDaemon.UserName == "root")
    (lib.all builtins.isString goodDaemon.ProgramArguments)
    (goodDaemon.RunAtLoad && goodDaemon.KeepAlive)
    (goodDaemon.ProgramArguments == [ goodDaemon.Program "--config" (builtins.elemAt goodDaemon.ProgramArguments 2) ])
    (good.config.launchd.user.agents.mach-controller.serviceConfig.EnvironmentVariables.MACH_NETWORK_SOCKET == "/var/run/mach-network/501/control.sock")
    (!(good.config.launchd.user.agents ? mach-networkd))
    (goodConfig.version == 1 && goodConfig.uid == 501)
    (goodConfig.socket == "/var/run/mach-network/501/control.sock")
    (builtins.length goodConfig.networks == 2)
    ((builtins.elemAt goodConfig.networks 0).dhcp.start == "192.168.106.2")
    ((builtins.elemAt goodConfig.networks 1).interface == "en0")
    (disabled.config.launchd.daemons == { })
    ((builtins.fromJSON (builtins.readFile (builtins.elemAt (evaluate (lib.recursiveUpdate base {
      users.users.alice.uid = null;
      programs.mach.networking.uid = 777;
    })).config.launchd.daemons.mach-networkd.serviceConfig.ProgramArguments 2))).uid == 777)
    (rejected { users.users.alice.uid = null; })
    (rejected { programs.mach.networking.networks.bad = { mode = "bridged"; }; })
    (rejected { programs.mach.networking.networks.bad = {
      mode = "shared";
      cidr = "192.168.10.0/24";
      gateway = "192.168.10.1";
      dhcp.start = "192.168.10.2";
      dhcp.end = "192.168.10.20";
      pool.start = "192.168.10.15";
      pool.end = "192.168.10.30";
    }; })
    (rejected { programs.mach.networking.networks.other = {
      mode = "shared";
      cidr = "192.168.106.128/25";
      gateway = "192.168.106.129";
      dhcp.start = "192.168.106.130";
      dhcp.end = "192.168.106.140";
      pool.start = "192.168.106.141";
      pool.end = "192.168.106.200";
    }; })
  ];
in
assert lib.all (value: value) checks;
pkgs.runCommand "mach-network-module-test" { } ''
  touch $out
''
