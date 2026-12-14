#!/usr/bin/env python3
"""Pin a published NixOS guest image release in internal/control/nixos_image.go.

Usage: pin_nixos_image.py RELEASE [SHA256]

Without SHA256 the checksum is read from the release's SHA256SUMS asset with
`gh`. The release must already exist (see .github/workflows/nixos-image.yml).
"""

from __future__ import annotations

import pathlib
import re
import subprocess
import sys

SOURCE = pathlib.Path(__file__).resolve().parent.parent / "internal/control/nixos_image.go"
ASSET = "nixos-guest-aarch64.tar.xz"
RELEASE = re.compile(r"^nixos-image-[0-9]{8}(-[0-9]+)?$")
SHA256 = re.compile(r"^[0-9a-f]{64}$")


def release_checksum(release: str) -> str:
    sums = subprocess.run(
        ["gh", "release", "download", release, "--pattern", "SHA256SUMS", "--output", "-"],
        check=True, capture_output=True, text=True,
    ).stdout
    for line in sums.splitlines():
        fields = line.split()
        if len(fields) == 2 and fields[1].lstrip("*") == ASSET:
            return fields[0].lower()
    raise SystemExit(f"{release}: SHA256SUMS has no entry for {ASSET}")


def pin(source: str, release: str, checksum: str) -> str:
    if not RELEASE.match(release):
        raise SystemExit(f"release must look like nixos-image-YYYYMMDD, got {release!r}")
    if not SHA256.match(checksum):
        raise SystemExit(f"checksum must be 64 lowercase hex characters, got {checksum!r}")
    updated, releases = re.subn(r'(nixosImageRelease = ")[^"]*(")', rf"\g<1>{release}\g<2>", source)
    updated, sums = re.subn(r'(nixosImageSHA256  = ")[^"]*(")', rf"\g<1>{checksum}\g<2>", updated)
    if releases != 1 or sums != 1:
        raise SystemExit(f"{SOURCE}: expected one nixosImageRelease and one nixosImageSHA256")
    return updated


def main(argv: list[str]) -> int:
    if len(argv) not in (2, 3):
        print(__doc__.strip(), file=sys.stderr)
        return 2
    release = argv[1]
    checksum = argv[2] if len(argv) == 3 else release_checksum(release)
    SOURCE.write_text(pin(SOURCE.read_text(), release, checksum))
    print(f"pinned {release} ({checksum}) in {SOURCE.relative_to(SOURCE.parent.parent.parent)}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
