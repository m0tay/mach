{
  description = "Mach NixOS guest configuration";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs = { nixpkgs, ... }: {
    nixosConfigurations = rec {
      nixos = nixpkgs.lib.nixosSystem {
        modules = [
          ./guest-module.nix
          ./configuration.nix
        ];
      };
      default = nixos;
    };
  };
}
