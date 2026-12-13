{ nixpkgs, mach-guest }:

# Example NixOS guest for `machctl vm create nixos --image`. The disk is built
# with systemd-repart, which needs no virtual machine during the build, so it
# also works on aarch64-linux builders without KVM.
nixpkgs.lib.nixosSystem {
  modules = [
    { nixpkgs.hostPlatform = "aarch64-linux"; }
    "${nixpkgs}/nixos/modules/image/repart.nix"
    mach-guest
    (
      {
        config,
        lib,
        pkgs,
        ...
      }:
      let
        efiArch = config.nixpkgs.hostPlatform.efiArch;
        closure = pkgs.closureInfo { rootPaths = [ config.system.build.toplevel ]; };
      in
      {
        services.mach-guest = {
          enable = true;
          user = "mach";
        };

        users.users.mach = {
          isNormalUser = true;
          # No password: reach the guest through `mach -m NAME` (the agent runs
          # commands as this user) or add SSH keys in your own configuration.
          extraGroups = [ "wheel" ];
        };
        security.sudo.wheelNeedsPassword = false;
        services.openssh = {
          enable = true;
          settings.PasswordAuthentication = false;
        };
        nix.settings.experimental-features = [
          "nix-command"
          "flakes"
        ];

        fileSystems."/" = {
          device = "/dev/disk/by-partlabel/nixos";
          fsType = "ext4";
          autoResize = true;
        };
        fileSystems."/boot" = {
          device = "/dev/disk/by-partlabel/ESP";
          fsType = "vfat";
          options = [ "umask=0077" ];
        };

        # repart copies the store without a Nix database; register it once so
        # nix and nixos-rebuild work inside the guest.
        boot.postBootCommands = ''
          if [ -f /nix-path-registration ]; then
            ${config.nix.package.out}/bin/nix-store --load-db < /nix-path-registration
            rm -f /nix-path-registration
          fi
        '';

        image.repart = {
          enable = true;
          name = "nixos-guest";
          partitions = {
            "10-esp" = {
              contents = {
                "/EFI/BOOT/BOOT${lib.toUpper efiArch}.EFI".source =
                  "${config.systemd.package}/lib/systemd/boot/efi/systemd-boot${efiArch}.efi";
                "/EFI/Linux/${config.system.boot.loader.ukiFile}".source =
                  "${config.system.build.uki}/${config.system.boot.loader.ukiFile}";
              };
              repartConfig = {
                Type = "esp";
                Format = "vfat";
                Label = "ESP";
                SizeMinBytes = "256M";
              };
            };
            "20-root" = {
              storePaths = [ config.system.build.toplevel ];
              contents."/nix-path-registration".source = "${closure}/registration";
              repartConfig = {
                Type = "root";
                Format = "ext4";
                Label = "nixos";
                Minimize = "guess";
              };
            };
          };
        };

        system.stateVersion = "26.11";
      }
    )
  ];
}
