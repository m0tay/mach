---
name: release-mach
description: Prepare, verify, package, and publish a Mach product release. Use for product version changes, signed distribution archives, Homebrew definitions, release tags, GitHub publication, or installed-version refreshes; do not use for documentation or agent-workflow-only commits.
---

# Release Mach

Run the release as an evidence-producing sequence. Do not treat a local archive as a published release.

## Workflow

1. Read `AGENTS.md` and [references/release-checklist.md](references/release-checklist.md).
2. Confirm the requested SemVer transition and run `just version-set X.Y.Z`.
3. Run `just check`, `just test`, `just go-check`, `just nix-check`, and `just test-cli`. Use `$validate-mach-go-live` when the release affects live behavior.
4. Run `just release` (alias `just release-go`) to build the signed archive and render the Homebrew definitions; it does not install. Then run `just verify-go-package ARCHIVE`, `just install-go-staged ARCHIVE DESTDIR`, and `just test-go-package-install`. Verify the signed `machd`, both CLI version outputs, archive contents (`machd`, `mach-agent`, assets, manpages, completions), archive checksum, and Homebrew definitions.
5. Review the complete diff and stage only release-owned files, including the generated archive.
6. Commit conventionally and create the annotated `vX.Y.Z` tag.
7. Check the remote branch, authentication, and target release URL before pushing or publishing. Never overwrite unrelated remote work.
8. Publish the exact reviewed archive, verify the remote URL and checksum, then synchronize the tap (`./install.sh --sync-tap`), reinstall through Homebrew, and recheck installed versions.
9. Restart the menu process only if it was running before the release.
10. Record commands, exits, checksums, publication status, and any unresolved blocker.

## Notes

`just install` stages a local build under `~/.local` for development; it is not a release step. Never hand-edit `Formula/` or `Casks/`; `just release` renders them. The v0.16.0 Go cutover happens only after the `docs/GO_PORT_PLAN.md` gates pass. Details: [references/release-checklist.md](references/release-checklist.md).

Stop and report a blocker if publication or authentication fails. Local packaging is not a substitute for remote verification.
