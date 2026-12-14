{ nixpkgs }:

# Example NixOS guest for `machctl vm create nixos --image`. The disk is built
# with systemd-repart, which needs no virtual machine during the build, so it
# also works on aarch64-linux builders without KVM.
nixpkgs.lib.nixosSystem {
  modules = [
    ./nixos-guest/configuration.nix
    "${nixpkgs}/nixos/modules/image/repart.nix"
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
        guestConfigSources = {
          "flake.nix" = "${./nixos-guest/flake.nix}";
          "flake.lock" = "${../flake.lock}";
          "configuration.nix" = "${./nixos-guest/configuration.nix}";
          "hardware-configuration.nix" = "${./nixos-guest/hardware-configuration.nix}";
          "toolset.nix" = "${./nixos-guest/toolset.nix}";
        };
      in
      {
        # repart copies the store without a Nix database; register it once so
        # nix and nixos-rebuild work inside the guest.
        boot.postBootCommands = ''
          if [ -f /nix-path-registration ]; then
            ${config.nix.package.out}/bin/nix-store --load-db < /nix-path-registration
            rm -f /nix-path-registration
          fi
        '';

        # Store files are read-only; stage writable copies for repart before it
        # populates the image, so guest edits need no boot-time setup.
        system.build.image = config.image.repart.image.overrideAttrs (old: {
          preBuild = (old.preBuild or "") + ''
            mkdir -p guest-config
            ${lib.concatStringsSep "\n" (
              lib.mapAttrsToList (name: source: ''
                install -m 0644 ${source} guest-config/${name}
                substituteInPlace repart.d/20-root.conf \
                  --replace-fail "CopyFiles=${source}:/etc/nixos/${name}" "CopyFiles=$PWD/guest-config/${name}:/etc/nixos/${name}"
              '') guestConfigSources
            )}
          '';
        });

        image.repart = {
          enable = true;
          name = "nixos-guest";
          partitions = {
            "10-esp" = {
              contents = {
                "/EFI/BOOT/BOOT${lib.toUpper efiArch}.EFI".source =
                  "${config.systemd.package}/lib/systemd/boot/efi/systemd-boot${efiArch}.efi";
                # bootctl update detects an installed loader at this path.
                "/EFI/systemd/systemd-boot${efiArch}.efi".source =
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
              contents = {
                "/nix-path-registration".source = "${closure}/registration";
              }
              // lib.mapAttrs' (
                name: source: lib.nameValuePair "/etc/nixos/${name}" { inherit source; }
              ) guestConfigSources;
              repartConfig = {
                Type = "root";
                Format = "ext4";
                Label = "nixos";
                Minimize = "guess";
              };
            };
          };
        };
      }
    )
  ];
}
