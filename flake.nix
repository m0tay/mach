{
  description = "Mach development and release environment";

  inputs.nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";

  outputs = { self, nixpkgs }:
    let
      system = "aarch64-darwin";
      pkgs = import nixpkgs { inherit system; };
      go = pkgs.go_1_27;
      version = builtins.replaceStrings [ "\n" ] [ "" ] (builtins.readFile ./VERSION);
      versionFlag = "-X github.com/m0tay/mach/internal/version.Version=${version}";
      mach = pkgs.buildGoModule {
        pname = "mach";
        inherit version;
        src = self;
        vendorHash = "sha256-9Qte44lpRN3XzBOBJlHHH/6fHTdjPq8lHAjtgIWWI6g=";
        nativeBuildInputs = [ pkgs.makeWrapper ];
        subPackages = [ "cmd/mach" ];
        ldflags = [ "-s" "-w" versionFlag ];
        postBuild = ''
          GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath \
            -ldflags="-s -w ${versionFlag}" -o mach-agent-linux-arm64 ./cmd/mach-agent
        '';
        postInstall = ''
          mv $out/bin/mach $out/bin/.mach-real
          install -m 0755 mach-agent-linux-arm64 $out/bin/mach-agent
          ln -s .mach-real $out/bin/mach
          ln -s .mach-real $out/bin/machctl
          ln -s .mach-real $out/bin/machd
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
