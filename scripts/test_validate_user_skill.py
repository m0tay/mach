"""Tests for the machctl user-skill drift check."""

from __future__ import annotations

import pathlib
import sys
import tempfile
import unittest

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import validate_user_skill as check  # noqa: E402

OVERVIEW = """Usage: machctl GROUP COMMAND [ARGS]
       machctl help GROUP     all flags for one group

vm
  machctl vm start [MACHINE] [flags]  Start a VM
version
  machctl version  Print the version
"""
GROUPS = {
    "vm": "Usage:\n  machctl vm start [MACHINE] [--no-wait]  Start a VM\n  machctl vm rm MACHINE [--force]  Delete",
    "version": "Usage:\n  machctl version  Print the version",
}
COMMANDS = check.parse_help(OVERVIEW, GROUPS)


class ValidateUserSkillTest(unittest.TestCase):
    def skill(self, body: str) -> list[str]:
        with tempfile.TemporaryDirectory() as directory:
            skill = pathlib.Path(directory, "machctl")
            skill.mkdir()
            (skill / "SKILL.md").write_text(f"---\nname: machctl\ndescription: test\n---\n\n{body}\n")
            return check.validate(COMMANDS, skill)

    def test_parse_help(self) -> None:
        self.assertEqual(COMMANDS, {"vm": {"start": {"--no-wait"}, "rm": {"--force"}}, "version": {"": set()}})

    def test_known_commands_pass(self) -> None:
        body = "Run `machctl vm start \"$VM\" --no-wait` or `machctl version`.\n```sh\nmachctl vm rm x --force --json >/dev/null\nmachctl help GROUP\n```"
        self.assertEqual(self.skill(body), [])

    def test_unknown_verb_fails(self) -> None:
        self.assertIn("'machctl vm boot'", self.skill("`machctl vm boot x`")[0])

    def test_unknown_group_fails(self) -> None:
        self.assertIn("'machctl kube'", self.skill("```\nmachctl kube status\n```")[0])

    def test_unknown_flag_fails(self) -> None:
        self.assertIn("--wait", self.skill("`machctl vm start x --wait`")[0])

    def test_guest_arguments_after_double_dash_ignored(self) -> None:
        self.assertEqual(self.skill("`machctl vm start -- --anything`"), [])

    def test_broken_link_fails(self) -> None:
        self.assertIn("broken link", self.skill("[x](references/missing.md)")[0])


if __name__ == "__main__":
    unittest.main()
