{
  description = "Mach development and release environment";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs = { self, nixpkgs }:
    let
      system = "aarch64-darwin";
      pkgs = import nixpkgs { inherit system; };
      go = pkgs.go_1_27;
      version = builtins.replaceStrings [ "\n" ] [ "" ] (builtins.readFile ./VERSION);
      mach = pkgs.buildGoModule {
        pname = "mach";
        inherit version;
        src = self;
        vendorHash = "sha256-Oh2m16ANRiy4ozi5PNspoxjeaWs4n7J0I86gIupDJfE=";
        nativeBuildInputs = [ pkgs.makeWrapper ];
        subPackages = [ "cmd/mach" "cmd/mach-agent" ];
        ldflags = [ "-s" "-w" "-X github.com/m0tay/mach/internal/version.Version=${version}" ];
        postInstall = ''
          mv $out/bin/mach $out/bin/.mach-real
          mv $out/bin/mach-agent $out/bin/.mach-agent-real
          ln -s .mach-real $out/bin/mach
          ln -s .mach-real $out/bin/machctl
          ln -s .mach-real $out/bin/machd
          ln -s .mach-agent-real $out/bin/mach-agent
        '';
      };
    in {
      packages.${system} = {
        default = mach;
        inherit mach;
      };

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
        go-version = pkgs.runCommand "mach-go-version" { nativeBuildInputs = [ go ]; } ''
          case "$(go env GOVERSION)" in
            go1.27.*) touch $out ;;
            *) echo "expected Go 1.27.x" >&2; exit 1 ;;
          esac
        '';
      };
    };
}
