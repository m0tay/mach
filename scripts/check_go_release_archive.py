#!/usr/bin/env python3
"""Validate the portable Go release archive without extracting it."""

from __future__ import annotations

import argparse
import pathlib
import sys
import tarfile


REQUIRED_FILES = {
    "machd",
    "mach-agent",
    "entitlements.plist",
    "man/man1/mach.1",
    "man/man1/machctl.1",
    "completions/machctl.bash",
    "completions/machctl.fish",
    "completions/mach.bash",
    "completions/_mach",
    "completions/_machctl",
    "completions/mach.fish",
    "skills/machctl/SKILL.md",
}
REQUIRED_LINKS = {"mach": "machd", "machctl": "machd"}
MACHO_MAGICS = {
    b"\xfe\xed\xfa\xcf",  # Mach-O 64-bit, big endian
    b"\xcf\xfa\xed\xfe",  # Mach-O 64-bit, little endian
    b"\xca\xfe\xba\xbe",  # universal binary
    b"\xbe\xba\xfe\xca",  # universal binary, swapped
}


class ArchiveError(ValueError):
    pass


def normalized_name(name: str) -> str:
    path = pathlib.PurePosixPath(name)
    if path.is_absolute() or ".." in path.parts:
        raise ArchiveError(f"unsafe archive path: {name!r}")
    parts = tuple(part for part in path.parts if part not in ("", "."))
    if not parts:
        raise ArchiveError(f"empty archive path: {name!r}")
    normalized = pathlib.PurePosixPath(*parts).as_posix()
    if normalized != name:
        raise ArchiveError(f"non-canonical archive path: {name!r}")
    return normalized


def file_prefix(archive: tarfile.TarFile, member: tarfile.TarInfo, length: int) -> bytes:
    source = archive.extractfile(member)
    if source is None:
        raise ArchiveError(f"cannot read {member.name}")
    return source.read(length)


def validate_archive(path: pathlib.Path) -> None:
    try:
        archive = tarfile.open(path, mode="r:gz")
    except (OSError, tarfile.TarError) as error:
        raise ArchiveError(f"cannot read release archive: {error}") from error
    with archive:
        members: dict[str, tarfile.TarInfo] = {}
        for member in archive:
            name = normalized_name(member.name)
            if name in members:
                raise ArchiveError(f"duplicate archive path: {name}")
            if member.isdev() or member.isfifo() or member.islnk():
                raise ArchiveError(f"unsupported archive entry type: {name}")
            if member.issym() and name not in REQUIRED_LINKS:
                raise ArchiveError(f"unexpected archive symlink: {name}")
            members[name] = member

        missing = sorted((REQUIRED_FILES | REQUIRED_LINKS.keys()) - members.keys())
        if missing:
            raise ArchiveError("missing required archive entries: " + ", ".join(missing))
        if not any(name.startswith("assets/") and member.isfile() for name, member in members.items()):
            raise ArchiveError("archive contains no assets")

        for name in REQUIRED_FILES:
            member = members[name]
            if not member.isfile() or member.size == 0:
                raise ArchiveError(f"{name} must be a nonempty regular file")
        for name in ("machd", "mach-agent"):
            if members[name].mode & 0o111 == 0:
                raise ArchiveError(f"{name} must be executable")
        for name, target in REQUIRED_LINKS.items():
            member = members[name]
            if not member.issym() or member.linkname != target:
                raise ArchiveError(f"{name} must be a relative symlink to {target}")

        if file_prefix(archive, members["machd"], 4) not in MACHO_MAGICS:
            raise ArchiveError("machd is not a Mach-O host executable")
        if file_prefix(archive, members["mach-agent"], 4) != b"\x7fELF":
            raise ArchiveError("mach-agent is not a Linux ELF executable")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive", type=pathlib.Path)
    args = parser.parse_args()
    try:
        validate_archive(args.archive)
    except ArchiveError as error:
        print(f"error: {error}", file=sys.stderr)
        return 1
    print(f"Go release archive layout is valid: {args.archive}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
