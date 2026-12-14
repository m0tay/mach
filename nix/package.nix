# Mach as a Nix package. Callable with pkgs.callPackage; the flake's overlay and
# packages.aarch64-darwin.default both use it.
#
# Layout mirrors the signed release archive, using the .mach-real convention
# that internal/control/launchd.go accepts for launchd registration:
#   libexec/mach/.mach-real   signed machd (entitlements: virtualization, hypervisor)
#   libexec/mach/machd        -> .mach-real
#   libexec/mach/mach-agent   static Linux arm64 guest agent, found beside machd
#   bin/{mach,machctl,machd}  -> ../libexec/mach/.mach-real (dispatch on argv[0])
{
  lib,
  buildGoModule,
  go_1_27,
  darwin,
  installShellFiles,
  file,
  src,
  version,
  vendorHash,
}:

(buildGoModule.override { go = go_1_27; }) {
  pname = "mach";
  inherit src version vendorHash;

  subPackages = [ "cmd/mach" "cmd/mach-networkd" ];
  env.CGO_ENABLED = 0;
  ldflags = [
    "-s"
    "-w"
    "-X github.com/m0tay/mach/internal/version.Version=${version}"
  ];

  nativeBuildInputs = [
    darwin.sigtool
    installShellFiles
  ];

  postBuild = ''
    GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath \
      -ldflags="''${ldflags[*]}" -o mach-agent-linux-arm64 ./cmd/mach-agent
  '';

  # The Go tests need a real VM host, Unix-socket-friendly TMPDIR, and Apple
  # frameworks; they run through `just test`, not in the Nix sandbox.
  doCheck = false;

  # Stripping would invalidate the code signature and touch the Linux ELF.
  dontStrip = true;

  postInstall = ''
    install -d $out/libexec/mach
    mv $out/bin/mach $out/libexec/mach/.mach-real
    mv $out/bin/mach-networkd $out/libexec/mach/mach-networkd
    install -m 0755 mach-agent-linux-arm64 $out/libexec/mach/mach-agent
    ln -s .mach-real $out/libexec/mach/machd
    for name in mach machctl machd; do
      ln -s ../libexec/mach/.mach-real $out/bin/$name
    done

    installManPage man/man1/mach.1 man/man1/machctl.1
    for shell in bash zsh fish; do
      $out/bin/machctl completion $shell > machctl.$shell
    done
    installShellCompletion --cmd machctl \
      --bash machctl.bash --zsh machctl.zsh --fish machctl.fish
    installShellCompletion --cmd mach \
      --bash machctl.bash --zsh machctl.zsh --fish machctl.fish

    install -Dm0644 -t $out/share/mach/assets assets/*.png
    install -d $out/share/mach/skills
    cp -R skills/machctl $out/share/mach/skills/
  '';

  # Virtualization.framework refuses unentitled processes; sign last so no
  # later fixup step changes the binary.
  postFixup = ''
    codesign --force --timestamp=none --generate-entitlement-der \
      --entitlements ${../entitlements.plist} --sign - $out/libexec/mach/.mach-real
  '';

  doInstallCheck = true;
  nativeInstallCheckInputs = [ file ];
  installCheckPhase = ''
    runHook preInstallCheck
    $out/bin/mach --version | grep -Fx "mach ${version}"
    $out/bin/machctl --version | grep -Fx "machctl ${version}"
    file -b $out/libexec/mach/mach-agent | grep -q "ELF 64-bit LSB executable, ARM aarch64"
    runHook postInstallCheck
  '';

  meta = {
    description = "Linux VMs and container integration for Apple Silicon";
    homepage = "https://github.com/m0tay/mach";
    license = lib.licenses.mit;
    platforms = [ "aarch64-darwin" ];
    mainProgram = "mach";
  };
}
