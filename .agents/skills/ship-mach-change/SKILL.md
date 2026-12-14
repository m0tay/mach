---
name: ship-mach-change
description: Keep docs, shell completion, and the shipped machctl skill in sync whenever a Mach change alters user-facing behavior. Use when changing a machctl verb, flag, or output, the mach portal, the TUI, distros, nix-darwin options, or networking or engine behavior, and before finishing any such change.
---

# Ship a Mach change

The agent's model of `machctl` must match the installed `machctl`. A user-facing change is not done until its docs and skills are current.

## Update

- `README.md`
- `docs/CLI_CONTRACT.md`
- Man pages under `man/`
- Shell completion: `cmd/mach/complete.go`
- Shipped user skill `skills/machctl/` (`SKILL.md` and `references/`)
- `AGENTS.md`, if an interface contract or invariant changed

## Check

1. `just agent-check` (validates the shipped skill against `machctl help`).
2. The validation tiers in `AGENTS.md` (`just check`, `just test`, `just build`, plus CLI or live suites as applicable).
3. `git diff --check`.

## After release and install

Run `machctl skill install claude --force` (and `codex` if used) so the local agent's skill matches the installed `machctl`.

## Release

Product changes bump the minor version; follow `$release-mach`. Docs-only changes do not.
