{ lib, pkgs, ... }:
{
  nixpkgs.hostPlatform = "aarch64-linux";
  networking.hostName = lib.mkDefault "nixos";

  services.mach-guest = {
    enable = true;
    user = "mach";
  };

  users.users.mach = {
    isNormalUser = true;
    # No password: enter with Mach or add SSH keys here.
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
  environment.systemPackages = with pkgs; [
    git
    vim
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

  system.stateVersion = "26.11";
}
