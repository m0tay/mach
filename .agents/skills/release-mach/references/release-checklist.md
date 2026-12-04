# Mach release checklist

## Prepare

- Working tree and remote target reviewed.
- `VERSION`, Cargo metadata, lockfile, manpage headers, and Homebrew version/URLs synchronized.
- Product change warrants a release; workflow-only changes do not.

## Verify locally

- `just check`
- `just test`
- `just install`
- `just test-cli`
- Applicable live validation through `$validate-mach-vms`
- `codesign --verify --strict target/release/mach`
- `mach --version` and `machctl --version` match `VERSION`
- Distribution archive contains binaries, assets, entitlements, manpages, and non-empty completions
- Archive SHA256 matches both Homebrew definitions

## Publish and refresh

- Conventional release commit and annotated `vX.Y.Z` tag
- Reviewed branch and tag pushed without force
- Exact archive attached to the matching GitHub release
- Published URL downloads successfully and matches the reviewed SHA256
- Tap synchronized explicitly with `./install.sh --sync-tap`
- Homebrew cask reinstalled and both installed CLI versions verified
- Previously running menu process selectively restarted and version verified

Report local, remote, and installed verification separately.

## Go port staging (not a release)

- `just package-go [dir]` builds a signed Go archive without installing or changing release metadata.
- `just verify-go-package ARCHIVE` runs `scripts/check_go_release_archive.py`; the archive places `mach`/`machctl` symlinks to `machd` before it, so unexpected symlinks must be rejected.
- `just install-go-staged ARCHIVE DESTDIR` runs `scripts/stage_go_install.sh`; DESTDIR must be absolute, beneath the temporary root, and not symlinked. `/var` canonicalizes to `/private/var`.
- `just go-check` covers the archive checker and staging script tests.
- During staging do not change `VERSION`, tag, publish, run `just install`, or run launchctl.
- Cut to v0.16.0 only after every `docs/GO_PORT_PLAN.md` gate passes.
