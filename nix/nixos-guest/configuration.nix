{ lib, ... }:
{
  imports = [
    ./hardware-configuration.nix
    ./toolset.nix
  ];

  networking.hostName = lib.mkDefault "nixos";

  system.stateVersion = "26.11";
}
