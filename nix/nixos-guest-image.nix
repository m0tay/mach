{ nixpkgs, mach-guest }:

let
  system = "aarch64-linux";
in
nixpkgs.lib.nixosSystem {
  inherit system;
  modules = [
    "${nixpkgs}/nixos/modules/image/images.nix"
    mach-guest
    ({ ... }: {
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
        device = "/dev/disk/by-label/nixos";
        fsType = "ext4";
      };
      system.stateVersion = "26.11";
    })
  ];
}
