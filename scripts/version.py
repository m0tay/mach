#!/usr/bin/env python3
"""Check and synchronize Mach's canonical product version."""

from __future__ import annotations

import datetime as dt
import pathlib
import re
import sys


ROOT = pathlib.Path(__file__).resolve().parent.parent
SEMVER = re.compile(r"^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$")
MACH_PACKAGES = {
    "mach-cli",
    "mach-common",
    "mach-hypervisor",
    "mach-virtio",
    "mach-vmm",
}


def read(path: str) -> str:
    return (ROOT / path).read_text()


def write(path: str, content: str) -> None:
    (ROOT / path).write_text(content)


def canonical_version() -> str:
    version = read("VERSION").strip()
    if not SEMVER.fullmatch(version):
        raise ValueError(f"VERSION must contain X.Y.Z, found {version!r}")
    return version


def cargo_workspace_version(text: str) -> str | None:
    match = re.search(
        r"(?ms)^\[workspace\.package\]\s*.*?^version = \"([^\"]+)\"",
        text,
    )
    return match.group(1) if match else None


def lock_versions(text: str) -> dict[str, str]:
    versions: dict[str, str] = {}
    for block in re.split(r"(?=^\[\[package\]\]$)", text, flags=re.MULTILINE):
        name = re.search(r'^name = "([^"]+)"$', block, re.MULTILINE)
        version = re.search(r'^version = "([^"]+)"$', block, re.MULTILINE)
        if name and version and name.group(1) in MACH_PACKAGES:
            versions[name.group(1)] = version.group(1)
    return versions


def check() -> int:
    version = canonical_version()
    errors: list[str] = []

    cargo_version = cargo_workspace_version(read("Cargo.toml"))
    if cargo_version != version:
        errors.append(f"Cargo.toml workspace version is {cargo_version!r}, expected {version!r}")

    locked = lock_versions(read("Cargo.lock"))
    for package in sorted(MACH_PACKAGES):
        if locked.get(package) != version:
            errors.append(
                f"Cargo.lock {package} version is {locked.get(package)!r}, expected {version!r}"
            )

    for path, product in (
        ("man/man1/mach.1", "Mach"),
        ("man/man1/machctl.1", "Mach"),
    ):
        if not re.search(rf'^\.TH .* "{re.escape(product)} {re.escape(version)}" ', read(path)):
            errors.append(f"{path} header does not contain {product} {version}")

    expected_url = (
        "https://github.com/m0tay/mach/releases/download/"
        f"v{version}/mach-{version}-aarch64-apple-darwin.tar.gz"
    )
    formula = read("Formula/mach.rb")
    cask = read("Casks/mach.rb")
    if f'url "{expected_url}"' not in formula:
        errors.append("Formula/mach.rb release URL is out of sync")
    if f'version "{version}"' not in cask:
        errors.append("Casks/mach.rb version is out of sync")
    if f'url "{expected_url}"' not in cask:
        errors.append("Casks/mach.rb release URL is out of sync")

    if errors:
        for error in errors:
            print(f"error: {error}", file=sys.stderr)
        return 1
    print(f"version metadata is synchronized at {version}")
    return 0


def replace_once(text: str, pattern: str, replacement: str, path: str) -> str:
    updated, count = re.subn(pattern, replacement, text, count=1, flags=re.MULTILINE)
    if count != 1:
        raise ValueError(f"expected one version field in {path}, found {count}")
    return updated


def set_version(version: str) -> None:
    if not SEMVER.fullmatch(version):
        raise ValueError(f"version must be stable X.Y.Z SemVer, found {version!r}")

    write("VERSION", f"{version}\n")

    cargo = read("Cargo.toml")
    start = cargo.index("[workspace.package]")
    prefix, workspace = cargo[:start], cargo[start:]
    workspace = replace_once(
        workspace,
        r'^version = "[^"]+"$',
        f'version = "{version}"',
        "Cargo.toml",
    )
    write("Cargo.toml", prefix + workspace)

    lock = read("Cargo.lock")
    for package in sorted(MACH_PACKAGES):
        pattern = rf'(\[\[package\]\]\nname = "{re.escape(package)}"\nversion = ")[^"]+(\")'
        lock, count = re.subn(pattern, rf"\g<1>{version}\g<2>", lock, count=1)
        if count != 1:
            raise ValueError(f"could not update {package} in Cargo.lock")
    write("Cargo.lock", lock)

    date = dt.date.today().strftime("%B %-d, %Y")
    for path, command, product in (
        ("man/man1/mach.1", "MACH", "Mach"),
        ("man/man1/machctl.1", "MACHCTL", "Mach"),
    ):
        text = read(path)
        text = replace_once(
            text,
            rf'^\.TH {command} 1 "[^"]+" "{product} [^"]+" "([^"]+)"$',
            rf'.TH {command} 1 "{date}" "{product} {version}" "\1"',
            path,
        )
        write(path, text)

    url = (
        "https://github.com/m0tay/mach/releases/download/"
        f"v{version}/mach-{version}-aarch64-apple-darwin.tar.gz"
    )
    formula = replace_once(
        read("Formula/mach.rb"), r'^  url ".*"$', f'  url "{url}"', "Formula/mach.rb"
    )
    write("Formula/mach.rb", formula)

    cask = replace_once(
        read("Casks/mach.rb"), r'^  version ".*"$', f'  version "{version}"', "Casks/mach.rb"
    )
    cask = replace_once(cask, r'^  url ".*"$', f'  url "{url}"', "Casks/mach.rb")
    write("Casks/mach.rb", cask)
    print(f"set textual version metadata to {version}; rebuild the archive to refresh checksums")


def main() -> int:
    try:
        if len(sys.argv) == 2 and sys.argv[1] == "check":
            return check()
        if len(sys.argv) == 3 and sys.argv[1] == "set":
            set_version(sys.argv[2])
            return 0
        print("usage: scripts/version.py check | set X.Y.Z", file=sys.stderr)
        return 2
    except (OSError, ValueError) as error:
        print(f"error: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
