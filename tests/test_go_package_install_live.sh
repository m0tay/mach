#!/usr/bin/env bash
# Prove the rendered Go Homebrew formula installs and works, without touching
# the Rust cask, ~/.mach, /opt/homebrew/bin links, or launchd.
set -euo pipefail

if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
    echo "Go package install checks require Apple Silicon macOS" >&2
    exit 5
fi
if (( EUID == 0 )); then
    echo "Run Go package install checks as a standard user" >&2
    exit 5
fi
command -v brew >/dev/null || { echo "Homebrew is required" >&2; exit 5; }

cd "$(dirname "$0")/.."
repo=$PWD
# Short path: the controller's unix socket lives under MACH_HOME.
scratch=$(mktemp -d /tmp/mach-go-pkg.XXXXXX)
tap_user="machgopkgtest$$"
tap="$tap_user/pkgtest"
formula=mach-go-pkgtest
controller_pid=
tap_created=0
installed=0

export HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_FROM_API=1 HOMEBREW_NO_ENV_HINTS=1

# Fallback snapshot: the Rust cask binaries and cask list must not change.
snapshot() {
    local link
    for link in /opt/homebrew/bin/mach /opt/homebrew/bin/machctl; do
        if [[ -e $link ]]; then
            printf '%s -> %s %s\n' "$link" "$(readlink "$link" || true)" \
                "$(shasum -a 256 "$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$link")" | awk '{print $1}')"
        else
            printf '%s absent\n' "$link"
        fi
    done
    brew list --cask 2>/dev/null | sort
}

cleanup() {
    local result=$?
    trap - EXIT
    if [[ -n $controller_pid ]]; then
        kill -TERM "$controller_pid" 2>/dev/null || true
        wait "$controller_pid" 2>/dev/null || true
    fi
    if (( installed )); then
        brew uninstall --force "$tap/$formula" >/dev/null 2>&1 || echo "Could not uninstall $tap/$formula" >&2
    fi
    if (( tap_created )); then
        brew untap --force "$tap" >/dev/null 2>&1 || echo "Could not untap $tap" >&2
    fi
    if [[ -f $scratch/before.txt ]]; then
        snapshot >"$scratch/after-cleanup.txt" 2>&1 || true
        if ! diff -u "$scratch/before.txt" "$scratch/after-cleanup.txt" >&2; then
            echo "Rust cask state changed" >&2
            result=1
        fi
    fi
    if [[ $result -eq 0 ]]; then
        find "$scratch" -xdev -depth -delete
    else
        echo "Package install scratch retained at $scratch" >&2
    fi
    exit "$result"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

snapshot >"$scratch/before.txt"
version=$(tr -d '[:space:]' <VERSION)

mkdir "$scratch/archive"
"$repo/scripts/package_go.sh" "$scratch/archive"
archive="$scratch/archive/mach-$version-aarch64-apple-darwin.tar.gz"
test -s "$archive"

python3 scripts/homebrew_go.py render --archive "$archive" --version "$version" \
    --url "https://example.invalid/mach-pkgtest.tar.gz" --formula "$scratch/formula.rb" --cask "$scratch/cask.rb"

brew tap-new --no-git "$tap" >/dev/null
tap_created=1
tap_dir=$(brew --repository "$tap")
mkdir -p "$tap_dir/Formula"
# The renderer only accepts release https URLs; point the test formula at the local archive.
python3 - "$scratch/formula.rb" "$tap_dir/Formula/$formula.rb" "$archive" <<'PY'
import sys
src = open(sys.argv[1]).read()
placeholder = '"https://example.invalid/mach-pkgtest.tar.gz"'
assert placeholder in src, "rendered url missing"
src = src.replace(placeholder, '"file://' + sys.argv[3] + '"', 1)
assert src.startswith("class Mach < Formula\n"), "unexpected formula header"
src = src.replace("class Mach < Formula", "class MachGoPkgtest < Formula", 1)
marker = '  license "MIT"\n'
assert marker in src, "license line missing"
src = src.replace(marker, marker + '  keg_only "test install beside the Rust cask"\n', 1)
open(sys.argv[2], "w").write(src)
PY

installed=1
brew install --build-from-source "$tap/$formula"
keg=$(brew --prefix "$formula")
test -d "$keg"

export MACH_HOME="$scratch/state"
mkdir -m 700 "$MACH_HOME"

fail() { echo "FAIL: $*" >&2; exit 1; }

[[ $("$keg/bin/machctl" version) == *"$version"* ]] || fail "machctl version does not report $version"
"$keg/bin/mach" --help >/dev/null || fail "mach --help failed"

machd=$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$keg/bin/mach")
[[ $(basename "$machd") == machd ]] || fail "bin/mach resolves to $machd, not machd"
[[ $(dirname "$machd") == "$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$keg/libexec")" ]] || fail "machd is not in libexec"
test -x "$keg/libexec/mach-agent" || fail "mach-agent missing beside machd"
[[ $(dirname "$machd") == $(dirname "$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$keg/libexec/mach-agent")") ]] || fail "mach-agent not beside machd"
[[ $(readlink "$keg/bin/machctl") == */libexec/machd ]] || fail "bin/machctl is not a machd symlink"

codesign --verify --strict "$keg/libexec/machd" || fail "machd signature invalid"
codesign -d --entitlements - "$keg/libexec/machd" 2>&1 | grep -q 'com.apple.security.virtualization' \
    || fail "machd lacks the virtualization entitlement"

for page in mach.1 machctl.1; do test -s "$keg/share/man/man1/$page" || fail "missing man page $page"; done
for file in etc/bash_completion.d/mach etc/bash_completion.d/machctl \
    share/zsh/site-functions/_mach share/zsh/site-functions/_machctl \
    share/fish/vendor_completions.d/mach.fish share/fish/vendor_completions.d/machctl.fish; do
    test -s "$keg/$file" || fail "missing completion $file"
done

brew test "$tap/$formula"

# Optional controller smoke: private state, foreground machd, no VMs, no launchd.
"$keg/libexec/machd" >"$scratch/controller.log" 2>&1 &
controller_pid=$!
ready=0
for ((attempt = 0; attempt < 100; attempt++)); do
    if [[ -S $MACH_HOME/run/machd.sock ]] && "$keg/bin/machctl" system status >/dev/null 2>&1; then
        ready=1
        break
    fi
    kill -0 "$controller_pid" 2>/dev/null || { tail -n 30 "$scratch/controller.log" >&2; fail "machd exited early"; }
    sleep 0.1
done
(( ready )) || { tail -n 30 "$scratch/controller.log" >&2; fail "machctl system status never answered"; }
kill -TERM "$controller_pid"
wait "$controller_pid" 2>/dev/null || true
controller_pid=

snapshot >"$scratch/after.txt"
diff -u "$scratch/before.txt" "$scratch/after.txt" || fail "Rust cask state changed"
echo "Go package install checks passed for mach $version"
