"""Tests for the guest image pin script."""

from __future__ import annotations

import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import pin_guest_image as pin  # noqa: E402

ZERO = "0" * 64
SOURCES = {
    "nixos": f'const (\n\tnixosImageRelease = "nixos-image-PENDING"\n\tnixosImageSHA256  = "{ZERO}"\n)\n',
    "arch": f'const (\n\tarchImageRelease = "arch-image-PENDING"\n\tarchImageSHA256  = "{ZERO}"\n)\n',
}
SUM = "ab" * 32


class PinGuestImageTest(unittest.TestCase):
    def test_pin_rewrites_both_values(self) -> None:
        for name, source in SOURCES.items():
            image = pin.IMAGES[name]
            release = f"{image.prefix}-20261214"
            updated = pin.pin(image, source, release, SUM)
            self.assertIn(f'{image.release_const} = "{release}"', updated)
            self.assertIn(f'"{SUM}"', updated)
            self.assertNotIn(ZERO, updated)

    def test_pin_rejects_bad_input(self) -> None:
        arch = pin.IMAGES["arch"]
        for release, checksum in [("v1", SUM), ("nixos-image-20261214", SUM),
                                  ("arch-image-20261214", "AB" * 32), ("arch-image-20261214", "ab")]:
            with self.assertRaises(SystemExit):
                pin.pin(arch, SOURCES["arch"], release, checksum)
        with self.assertRaises(SystemExit):
            pin.pin(arch, "package control\n", "arch-image-20261214", SUM)

    def test_shipped_sources_are_pinnable(self) -> None:
        for name, image in pin.IMAGES.items():
            pin.pin(image, image.source.read_text(), f"{image.prefix}-20261214", SUM)

    def test_usage_rejects_unknown_image(self) -> None:
        self.assertEqual(pin.main(["pin", "fedora", "x"]), 2)


if __name__ == "__main__":
    unittest.main()
