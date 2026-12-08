#!/usr/bin/env bash
# Build and verify the signed Go release archive. Installs nothing.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
for arg in "$@"; do
    case "$arg" in
        --go) ;; # accepted no-op for one release
        *) echo "Usage: $0 [--go]" >&2; exit 2 ;;
    esac
done
[[ $# -le 2 ]] || { echo "Too many arguments" >&2; exit 2; }
[[ "$(uname -s)" == Darwin && "$(uname -m)" == arm64 ]] || {
    echo "Mach release packaging requires macOS on Apple Silicon." >&2; exit 1;
}
python3 scripts/version.py check
VERSION=$(tr -d '[:space:]' < VERSION)
REPOSITORY="https://github.com/m0tay/mach"
ARCHIVE_NAME="mach-$VERSION-aarch64-apple-darwin.tar.gz"
RELEASE_URL="$REPOSITORY/releases/download/v$VERSION/$ARCHIVE_NAME"
scripts/package_go.sh dist
NEW_SHA=$(shasum -a 256 "dist/$ARCHIVE_NAME" | awk '{print $1}')
python3 scripts/check_go_release_archive.py "dist/$ARCHIVE_NAME"
printf 'Built mach v%s (not installed)\nArchive: dist/%s\nSHA256: %s\nPublish archive at: %s\n' "$VERSION" "$ARCHIVE_NAME" "$NEW_SHA" "$RELEASE_URL"
