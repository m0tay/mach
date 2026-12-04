# Subagent brief template

```
Repo: /Users/douglaslobo/Developer/mach-go-port-mac (read AGENTS.md and the relevant section of docs/GO_PORT_PLAN.md).
Goal: <one gate or sub-task, one sentence>.
Owned paths (edit ONLY these): <files or directories>.
Forbidden: commit, stage, just install, live suites, touching ~/.mach, editing docs/GO_PORT_PLAN.md, files outside the owned paths.
Context: <relevant commits, interfaces other agents provide, known pitfalls>.
Checks to run: <focused go test ./internal/<pkg>/..., go vet, bash -n for shell>. The coordinator runs just go-check.
Return (under 200 words): files changed one line each; check commands and results; findings dropped because the repo contradicted them; anything blocked.
```

Model choice: Sonnet for bounded implementation, Haiku for trivial doc edits. Reviewers get read-only briefs and report concrete flaws with file and line.
