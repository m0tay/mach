# Mach release checklist

## Prepare

- Working tree and remote target reviewed.
- `just version-set X.Y.Z` run; `VERSION` and manpage headers synchronized (`just version-check`).
- Product change warrants a release; workflow-only changes do not.
- Every `docs/GO_PORT_PLAN.md` gate required for the release has passed.

## Verify locally

- `just check`
- `just test`
- `just go-check` and `just nix-check`
- `just test-cli`
- Applicable live validation through `$validate-mach-go-live`
- `just release` builds and verifies the archive without installing
- `just verify-go-package ARCHIVE` (`scripts/check_go_release_archive.py`; the `mach` and `machctl` symlinks to `machd` must be exactly as expected, unexpected symlinks are rejected)
- `just install-go-staged ARCHIVE DESTDIR` (`scripts/stage_go_install.sh`; DESTDIR must be absolute, beneath the temporary root, and not symlinked; `/var` canonicalizes to `/private/var`)
- `codesign --verify --strict` on the staged `machd`
- `mach --version` and `machctl --version` match `VERSION`
- Archive contains `machd`, `mach-agent`, assets, entitlements, manpages, and non-empty completions
- Archive SHA256 recorded in the release commit

## NixOS guest image

- Only when `nix/guest-module.nix`, `nix/nixos-guest-image.nix` or the flake's nixpkgs changed since the pinned `nixos-image-*` release: push those changes, run `just nixos-image nixos-image-YYYYMMDD` (CI builds and publishes it), then `just nixos-image-pin nixos-image-YYYYMMDD` and commit the pin before the release commit.
- The image is versioned apart from Mach; the guest agent comes from each VM's seed.

## Publish and refresh

- Conventional release commit and annotated `vX.Y.Z` tag
- Reviewed branch and tag pushed without force
- Exact archive attached to the matching GitHub release
- Published URL downloads successfully and matches the reviewed SHA256
- nix-darwin flake input updated (`nix flake update mach`), system built, owner runs `sudo darwin-rebuild switch`
- Both installed CLI versions verified from the Nix store path
- `machctl skill install claude --force` (and `codex` if used) so the local agent's skill matches the installed `machctl`

Report local, remote, and installed verification separately. Do not change `VERSION`, tag, publish, or run launchctl while only staging.
