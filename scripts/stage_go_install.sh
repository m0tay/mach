#!/usr/bin/env bash
# Materialize a verified Go release archive beneath a temporary DESTDIR only.
set -euo pipefail

[[ $# -eq 2 ]] || { echo "Usage: $0 ARCHIVE ABSOLUTE_TEMP_DESTDIR" >&2; exit 2; }
repo=$(cd "$(dirname "$0")/.." && pwd)
archive=$1
destination=$2
[[ -f $archive ]] || { echo "Go archive does not exist: $archive" >&2; exit 2; }
[[ $destination = /* ]] || { echo "DESTDIR must be absolute" >&2; exit 2; }

temporary_root_input=${TMPDIR:-/tmp}
temporary_root_input=${temporary_root_input%/}
[[ $temporary_root_input = /* && $temporary_root_input != / && -d $temporary_root_input && ! -L $temporary_root_input ]] || {
    echo "TMPDIR must be an absolute, non-symlinked temporary directory" >&2; exit 2;
}
destination_parent_input=$(dirname "$destination")
[[ -d $destination_parent_input ]] || { echo "DESTDIR parent must already exist" >&2; exit 2; }
current=$destination_parent_input
while [[ $current != "$temporary_root_input" ]]; do
    [[ ! -L $current ]] || { echo "DESTDIR has a symlinked ancestor: $current" >&2; exit 2; }
    parent=$(dirname "$current")
    [[ $parent != "$current" ]] || break
    current=$parent
done
temporary_root=$(cd "$temporary_root_input" && pwd -P)
destination_parent=$(cd "$destination_parent_input" && pwd -P)
case $destination_parent/ in
    "$temporary_root"/*) ;;
    *) echo "DESTDIR must be beneath temporary root $temporary_root" >&2; exit 2 ;;
esac
destination_name=$(basename "$destination")
[[ $destination_name != . && $destination_name != .. ]] || { echo "Invalid DESTDIR name" >&2; exit 2; }
destination="$destination_parent/$destination_name"
[[ ! -e $destination && ! -L $destination ]] || {
    echo "Refusing to overwrite DESTDIR: $destination" >&2; exit 2;
}

PYTHONDONTWRITEBYTECODE=1 python3 "$repo/scripts/check_go_release_archive.py" "$archive"
PYTHONDONTWRITEBYTECODE=1 python3 - "$archive" "$destination" "$temporary_root" <<'PY'
import os
import pathlib
import shutil
import sys
import tarfile

archive_path = pathlib.Path(sys.argv[1])
destination = pathlib.Path(sys.argv[2])
temporary_root = pathlib.Path(sys.argv[3])

current = destination.parent
while current != temporary_root:
    if current.is_symlink():
        raise SystemExit(f"DESTDIR has a symlinked ancestor: {current}")
    parent = current.parent
    if parent == current or temporary_root not in current.parents:
        raise SystemExit("DESTDIR escapes the temporary root")
    current = parent
if temporary_root.is_symlink():
    raise SystemExit("temporary root must not be a symlink")

exact_files = {
    "machd", "mach-agent", "entitlements.plist",
    "man/man1/mach.1", "man/man1/machctl.1",
    "completions/machctl.bash", "completions/machctl.fish",
    "completions/mach.bash", "completions/_mach", "completions/_machctl",
    "completions/mach.fish",
}
exact_links = {"mach": "machd", "machctl": "machd"}
allowed_directories = {"assets", "man", "man/man1", "completions", "skills"}

staging = pathlib.Path(str(destination) + f".staging-{os.getpid()}")
if staging.exists() or staging.is_symlink():
    raise SystemExit(f"staging collision: {staging}")
staging.mkdir(mode=0o700)
try:
    with tarfile.open(archive_path, "r:gz") as archive:
        for member in archive:
            name = pathlib.PurePosixPath(member.name).as_posix()
            if member.isdir():
                if name not in allowed_directories and not name.startswith(("assets/", "skills/")):
                    raise SystemExit(f"archive entry is not installable: {name}")
                continue
            if member.isfile():
                if name not in exact_files and not name.startswith(("assets/", "skills/")):
                    raise SystemExit(f"archive entry is not installable: {name}")
                relative = {
                    "machd": pathlib.Path("bin/machd"),
                    "mach-agent": pathlib.Path("bin/mach-agent"),
                    "entitlements.plist": pathlib.Path("share/mach/entitlements.plist"),
                }.get(name)
                if relative is None:
                    relative = pathlib.Path("share/mach", name) if name.startswith(("assets/", "completions/", "skills/")) else pathlib.Path("share", name)
                target = staging / relative
                target.parent.mkdir(parents=True, exist_ok=True)
                source = archive.extractfile(member)
                if source is None:
                    raise SystemExit(f"cannot read {name}")
                with target.open("xb") as output:
                    shutil.copyfileobj(source, output)
                target.chmod(0o755 if name in {"machd", "mach-agent"} else 0o644)
                continue
            if member.issym() and exact_links.get(name) == member.linkname:
                target = staging / "bin" / name
                target.parent.mkdir(parents=True, exist_ok=True)
                target.symlink_to("machd")
                continue
            raise SystemExit(f"archive entry is not installable: {name}")
    for directory in [staging, *(path for path in staging.rglob("*") if path.is_dir())]:
        directory.chmod(0o755)
    staging.rename(destination)
except BaseException:
    shutil.rmtree(staging, ignore_errors=True)
    raise
PY
printf 'Staged verified Go archive without host installation:\n%s\n' "$destination"
