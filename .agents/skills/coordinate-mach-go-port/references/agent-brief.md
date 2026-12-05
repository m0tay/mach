# Subagent brief template

```
Repo: /Users/douglaslobo/Developer/mach-go-port-mac (read AGENTS.md and the relevant section of docs/GO_PORT_PLAN.md).
Goal: <one gate or sub-task, one sentence>.
Owned paths (edit ONLY these): <files or directories>.
Forbidden: commit, stage, just install, just release, live suites, touching ~/.mach, editing docs/GO_PORT_PLAN.md, files outside the owned paths.
Style: smallest complete change. Use $ponytail if available; otherwise reuse existing helpers and patterns, add no unrequested options, abstractions, or dependencies, but finish every caller, test, and fixture the change touches. End the report with what was skipped or unchecked.
Context: <relevant commits, interfaces other agents provide, known pitfalls>.
Checks to run: <focused go test ./internal/<pkg>/..., go vet, bash -n for shell>. The coordinator runs just go-check.
Return (under 200 words): files changed one line each; check commands and results; findings dropped because the repo contradicted them; anything blocked.
```

Model choice: Sonnet for bounded implementation, Haiku for trivial doc edits. Reviewers get read-only briefs and report concrete flaws with file and line.

`$ponytail` is the user's personal minimal-change skill (`~/.codex/skills/ponytail/SKILL.md`). It is not in this repo; when an agent cannot load it, the inline Style line carries its core rules.
