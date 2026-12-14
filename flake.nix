{
  description = "Mach: Linux VMs and container integration for Apple Silicon";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs =
    { self, nixpkgs }:
    let
      system = "aarch64-darwin";
      pkgs = import nixpkgs { inherit system; };
      go = pkgs.go_1_27;
      version = builtins.replaceStrings [ "\n" ] [ "" ] (builtins.readFile ./VERSION);
      # Refresh when imports change: nix-check reports the expected hash.
      vendorHash = "sha256-Q3jm20jKBqZucalcWeY2lxuR8Sx8HUkbXE9xIk5kWDM=";
      machFor =
        p:
        p.callPackage ./nix/package.nix {
          src = self;
          inherit version vendorHash;
        };
      mach = machFor pkgs;
      nixosGuest = import ./nix/nixos-guest-image.nix {
        inherit nixpkgs;
        mach-guest = self.nixosModules.mach-guest;
      };
      nixosGuestCheck =
        checkPkgs:
        import ./nix/nixos-guest-test.nix {
          inherit nixpkgs nixosGuest;
          pkgs = checkPkgs;
        };
    in
    {
      overlays.default = final: prev: { mach = machFor final; };

      darwinModules.default = import ./nix/darwin-module.nix { inherit self; };
      darwinModules.mach = self.darwinModules.default;

      nixosModules.mach-guest = import ./nix/guest-module.nix;
      nixosModules.default = self.nixosModules.mach-guest;
      nixosConfigurations.nixos-guest-example = nixosGuest;

      packages.${system} = {
        default = mach;
        inherit mach;
      };

      packages.aarch64-linux.nixos-guest-image = nixosGuest.config.system.build.image;

      apps.${system}.default = {
        type = "app";
        program = "${mach}/bin/mach";
      };

      devShells.${system}.default = pkgs.mkShell {
        packages = with pkgs; [
          go
          gopls
          golangci-lint
          gotestsum
          govulncheck
          protobuf
          buf
          protoc-gen-go
          protoc-gen-go-grpc
          just
          shellcheck
          python3
        ];
        shellHook = ''
          actual="$(${go}/bin/go env GOVERSION)"
          case "$actual" in
            go1.27.*) ;;
            *) echo "Mach requires Go 1.27.x, found $actual" >&2; return 1 ;;
          esac
        '';
      };

      formatter.${system} = pkgs.nixfmt-rfc-style;

      checks.${system} = {
        build = mach;
        network-module = import ./nix/network-module-test.nix { inherit self pkgs; };
        nixos-guest-config = nixosGuestCheck pkgs;
        go-version = pkgs.runCommand "mach-go-version" { nativeBuildInputs = [ go ]; } ''
          case "$(go env GOVERSION)" in
            go1.27.*) touch $out ;;
            *) echo "expected Go 1.27.x" >&2; exit 1 ;;
          esac
        '';
      };
      checks.aarch64-linux.nixos-guest-config = nixosGuestCheck nixosGuest.pkgs;
    };
}
