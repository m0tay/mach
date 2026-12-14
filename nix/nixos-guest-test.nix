{
  nixosGuest,
  nixpkgs,
  pkgs,
}:

let
  guestFlake = import ./nixos-guest/flake.nix;
  imageFlake = import ../flake.nix;
  guestConfigurations = (guestFlake.outputs { inherit nixpkgs; }).nixosConfigurations;
  imageConfig = nixosGuest.config;
  guestNixos = guestConfigurations.${imageConfig.networking.hostName};
  guestSystem = guestNixos.config;
  guestLock = builtins.fromJSON (builtins.readFile ../flake.lock);
  guestLockInputs = guestLock.nodes.${guestLock.root}.inputs;
  lockedNixpkgs = guestLock.nodes.${guestLockInputs.nixpkgs}.locked;
  customImage = nixosGuest.extendModules { modules = [ { networking.hostName = "dev"; } ]; };
  rootContents = imageConfig.image.repart.partitions."20-root".contents;
  guestSources = {
    "flake.nix" = "${./nixos-guest/flake.nix}";
    "flake.lock" = "${../flake.lock}";
    "configuration.nix" = "${./nixos-guest/configuration.nix}";
    "hardware-configuration.nix" = "${./nixos-guest/hardware-configuration.nix}";
    "toolset.nix" = "${./nixos-guest/toolset.nix}";
  };

  moduleOnly = nixpkgs.lib.nixosSystem {
    modules = [
      ./guest-module.nix
      {
        services.mach-guest.enable = true;
        system.stateVersion = "26.11";
      }
    ];
  };
  moduleOnlyConfig = moduleOnly.config;
  moduleOff = nixpkgs.lib.nixosSystem {
    modules = [
      ./guest-module.nix
      {
        nixpkgs.hostPlatform = "aarch64-linux";
        system.stateVersion = "26.11";
      }
    ];
  };
  guestPackageNames = map (p: p.pname or p.name) guestSystem.environment.systemPackages;
  existingUser = nixpkgs.lib.nixosSystem {
    modules = [
      ./guest-module.nix
      {
        services.mach-guest = {
          enable = true;
          user = "you";
        };
        users.users.you = {
          isNormalUser = true;
          extraGroups = [ "docker" ];
        };
        system.stateVersion = "26.11";
      }
    ];
  };

  same =
    label: left: right:
    if left == right then true else throw "${label} differs between guest flake and image";

  checks = [
    (same "guest flake inputs" (builtins.attrNames guestFlake.inputs) [ "nixpkgs" ])
    (same "guest nixpkgs declaration" guestFlake.inputs.nixpkgs imageFlake.inputs.nixpkgs)
    (same "guest lock inputs" (builtins.attrNames guestLockInputs) (
      builtins.attrNames guestFlake.inputs
    ))
    (same "guest flake nixpkgs revision" lockedNixpkgs.rev nixpkgs.sourceInfo.rev)
    (same "guest flake nixpkgs nar hash" lockedNixpkgs.narHash nixpkgs.sourceInfo.narHash)
    (same "guest and image host platform" guestSystem.nixpkgs.hostPlatform.system
      imageConfig.nixpkgs.hostPlatform.system
    )
    (same "guest and image hostname" guestSystem.networking.hostName imageConfig.networking.hostName)
    (same "guest and image root filesystem" guestSystem.fileSystems."/" imageConfig.fileSystems."/")
    (same "guest and image EFI filesystem" guestSystem.fileSystems."/boot"
      imageConfig.fileSystems."/boot"
    )
    (same "guest and image agent configuration" guestSystem.services.mach-guest
      imageConfig.services.mach-guest
    )
    (same "guest and image bootloader" guestSystem.boot.loader.systemd-boot.enable
      imageConfig.boot.loader.systemd-boot.enable
    )
    (same "guest and image EFI variable setting" guestSystem.boot.loader.efi.canTouchEfiVariables
      imageConfig.boot.loader.efi.canTouchEfiVariables
    )
    (same "guest and image initrd modules" guestSystem.boot.initrd.availableKernelModules
      imageConfig.boot.initrd.availableKernelModules
    )
    (same "guest and image kernel parameters" guestSystem.boot.kernelParams
      imageConfig.boot.kernelParams
    )
    (same "guest and image DHCP identity"
      guestSystem.systemd.network.networks."10-mach".dhcpV4Config.ClientIdentifier
      imageConfig.systemd.network.networks."10-mach".dhcpV4Config.ClientIdentifier
    )
    (same "guest and image optional Users share" guestSystem.fileSystems."/Users"
      imageConfig.fileSystems."/Users"
    )
    (same "guest and image cidata agent command"
      guestSystem.systemd.services.mach-agent.serviceConfig.ExecStart
      imageConfig.systemd.services.mach-agent.serviceConfig.ExecStart
    )
    (same "guest and image cidata agent start dependencies"
      guestSystem.systemd.services.mach-agent.after
      imageConfig.systemd.services.mach-agent.after
    )
    (same "guest and image Rosetta preflight"
      guestSystem.systemd.services.mach-agent.serviceConfig.ExecStartPre
      imageConfig.systemd.services.mach-agent.serviceConfig.ExecStartPre
    )
    (same "guest flake default output" guestConfigurations.default.config.system.build.toplevel.drvPath
      guestSystem.system.build.toplevel.drvPath
    )
    (same "example hostname override" customImage.config.networking.hostName "dev")
    (same "guest and image base packages" (map (p: p.name) guestSystem.environment.systemPackages) (
      map (p: p.name) imageConfig.environment.systemPackages
    ))
    (same "module-only default user" moduleOnlyConfig.services.mach-guest.user "mach")
    (same "module-only user is a wheel user"
      [
        moduleOnlyConfig.users.users.mach.isNormalUser
        moduleOnlyConfig.users.users.mach.extraGroups
      ]
      [
        true
        [ "wheel" ]
      ]
    )
    (same "module-only passwordless sudo" moduleOnlyConfig.security.sudo.wheelNeedsPassword false)
    (same "module-only flakes" moduleOnlyConfig.nix.settings.experimental-features [
      "nix-command"
      "flakes"
    ])
    (same "module-only root filesystem" moduleOnlyConfig.fileSystems."/".device
      "/dev/disk/by-partlabel/nixos"
    )
    (same "module-only EFI filesystem" moduleOnlyConfig.fileSystems."/boot".device
      "/dev/disk/by-partlabel/ESP"
    )
    (same "module-only host platform" moduleOnlyConfig.nixpkgs.hostPlatform.system "aarch64-linux")
    (same "module-only OpenSSH stays off" moduleOnlyConfig.services.openssh.enable false)
    (same "existing user is not duplicated" (builtins.attrNames (
      pkgs.lib.filterAttrs (_: u: u.isNormalUser) existingUser.config.users.users
    )) [ "you" ])
    (same "existing user keeps its groups" existingUser.config.users.users.you.extraGroups [ "docker" ])
    (same "module import stays off until enabled" moduleOff.config.services.mach-guest.enable false)
    (same "module off creates no mach user" (moduleOff.config.users.users ? mach) false)
    (same "guest default editor is Neovim" guestSystem.programs.neovim.defaultEditor true)
    (same "guest toolset" (builtins.all (n: builtins.elem n guestPackageNames) [
      "curl"
      "git"
      "ripgrep"
      "fd"
      "jq"
    ]) true)
    (same "guest flake excludes image-only repart module" (guestNixos.options.image ? repart) false)
  ]
  ++ pkgs.lib.mapAttrsToList (
    name: source: same "image copy source for ${name}" rootContents."/etc/nixos/${name}".source source
  ) guestSources;
in
assert builtins.all (x: x) checks;
pkgs.runCommand "mach-nixos-guest-eval-check" { } ''
  touch "$out"
''
