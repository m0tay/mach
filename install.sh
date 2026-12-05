#!/usr/bin/env bash
# Build the signed Go release archive and render the Homebrew definitions. Installs nothing.
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"
SYNC_TAP=false
for arg in "$@"; do
    case "$arg" in
        --sync-tap) SYNC_TAP=true ;;
        --go) ;; # accepted no-op for one release
        *) echo "Usage: $0 [--go] [--sync-tap]" >&2; exit 2 ;;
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
sync_tap() {
    # Resolve the actual tap location; never commit unrelated tap changes.
    TAP_NAME="${MACH_HOMEBREW_TAP:-m0tay/mach}"
    TAP_DIR=$(brew --repository "$TAP_NAME")
    [[ -d "$TAP_DIR/.git" ]] || {
        echo "Tap $TAP_NAME is not installed. Run: brew tap $TAP_NAME $REPOSITORY" >&2
        exit 1
    }
    mkdir -p "$TAP_DIR/Casks" "$TAP_DIR/Formula"
    cp Casks/mach.rb "$TAP_DIR/Casks/mach.rb"
    cp Formula/mach.rb "$TAP_DIR/Formula/mach.rb"
    echo "Synced Homebrew definitions at $TAP_DIR (no commit or push)."
}

scripts/package_go.sh dist
NEW_SHA=$(shasum -a 256 "dist/$ARCHIVE_NAME" | awk '{print $1}')
python3 scripts/homebrew_go.py render --archive "dist/$ARCHIVE_NAME" --version "$VERSION" \
    --url "$RELEASE_URL" --formula Formula/mach.rb --cask Casks/mach.rb
if $SYNC_TAP; then sync_tap; fi
printf 'Built mach v%s (not installed)\nArchive: dist/%s\nSHA256: %s\nPublish archive at: %s\n' "$VERSION" "$ARCHIVE_NAME" "$NEW_SHA" "$RELEASE_URL"
