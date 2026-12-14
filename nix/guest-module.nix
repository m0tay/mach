# nixosModules.mach-guest: the guest's hardware-configuration.nix, off until
# services.mach-guest.enable = true.
{ lib, ... }:
{
  imports = [ ./nixos-guest/hardware-configuration.nix ];
  services.mach-guest.enable = lib.mkDefault false;
}
