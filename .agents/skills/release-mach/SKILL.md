---
name: release-mach
description: Prepare, verify, package, and publish a Mach product release. Use for product version changes, signed distribution archives, Homebrew definitions, release tags, GitHub publication, or installed-version refreshes; do not use for documentation or agent-workflow-only commits.
---

# Release Mach

Run the release as an evidence-producing sequence. Do not treat a local archive as a published release.

## Workflow

1. Read `AGENTS.md` and [references/release-checklist.md](references/release-checklist.md).
2. Confirm the requested SemVer transition and run `just version-set X.Y.Z`.
3. Run `just check`, `just test`, `just install`, and `just test-cli`. Use `$validate-mach-vms` when the release affects live behavior.
4. Verify the signed binary, both CLI version outputs, archive contents, archive checksum, manpages, completions, and Homebrew definitions.
5. Review the complete diff and stage only release-owned files, including the generated archive.
6. Commit conventionally and create the annotated `vX.Y.Z` tag.
7. Check the remote branch, authentication, and target release URL before pushing or publishing. Never overwrite unrelated remote work.
8. Publish the exact reviewed archive, verify the remote URL and checksum, then synchronize/reinstall Homebrew and recheck installed versions.
9. Restart the menu process only if it was running before the release.
10. Record commands, exits, checksums, publication status, and any unresolved blocker.

## Go port staging

Preparation is not release. Go staging uses `just package-go`, `just verify-go-package`, and `just install-go-staged` (`scripts/stage_go_install.sh`) with a temporary DESTDIR under `/private/tmp`. Never run `just install` in Go work; it overwrites the Rust fallback. The Go cutover uses `just release-go` (`./install.sh --go`: packages the Go archive and rewrites the Homebrew definitions without installing); `just install` stays the Rust path until then. The Go cutover to v0.16.0 happens only after the `docs/GO_PORT_PLAN.md` gates pass. Details: [references/release-checklist.md](references/release-checklist.md).

Stop and report a blocker if publication or authentication fails. Local packaging is not a substitute for remote verification.
