#!/usr/bin/env bash
# Build a signed Go release archive without installing or updating release metadata.
set -euo pipefail

if [[ $# -gt 1 ]]; then
    echo "Usage: $0 [OUTPUT_DIRECTORY]" >&2
    exit 2
fi
if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go release packaging requires Apple Silicon macOS." >&2
    exit 5
fi

repo=$(cd "$(dirname "$0")/.." && pwd)
cd "$repo"
python3 scripts/version.py check
version=$(tr -d '[:space:]' <VERSION)
case $version in
    ''|*[!0-9.]*) echo "VERSION must contain a stable numeric SemVer" >&2; exit 1 ;;
esac
output_dir=${1:-$repo/dist}
mkdir -p "$output_dir"
output_dir=$(cd "$output_dir" && pwd)
archive="$output_dir/mach-$version-aarch64-apple-darwin.tar.gz"
if [[ -e $archive ]]; then
    echo "Refusing to overwrite existing archive: $archive" >&2
    exit 4
fi

scratch_parent=${TMPDIR:-/tmp}
scratch_parent=${scratch_parent%/}
scratch=$(mktemp -d "$scratch_parent/mach-go-package.XXXXXX")
cleanup() {
    case $scratch in
        "$scratch_parent"/mach-go-package.*) find "$scratch" -xdev -depth -delete ;;
        *) echo "Refusing to remove unexpected package scratch: $scratch" >&2 ;;
    esac
}
trap cleanup EXIT
stage="$scratch/stage"
mkdir -m 700 -p "$stage/assets" "$stage/man/man1" "$stage/completions" "$stage/skills"

version_flag="-X github.com/m0tay/mach/internal/version.Version=$version"
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -buildvcs=false -trimpath \
    -ldflags="-s -w $version_flag" -o "$stage/machd" ./cmd/mach
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath \
    -ldflags="-s -w $version_flag" -o "$stage/mach-agent" ./cmd/mach-agent
agent_description=$(file -b "$stage/mach-agent")
if [[ $agent_description != *"ELF 64-bit LSB executable"* || $agent_description != *"ARM aarch64"* || $agent_description != *"statically linked"* ]]; then
    echo "mach-agent is not a static Linux ARM64 executable: $agent_description" >&2
    exit 1
fi

signing_identity=${MACH_GO_SIGNING_IDENTITY:--}
signing_entitlements=${MACH_GO_ENTITLEMENTS:-$repo/entitlements.plist}
codesign --force --timestamp=none --entitlements "$signing_entitlements" --sign "$signing_identity" "$stage/machd"
codesign --verify --strict "$stage/machd"
ln -s machd "$stage/mach"
ln -s machd "$stage/machctl"

cp entitlements.plist "$stage/"
cp -R assets/. "$stage/assets/"
cp man/man1/mach.1 man/man1/machctl.1 "$stage/man/man1/"
# Agent skill for using Mach; installs to share/mach/skills/machctl.
cp -R skills/machctl "$stage/skills/"
"$stage/machctl" completion bash >"$stage/completions/machctl.bash"
"$stage/machctl" completion zsh >"$stage/completions/_machctl"
"$stage/machctl" completion fish >"$stage/completions/machctl.fish"
# Retain the historical filenames for package-manager compatibility.
cp "$stage/completions/machctl.bash" "$stage/completions/mach.bash"
cp "$stage/completions/_machctl" "$stage/completions/_mach"
cp "$stage/completions/machctl.fish" "$stage/completions/mach.fish"
for completion in "$stage/completions/"*; do
    [[ -s $completion ]] || { echo "Empty completion: $completion" >&2; exit 1; }
done

source_date_epoch=${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct)}
export SOURCE_DATE_EPOCH=$source_date_epoch
temporary_archive="$scratch/$(basename "$archive")"
python3 - "$stage" "$temporary_archive" <<'PY'
import gzip
import os
import pathlib
import sys
import tarfile

root, output = pathlib.Path(sys.argv[1]), pathlib.Path(sys.argv[2])
epoch = int(os.environ["SOURCE_DATE_EPOCH"])
with output.open("xb") as raw:
    with gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=0) as compressed:
        with tarfile.open(fileobj=compressed, mode="w", format=tarfile.USTAR_FORMAT) as archive:
            for path in sorted(root.rglob("*")):
                member = archive.gettarinfo(str(path), str(path.relative_to(root)))
                member.uid = member.gid = 0
                member.uname = member.gname = ""
                member.mtime = epoch
                if member.isfile():
                    with path.open("rb") as source:
                        archive.addfile(member, source)
                else:
                    archive.addfile(member)
PY

PYTHONDONTWRITEBYTECODE=1 python3 scripts/check_go_release_archive.py "$temporary_archive"
mv "$temporary_archive" "$archive"
printf 'Built Go package only (nothing installed):\n%s\nSHA256: ' "$archive"
shasum -a 256 "$archive" | awk '{print $1}'
