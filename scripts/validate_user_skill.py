#!/usr/bin/env python3
"""Check the shipped machctl user skill against `machctl help`.

Every `machctl GROUP VERB --flag` written in a code span or code block of
skills/machctl must be a group, verb and flag that `machctl help GROUP`
lists, so the skill cannot drift from the binary. Set MACHCTL to an existing
binary to skip the temporary build.
"""

from __future__ import annotations

import os
import pathlib
import re
import subprocess
import sys
import tempfile

ROOT = pathlib.Path(__file__).resolve().parent.parent
SKILL = ROOT / "skills" / "machctl"
# Accepted by many commands but not repeated on every usage line.
GLOBAL_FLAGS = {"--json", "--help"}
# Tokens that end a machctl invocation inside shell text.
STOP = re.compile(r"^(--$|[|;&<>)#`'\"]|\d?>|2>&1)")
USAGE = re.compile(r"^  machctl (\S+)(?: (\S+))?(.*)$")
FENCE = re.compile(r"^```.*?^```", re.DOTALL | re.MULTILINE)
SPAN = re.compile(r"`([^`\n]+)`")
LINK = re.compile(r"\]\(([^)#]+)\)")


Commands = dict[str, dict[str, set[str]]]


def parse_help(overview: str, group_help: dict[str, str]) -> Commands:
    """Map group -> verb -> flags. A group without verbs maps "" -> flags."""
    commands: Commands = {}
    for group, text in group_help.items():
        verbs = commands.setdefault(group, {})
        for line in text.splitlines():
            match = USAGE.match(line)
            if not match or match.group(1) != group:
                continue
            verb, rest = match.group(2) or "", match.group(3)
            if not re.fullmatch(r"[a-z0-9-]+(\|[a-z0-9-]+)*", verb):
                verb, rest = "", f"{verb} {rest}"
            flags = set(re.findall(r"--[a-z0-9-]+", rest))
            for name in verb.split("|"):
                verbs.setdefault(name, set()).update(flags)
    for line in overview.splitlines():
        match = USAGE.match(line)
        if match and match.group(1) not in commands:
            raise ValueError(f"'machctl help' lists {match.group(1)!r} but 'machctl help {match.group(1)}' does not")
    return commands


def code_fragments(text: str) -> list[str]:
    fragments = [block for block in FENCE.findall(text)]
    fragments += SPAN.findall(FENCE.sub("", text))
    return fragments


def invocations(fragment: str) -> list[list[str]]:
    """Token lists following each 'machctl' word in a code fragment."""
    found = []
    for line in fragment.splitlines():
        words = line.split()
        for index, word in enumerate(words):
            if word.strip("'\"(") != "machctl":
                continue
            tokens = []
            for token in words[index + 1:]:
                if STOP.match(token):
                    break
                tokens.append(token.rstrip(",.;'\""))
            found.append(tokens)
    return found


def check_tokens(tokens: list[str], commands: Commands) -> str | None:
    if not tokens:
        return None
    if tokens[0] == "help":
        if len(tokens) > 1 and not tokens[1].isupper() and tokens[1] not in commands:
            return f"'machctl help {tokens[1]}': no such group"
        return None
    group = tokens[0]
    if group not in commands:
        return f"'machctl {group}': no such group in 'machctl help'"
    verbs = commands[group]
    rest = tokens[1:]
    if "" in verbs and len(verbs) == 1:
        verb = ""
    else:
        if not rest:
            return None  # a group named in prose, e.g. `machctl vm`
        verb = rest[0].split("|")[0]
        if verb not in verbs:
            return f"'machctl {group} {verb}': not listed by 'machctl help {group}'"
        rest = rest[1:]
    for token in rest:
        flag = token.split("=")[0]
        if flag.startswith("--") and flag not in verbs[verb] | GLOBAL_FLAGS:
            return f"'machctl {group} {verb} {flag}': flag not listed by 'machctl help {group}'"
    return None


def validate(commands: Commands, skill: pathlib.Path = SKILL) -> list[str]:
    errors: list[str] = []
    manifest = skill / "SKILL.md"
    if not manifest.is_file():
        return [f"{manifest}: missing"]
    frontmatter = re.match(r"^---\nname: (\S+)\ndescription: (.+?)\n---\n", manifest.read_text(), re.DOTALL)
    if not frontmatter or frontmatter.group(1) != skill.name:
        errors.append(f"{manifest}: frontmatter needs name: {skill.name} and a description")
    for path in sorted(skill.rglob("*.md")):
        text = path.read_text()
        relative = path.relative_to(ROOT) if path.is_relative_to(ROOT) else path
        for target in LINK.findall(text):
            if "://" not in target and not (path.parent / target).exists():
                errors.append(f"{relative}: broken link {target}")
        for fragment in code_fragments(text):
            for tokens in invocations(fragment):
                problem = check_tokens(tokens, commands)
                if problem:
                    errors.append(f"{relative}: {problem}")
    return sorted(set(errors))


def run_help(binary: str, *args: str) -> str:
    with tempfile.TemporaryDirectory(prefix="mach-skill-", dir="/private/tmp") as home:
        env = dict(os.environ, MACH_HOME=home)
        result = subprocess.run([binary, "help", *args], env=env, capture_output=True, text=True, timeout=30, stdin=subprocess.DEVNULL)
    if result.returncode != 0:
        raise RuntimeError(f"machctl help {' '.join(args)} exited {result.returncode}: {result.stderr.strip()}")
    return result.stdout


def load_commands(binary: str) -> Commands:
    overview = run_help(binary)
    groups = []
    for line in overview.splitlines():
        match = USAGE.match(line)
        if match and match.group(1) not in groups:
            groups.append(match.group(1))
    if not groups:
        raise RuntimeError("'machctl help' listed no commands")
    return parse_help(overview, {group: run_help(binary, group) for group in groups})


def main() -> int:
    binary = os.environ.get("MACHCTL")
    with tempfile.TemporaryDirectory(prefix="mach-skill-", dir="/private/tmp") as scratch:
        if not binary:
            binary = os.path.join(scratch, "machctl")
            subprocess.run(["go", "build", "-o", binary, "./cmd/mach"], cwd=ROOT, check=True)
        errors = validate(load_commands(binary))
    if errors:
        for message in errors:
            print(f"error: {message}", file=sys.stderr)
        return 1
    print("machctl user skill matches 'machctl help'")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
