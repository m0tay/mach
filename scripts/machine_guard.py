#!/usr/bin/env python3
"""Record and verify the host surfaces that Mach tests must not mutate."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys


def _file_entry(path, root=None):
    stat = path.stat()
    entry = {"path": str(path.relative_to(root)) if root else str(path),
             "size": stat.st_size, "mtime_ns": stat.st_mtime_ns}
    if stat.st_size < 1024 * 1024:
        digest = hashlib.sha256()
        with path.open("rb") as stream:
            for block in iter(lambda: stream.read(1024 * 1024), b""):
                digest.update(block)
        entry["sha256"] = digest.hexdigest()
    return entry


def _tree(path, exclude=False):
    if not path.exists():
        return {"missing": True}
    files = []
    for candidate in sorted(path.rglob("*")):
        if not candidate.is_file():
            continue
        # VM runtime state: Virtualization.framework rewrites disks and the
        # EFI variable store of running machines on its own.
        if exclude and (candidate.suffix in {".img", ".raw", ".qcow2", ".dmg"} or
                        candidate.name == "efi_vars.bin" or
                        candidate.name.endswith((".log", ".log.gz"))):
            continue
        files.append(_file_entry(candidate, path))
    return {"files": files}


def _single(path):
    return {"missing": True} if not path.is_file() else _file_entry(path)


def _fixture_or_command(fixtures, name, args):
    if fixtures:
        candidate = Path(fixtures) / name
        if candidate.exists():
            return candidate.read_text()
    try:
        return subprocess.run(args, check=False, capture_output=True, text=True).stdout
    except (OSError, subprocess.SubprocessError):
        return ""


def _launchctl(fixtures, label):
    text = _fixture_or_command(fixtures, "launchctl-" + label, ["/bin/launchctl", "print", "gui/%s/%s" % (os.getuid(), label)])
    state, pid = "missing", None
    for line in text.splitlines():
        key, _, value = line.partition("=")
        if key.strip() == "state":
            state = value.strip()
        elif key.strip() == "pid":
            try:
                pid = int(value.strip())
            except ValueError:
                pass
    return {"state": state, "pid": pid}


def snapshot(home, fixtures):
    home = Path(home).expanduser()
    launch_agents = home / "Library" / "LaunchAgents"
    agents = []
    if launch_agents.is_dir():
        for path in sorted(launch_agents.glob("com.machvm.*")):
            if path.is_file():
                agents.append(_file_entry(path))
    ps = _fixture_or_command(fixtures, "ps", ["ps", "-axo", "pid,comm"])
    processes = []
    for line in ps.splitlines()[1:]:
        parts = line.split(None, 1)
        if len(parts) == 2 and any(token in parts[1] for token in ("machd", "mach-agent", "Virtualization")):
            processes.append({"pid": parts[0], "comm": parts[1]})
    resolver = Path(fixtures) / "resolver" if fixtures else Path("/etc/resolver")
    if not resolver.is_dir():
        resolver = Path("/etc/resolver")
    return {
        "version": 1,
        "home": str(home),
        "mach": _tree(home / ".mach", exclude=True),
        "docker_config": _single(home / ".docker" / "config.json"),
        "docker_contexts": _tree(home / ".docker" / "contexts"),
        "kube_config": _single(home / ".kube" / "config"),
        "container_config": _tree(home / ".config" / "container"),
        "launch_agents": agents,
        "resolver": _tree(resolver),
        "launchctl": {
            "controller": _launchctl(fixtures, "com.machvm.go.controller"),
            "menu": _launchctl(fixtures, "com.machvm.go.menu"),
        },
        "processes": processes,
    }


def main(argv):
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=("snapshot", "verify"))
    parser.add_argument("output")
    parser.add_argument("--home", default=os.path.expanduser("~"))
    parser.add_argument("--fixtures")
    args = parser.parse_args(argv)
    output = Path(args.output)
    if args.action == "snapshot":
        output.write_text(json.dumps(snapshot(args.home, args.fixtures), indent=2, sort_keys=True) + "\n")
        return 0
    before = json.loads(output.read_text())
    after = snapshot(args.home, args.fixtures)
    changes = diff(before, after)
    if not changes:
        return 0
    print("machine guard: host state changed", file=sys.stderr)
    for line in changes:
        print("  " + line, file=sys.stderr)
    return 1


def _flatten(value, prefix=""):
    """Map nested snapshot data to {path: leaf}; file lists key by path."""
    out = {}
    if isinstance(value, dict):
        for key, item in value.items():
            out.update(_flatten(item, prefix + "/" + str(key) if prefix else str(key)))
    elif isinstance(value, list):
        for index, item in enumerate(value):
            name = item.get("path") or item.get("pid") if isinstance(item, dict) else None
            label = str(name) if name is not None else str(index)
            out.update(_flatten({k: v for k, v in item.items() if k != "path"} if isinstance(item, dict) else item,
                                prefix + "[" + label + "]"))
    else:
        out[prefix] = value
    return out


def _content_same(old, new, key):
    """A touched file with identical content (same sha256) is not a change."""
    base = key[: -len("mtime_ns")]
    digest = base + "sha256"
    return digest in old and old.get(digest) == new.get(digest)


def diff(before, after):
    """Human-readable differences between two snapshots."""
    old, new = _flatten(before), _flatten(after)
    for key in [k for k in old if k.endswith("/mtime_ns") and k in new and _content_same(old, new, k)]:
        old.pop(key)
        new.pop(key)
    lines = []
    for key in sorted(set(old) | set(new)):
        if key not in new:
            lines.append("removed  %s (was %r)" % (key, old[key]))
        elif key not in old:
            lines.append("added    %s = %r" % (key, new[key]))
        elif old[key] != new[key]:
            lines.append("changed  %s: %r -> %r" % (key, old[key], new[key]))
    return lines


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
