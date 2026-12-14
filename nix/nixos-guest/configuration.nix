{ lib, pkgs, ... }:
{
  imports = [ ./mach-guest.nix ];
  services.mach-guest.enable = true; # disk, boot, network, the Mach agent

  networking.hostName = lib.mkDefault "nixos";
  environment.systemPackages = with pkgs; [
    vim
    git
  ];

  system.stateVersion = "26.11";
}
