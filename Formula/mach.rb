class Mach < Formula
  desc "Supersonic Linux virtualization & container engine for Apple Silicon"
  homepage "https://github.com/m0tay/mach"
  url "https://github.com/m0tay/mach/releases/download/v0.26.0/mach-0.26.0-aarch64-apple-darwin.tar.gz"
  sha256 "1c4967d188634239627f08432d6c0ae3388625f96c0a7505d2ee4429228659a0"
  license "MIT"

  depends_on arch: :arm64
  depends_on :macos

  def install
    # Strip quarantine before anything moves.
    system "/usr/bin/xattr", "-cr", "."

    # machd and mach-agent must stay together: the controller locates the
    # guest agent beside the resolved machd executable.
    libexec.install "machd", "mach-agent"
    bin.install_symlink libexec/"machd" => "mach"
    bin.install_symlink libexec/"machd" => "machctl"

    (pkgshare/"assets").install Dir["assets/*"]
    pkgshare.install "entitlements.plist"

    # Sign with the Virtualization entitlements.
    system "/usr/bin/codesign", "--force", "--entitlements", pkgshare/"entitlements.plist",
           "--sign", "-", libexec/"machd"

    man1.install "man/man1/mach.1", "man/man1/machctl.1"

    bash_completion.install "completions/machctl.bash" => "machctl"
    bash_completion.install "completions/mach.bash" => "mach"
    zsh_completion.install "completions/_machctl"
    zsh_completion.install "completions/_mach"
    fish_completion.install "completions/machctl.fish"
    fish_completion.install "completions/mach.fish"
  end

  def caveats
    <<~EOS
      Mach is installed for your Apple Silicon Mac.

      Quickstart:
        Open a Linux shell:            mach
        Run Linux commands:            mach uname -a
        List virtual machines:         machctl vm ls
        Start Docker:                  machctl docker enable && machctl docker start
        Menu and background controller: machctl system install
        Resolve mach.local names:      machctl dns enable

      Remove the per-user controller before uninstalling:
        machctl system uninstall
        brew uninstall mach
    EOS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/machctl version")
  end
end
