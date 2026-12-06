cask "mach" do
  version "0.22.0"
  sha256 "6a44e54480732818597c4c4fda697e8464e8531f68d47fb1335de1d16f253518"

  url "https://github.com/m0tay/mach/releases/download/v0.22.0/mach-0.22.0-aarch64-apple-darwin.tar.gz"
  name "Mach"
  desc "Supersonic Linux virtualization & container engine for Apple Silicon"
  homepage "https://github.com/m0tay/mach"

  depends_on arch: :arm64
  depends_on macos: :sonoma

  binary "mach"
  binary "machctl"
  manpage "man/man1/mach.1"
  manpage "man/man1/machctl.1"
  bash_completion "completions/mach.bash"
  bash_completion "completions/machctl.bash"
  zsh_completion "completions/_mach"
  zsh_completion "completions/_machctl"
  fish_completion "completions/mach.fish"
  fish_completion "completions/machctl.fish"

  postflight_steps do
    run "/usr/bin/xattr", args: ["-cr", "{{staged_path}}"]
    run "/usr/bin/codesign", args: ["--force", "--entitlements", "{{staged_path}}/entitlements.plist", "--sign", "-", "{{staged_path}}/machd"]
  end

  uninstall script: {
    executable:   "#{HOMEBREW_PREFIX}/bin/machctl",
    args:         ["system", "uninstall"],
    must_succeed: false,
  }

  zap trash: [
    "~/.mach",
    "~/Mach",
  ]

  caveats <<~EOS
    Mach is installed for your Apple Silicon Mac.

    Start with: mach, machctl vm ls, machctl docker enable && machctl docker start.
    Run machctl system install for the menu and background controller.
  EOS
end
