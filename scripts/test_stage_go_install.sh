#!/usr/bin/env bash
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd)
temporary_root=${TMPDIR:-/tmp}
temporary_root=${temporary_root%/}
scratch=$(mktemp -d "$temporary_root/mach-stage-test.XXXXXX")
cleanup() {
    case $scratch in
        "$temporary_root"/mach-stage-test.*) find "$scratch" -xdev -depth -delete ;;
        *) echo "Refusing unexpected cleanup: $scratch" >&2 ;;
    esac
}
trap cleanup EXIT
archive="$scratch/go.tar.gz"
home="$scratch/home"
destination="$scratch/destination"
mkdir "$home"

python3 - "$archive" <<'PY'
import io
import pathlib
import sys
import tarfile

path = pathlib.Path(sys.argv[1])
files = {
    "machd": (b"\xcf\xfa\xed\xfehost", 0o4755),
    "mach-agent": (b"\x7fELFagent", 0o4755),
    "entitlements.plist": (b"plist", 0o777),
    "assets/icon.png": (b"png", 0o777),
    "man/man1/mach.1": (b"mach manpage", 0o777),
    "man/man1/machctl.1": (b"machctl manpage", 0o777),
    "skills/machctl/SKILL.md": (b"skill", 0o600),
    "skills/machctl/references/recipes.md": (b"recipes", 0o600),
}
for name in ("machctl.bash", "machctl.fish", "mach.bash", "_mach", "_machctl", "mach.fish"):
    files[f"completions/{name}"] = (name.encode(), 0o644)
with tarfile.open(path, "w:gz") as archive:
    # Production archives are path-sorted, so aliases precede machd.
    for name in ("mach", "machctl"):
        member = tarfile.TarInfo(name)
        member.type, member.linkname = tarfile.SYMTYPE, "machd"
        archive.addfile(member)
    for name, (data, mode) in files.items():
        member = tarfile.TarInfo(name)
        member.size, member.mode = len(data), mode
        archive.addfile(member, io.BytesIO(data))
PY

HOME="$home" "$repo/scripts/stage_go_install.sh" "$archive" "$destination"
[[ -x "$destination/bin/machd" && -x "$destination/bin/mach-agent" ]]
[[ $(readlink "$destination/bin/mach") == machd ]]
[[ $(readlink "$destination/bin/machctl") == machd ]]
[[ -s "$destination/share/mach/assets/icon.png" ]]
[[ -s "$destination/share/mach/entitlements.plist" ]]
[[ -s "$destination/share/mach/completions/_machctl" ]]
[[ -s "$destination/share/mach/skills/machctl/SKILL.md" && -s "$destination/share/mach/skills/machctl/references/recipes.md" ]]
[[ -s "$destination/share/man/man1/mach.1" && -s "$destination/share/man/man1/machctl.1" ]]
[[ -z $(find "$home" -mindepth 1 -print -quit) ]]

if HOME="$home" "$repo/scripts/stage_go_install.sh" "$archive" "$destination" >"$scratch/retry.out" 2>"$scratch/retry.err"; then
    echo "staged install unexpectedly overwrote its destination" >&2
    exit 1
fi
grep -q "Refusing to overwrite DESTDIR" "$scratch/retry.err"

if HOME="$home" "$repo/scripts/stage_go_install.sh" "$archive" relative-destination >"$scratch/relative.out" 2>"$scratch/relative.err"; then
    echo "staged install accepted a relative DESTDIR" >&2
    exit 1
fi
grep -q "DESTDIR must be absolute" "$scratch/relative.err"

if HOME="$home" "$repo/scripts/stage_go_install.sh" "$archive" "/outside-mach-stage-$$" >"$scratch/outside.out" 2>"$scratch/outside.err"; then
    echo "staged install accepted a DESTDIR outside TMPDIR" >&2
    exit 1
fi
grep -q "DESTDIR must be beneath temporary root" "$scratch/outside.err"

ln -s "$scratch" "$scratch/linked-tmp"
if TMPDIR="$scratch/linked-tmp" HOME="$home" "$repo/scripts/stage_go_install.sh" "$archive" "$scratch/destination-tmp" >"$scratch/tmp.out" 2>"$scratch/tmp.err"; then
    echo "staged install accepted a symlinked TMPDIR" >&2
    exit 1
fi
grep -q "TMPDIR must be an absolute, non-symlinked temporary directory" "$scratch/tmp.err"

ln -s "$scratch" "$scratch/linked-parent"
if HOME="$home" "$repo/scripts/stage_go_install.sh" "$archive" "$scratch/linked-parent/destination-2" >"$scratch/link.out" 2>"$scratch/link.err"; then
    echo "staged install accepted a symlinked DESTDIR ancestor" >&2
    exit 1
fi
grep -q "symlinked ancestor" "$scratch/link.err"

bad_archive="$scratch/go-extra.tar.gz"
python3 - "$archive" "$bad_archive" <<'PY'
import io
import sys
import tarfile

with tarfile.open(sys.argv[1], "r:gz") as source, tarfile.open(sys.argv[2], "w:gz") as output:
    for member in source:
        data = source.extractfile(member) if member.isfile() else None
        output.addfile(member, data)
    extra = tarfile.TarInfo("README")
    extra.size = 5
    output.addfile(extra, io.BytesIO(b"extra"))
PY
if HOME="$home" "$repo/scripts/stage_go_install.sh" "$bad_archive" "$scratch/destination-extra" >"$scratch/extra.out" 2>"$scratch/extra.err"; then
    echo "staged install accepted a non-allowlisted archive entry" >&2
    exit 1
fi
grep -q "archive entry is not installable: README" "$scratch/extra.err"
[[ ! -e "$scratch/destination-extra" ]]

python3 - "$destination" <<'PY'
import pathlib
import stat
import sys

root = pathlib.Path(sys.argv[1])
expected = {
    root: 0o755,
    root / "bin/machd": 0o755,
    root / "bin/mach-agent": 0o755,
    root / "share/mach/entitlements.plist": 0o644,
    root / "share/mach/assets": 0o755,
    root / "share/mach/skills/machctl/SKILL.md": 0o644,
    root / "share/mach/skills/machctl/references": 0o755,
}
for path, mode in expected.items():
    actual = stat.S_IMODE(path.stat().st_mode)
    if actual != mode:
        raise SystemExit(f"unexpected mode for {path}: {actual:o}")
PY

printf 'staged Go installer test passed\n'
