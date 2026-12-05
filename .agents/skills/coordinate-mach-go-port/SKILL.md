---
name: coordinate-mach-go-port
description: Coordinate the Go port loop when asked to continue the Go port, report where work stopped or how far along it is, or run it with subagents; use for gate selection, work partitioning, and verification order, not for live VM or release execution.
---

# Coordinate Mach Go Port

The Go product is the only implementation in the tree; Rust v0.15.0 lives in git history and the `v0.15.0` tag. Scaffolding or compilation never proves Go readiness. Retire this skill once v0.16.0 ships.

## Workflow

1. Read `AGENTS.md` and `docs/GO_PORT_PLAN.md`, then reconcile the plan against `git log --oneline -20`. The plan has gone stale before; confirm a gate is unfinished in code and tests before assigning it.
2. Run `git status --short --branch`. If a prior Codex session was interrupted, recover its last messages with [references/session-recovery.md](references/session-recovery.md); do not cat whole transcripts.
3. If there is uncommitted work, review the diff and run focused `go test` on the touched packages before building on it.
4. Choose the next gate from the plan. Partition it by disjoint file ownership. Use the shared tree when WIP is uncommitted; otherwise `git worktree add -b agent/<name> /private/tmp/mach-go-<name> <base-sha>`.
5. Use 3 to 5 agents. Prefer Sonnet subagents for bounded work and Haiku for trivial doc edits. Brief each with [references/agent-brief.md](references/agent-brief.md). Coding briefs ask for the smallest complete change (`$ponytail` when available).
6. The coordinator alone owns `just go-check`, live runs, `docs/GO_PORT_PLAN.md` edits, and commits. Send failures back to the owning agent; take over a stalled diff.
7. Before committing cross-cutting diffs, run parallel architecture and safety reviewers using `$review-mach-architecture`.
8. Verify in order: focused `go test` for the package, `just go-check`, `just agent-check`, `git diff --check`, `bash -n tests/*.sh`.
9. Commit with conventional messages (`feat(go)`, `fix(go)`, `test(go)`, `docs(port): record <gate> status`); docs in separate commits. `just install` only stages under `~/.local`, but one coordinator owns it.
10. Report three short blocks: done, remaining gates, blocked on external input.

## Boundaries

- Stop and ask at external-fixture boundaries: a real stopped Rust-era disk, an approved vmnet identity, sudo resolver writes. Do not fake them.
- Unit tests that bind Unix sockets can exceed the socket path limit under a long `TMPDIR`; use a short one (for example `/private/tmp/mg`) and report it.
- Use `$validate-mach-go-live` for live suites, `$validate-mach-engine-import` for the engine import gate, `$review-mach-architecture` for boundaries, and `$release-mach` for packaging and release.
