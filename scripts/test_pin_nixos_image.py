"""Tests for the NixOS image pin script."""

from __future__ import annotations

import pathlib
import sys
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import pin_nixos_image as pin  # noqa: E402

SOURCE = '''const (
	nixosImageRelease = "nixos-image-PENDING"
	nixosImageSHA256  = "0000000000000000000000000000000000000000000000000000000000000000"
)
'''
SUM = "ab" * 32


class PinNixOSImageTest(unittest.TestCase):
    def test_pin_rewrites_both_values(self) -> None:
        updated = pin.pin(SOURCE, "nixos-image-20261214", SUM)
        self.assertIn('nixosImageRelease = "nixos-image-20261214"', updated)
        self.assertIn(f'nixosImageSHA256  = "{SUM}"', updated)

    def test_pin_rejects_bad_input(self) -> None:
        for release, checksum in [("v1", SUM), ("nixos-image-20261214", "AB" * 32), ("nixos-image-20261214", "ab")]:
            with self.assertRaises(SystemExit):
                pin.pin(SOURCE, release, checksum)
        with self.assertRaises(SystemExit):
            pin.pin("package control\n", "nixos-image-20261214", SUM)

    def test_shipped_source_is_pinnable(self) -> None:
        pin.pin(pin.SOURCE.read_text(), "nixos-image-20261214", SUM)


if __name__ == "__main__":
    unittest.main()
