---
name: review-mach-architecture
description: Review proposed or implemented changes to Mach CLI routing, VM ownership, host sharing, Docker/K3s integration, networking, or public architecture claims. Use before changing boundaries between mach and machctl or behavior spanning multiple Mach subsystems.
---

# Review Mach Architecture

Establish the current contract from source and tests before recommending or implementing a cross-cutting change.

## Workflow

1. Read `AGENTS.md` and the task-specific entry points. Do not infer behavior from filenames alone.
2. Identify the affected public command, owning subsystem, persistent state, host/guest boundary, and background services.
3. Read [references/contracts.md](references/contracts.md) and record every applicable invariant.
4. Trace the data and process flow through the current implementation and its tests.
5. Choose the narrowest change that keeps each command and state owner in one place.
6. State compatibility effects, migration needs, failure modes, and the validation tier required by `AGENTS.md`.
7. For Go-port changes, apply the Go-port section of the contracts reference. Before committing cross-cutting diffs, run a parallel architecture and safety audit.
8. Reject unsupported performance, availability, or competitor claims unless reproducible evidence is part of the task.

## Review output

Report the current behavior, proposed boundary, affected contracts, risks, and concrete validation. Distinguish source-backed facts from inferences and live-verified behavior.
