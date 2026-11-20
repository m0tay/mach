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
