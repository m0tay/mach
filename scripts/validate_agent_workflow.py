#!/usr/bin/env python3
"""Validate Mach's portable agent workflow without third-party dependencies."""

from __future__ import annotations

import pathlib
import re
import sys


ROOT = pathlib.Path(__file__).resolve().parent.parent
SKILLS = ROOT / ".agents" / "skills"
EXPECTED = {
    "coordinate-mach-go-port",
    "release-mach",
    "review-mach-architecture",
    "validate-mach-engine-import",
    "validate-mach-go-live",
    "validate-mach-vms",
}


def error(message: str, errors: list[str]) -> None:
    errors.append(message)


def parse_frontmatter(text: str, path: pathlib.Path, errors: list[str]) -> dict[str, str]:
    match = re.match(r"^---\n(.*?)\n---\n", text, re.DOTALL)
    if not match:
        error(f"{path}: missing YAML frontmatter", errors)
        return {}
    values: dict[str, str] = {}
    for line in match.group(1).splitlines():
        key, separator, value = line.partition(":")
        if separator:
            values[key.strip()] = value.strip().strip('"')
    return values


def main() -> int:
    errors: list[str] = []
    claude = ROOT / "CLAUDE.md"
    if not claude.is_file() or claude.read_text().strip() != "@AGENTS.md":
        error("CLAUDE.md must contain only @AGENTS.md", errors)

    bridge = ROOT / ".claude" / "skills"
    if not bridge.is_symlink() or bridge.readlink() != pathlib.Path("../.agents/skills"):
        error(".claude/skills must link to ../.agents/skills", errors)

    found = {path.name for path in SKILLS.iterdir() if path.is_dir()} if SKILLS.is_dir() else set()
    if found != EXPECTED:
        error(f"skill set is {sorted(found)}, expected {sorted(EXPECTED)}", errors)

    for name in sorted(found):
        directory = SKILLS / name
        manifest = directory / "SKILL.md"
        metadata = directory / "agents" / "openai.yaml"
        if not manifest.is_file():
            error(f"{manifest}: missing", errors)
            continue
        text = manifest.read_text()
        frontmatter = parse_frontmatter(text, manifest, errors)
        if frontmatter.get("name") != name:
            error(f"{manifest}: name must match directory", errors)
        if not frontmatter.get("description"):
            error(f"{manifest}: description is required", errors)
        if "TODO" in text:
            error(f"{manifest}: unresolved TODO placeholder", errors)
        if not metadata.is_file():
            error(f"{metadata}: missing", errors)
        else:
            interface = metadata.read_text()
            if f"${name}" not in interface:
                error(f"{metadata}: default_prompt must mention ${name}", errors)

    if errors:
        for message in errors:
            print(f"error: {message}", file=sys.stderr)
        return 1
    print("agent workflow metadata is valid")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
