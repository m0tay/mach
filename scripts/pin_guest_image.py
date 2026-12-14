#!/usr/bin/env python3
"""Pin a published Mach guest image release (NixOS or Arch Linux ARM).

Usage: pin_guest_image.py nixos|arch RELEASE [SHA256]

Rewrites the release and checksum constants in internal/control/nixos_image.go
or internal/control/arch_image.go. Without SHA256 the checksum is read from the
release's SHA256SUMS asset with `gh`. The release must already exist (see
.github/workflows/nixos-image.yml and .github/workflows/arch-image.yml).
"""

from __future__ import annotations

import pathlib
import re
import subprocess
import sys
from dataclasses import dataclass

ROOT = pathlib.Path(__file__).resolve().parent.parent
SHA256 = re.compile(r"^[0-9a-f]{64}$")


@dataclass(frozen=True)
class Image:
    source: pathlib.Path
    asset: str
    prefix: str  # release tag prefix, e.g. nixos-image
    release_const: str
    sha_const: str

    @property
    def release_re(self) -> re.Pattern[str]:
        return re.compile(rf"^{re.escape(self.prefix)}-[0-9]{{8}}(-[0-9]+)?$")


IMAGES = {
    "nixos": Image(ROOT / "internal/control/nixos_image.go", "nixos-guest-aarch64.tar.xz",
                   "nixos-image", "nixosImageRelease", "nixosImageSHA256"),
    "arch": Image(ROOT / "internal/control/arch_image.go", "arch-aarch64.tar.xz",
                  "arch-image", "archImageRelease", "archImageSHA256"),
}


def release_checksum(image: Image, release: str) -> str:
    sums = subprocess.run(
        ["gh", "release", "download", release, "--pattern", "SHA256SUMS", "--output", "-"],
        check=True, capture_output=True, text=True,
    ).stdout
    for line in sums.splitlines():
        fields = line.split()
        if len(fields) == 2 and fields[1].lstrip("*") == image.asset:
            return fields[0].lower()
    raise SystemExit(f"{release}: SHA256SUMS has no entry for {image.asset}")


def pin(image: Image, source: str, release: str, checksum: str) -> str:
    if not image.release_re.match(release):
        raise SystemExit(f"release must look like {image.prefix}-YYYYMMDD, got {release!r}")
    if not SHA256.match(checksum):
        raise SystemExit(f"checksum must be 64 lowercase hex characters, got {checksum!r}")
    updated, releases = re.subn(rf'({image.release_const} += ")[^"]*(")', rf"\g<1>{release}\g<2>", source)
    updated, sums = re.subn(rf'({image.sha_const} += ")[^"]*(")', rf"\g<1>{checksum}\g<2>", updated)
    if releases != 1 or sums != 1:
        raise SystemExit(f"{image.source}: expected one {image.release_const} and one {image.sha_const}")
    return updated


def main(argv: list[str]) -> int:
    if len(argv) not in (3, 4) or argv[1] not in IMAGES:
        print(__doc__.strip(), file=sys.stderr)
        return 2
    image = IMAGES[argv[1]]
    release = argv[2]
    checksum = argv[3] if len(argv) == 4 else release_checksum(image, release)
    image.source.write_text(pin(image, image.source.read_text(), release, checksum))
    print(f"pinned {release} ({checksum}) in {image.source.relative_to(ROOT)}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
