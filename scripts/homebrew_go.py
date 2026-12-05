#!/usr/bin/env python3
"""Render Homebrew formula and cask definitions for the Go release archive."""

from __future__ import annotations

import argparse
import hashlib
import pathlib
import re
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import check_go_release_archive as checker

DESC = "Supersonic Linux virtualization & container engine for Apple Silicon"
HOMEPAGE = "https://github.com/m0tay/mach"
VERSION_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+$")

FORMULA = '''class Mach < Formula
  desc "@DESC@"
  homepage "@HOMEPAGE@"
  url "@URL@"
  sha256 "@SHA@"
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
'''

CASK = '''cask "mach" do
  version "@VERSION@"
  sha256 "@SHA@"

  url "@URL@"
  name "Mach"
  desc "@DESC@"
  homepage "@HOMEPAGE@"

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
'''


def sha256(path: pathlib.Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for chunk in iter(lambda: source.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def fill(template: str, values: dict[str, str]) -> str:
    for key, value in values.items():
        template = template.replace(f"@{key}@", value)
    return template


def render(archive: pathlib.Path, version: str, url: str) -> tuple[str, str]:
    if not VERSION_RE.match(version):
        raise ValueError(f"version must be stable SemVer X.Y.Z: {version!r}")
    if not url.startswith("https://") or any(c in url for c in '"\\#\n '):
        raise ValueError(f"url must be a plain https URL: {url!r}")
    checker.validate_archive(archive)
    values = {
        "DESC": DESC,
        "HOMEPAGE": HOMEPAGE,
        "URL": url,
        "SHA": sha256(archive),
        "VERSION": version,
    }
    return fill(FORMULA, values), fill(CASK, values)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command", required=True)
    r = sub.add_parser("render", help="validate an archive and write both definitions")
    r.add_argument("--archive", type=pathlib.Path, required=True)
    r.add_argument("--version", required=True)
    r.add_argument("--url", required=True)
    r.add_argument("--formula", type=pathlib.Path, required=True)
    r.add_argument("--cask", type=pathlib.Path, required=True)
    args = parser.parse_args(argv)
    try:
        formula, cask = render(args.archive, args.version, args.url)
    except (checker.ArchiveError, ValueError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 1
    args.formula.write_text(formula)
    args.cask.write_text(cask)
    print(f"Rendered {args.formula} and {args.cask} (sha256 {sha256(args.archive)})")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
