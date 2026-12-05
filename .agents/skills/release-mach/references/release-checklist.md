# Mach release checklist

## Prepare

- Working tree and remote target reviewed.
- `just version-set X.Y.Z` run; `VERSION`, manpage headers, and Homebrew version/URLs synchronized (`just version-check`).
- Product change warrants a release; workflow-only changes do not.
- Every `docs/GO_PORT_PLAN.md` gate required for the release has passed.

## Verify locally

- `just check`
- `just test`
- `just go-check` and `just nix-check`
- `just test-cli`
- Applicable live validation through `$validate-mach-go-live`
- `just release` renders the archive and Homebrew definitions without installing
- `just verify-go-package ARCHIVE` (`scripts/check_go_release_archive.py`; the `mach` and `machctl` symlinks to `machd` must be exactly as expected, unexpected symlinks are rejected)
- `just install-go-staged ARCHIVE DESTDIR` (`scripts/stage_go_install.sh`; DESTDIR must be absolute, beneath the temporary root, and not symlinked; `/var` canonicalizes to `/private/var`)
- `just test-go-package-install` (throwaway keg-only tap)
- `codesign --verify --strict` on the staged `machd`
- `mach --version` and `machctl --version` match `VERSION`
- Archive contains `machd`, `mach-agent`, assets, entitlements, manpages, and non-empty completions
- Archive SHA256 matches both Homebrew definitions

## Publish and refresh

- Conventional release commit and annotated `vX.Y.Z` tag
- Reviewed branch and tag pushed without force
- Exact archive attached to the matching GitHub release
- Published URL downloads successfully and matches the reviewed SHA256
- Tap synchronized explicitly with `./install.sh --sync-tap`
- Homebrew cask reinstalled and both installed CLI versions verified
- Previously running menu process selectively restarted and version verified

Report local, remote, and installed verification separately. Do not change `VERSION`, tag, publish, or run launchctl while only staging.
