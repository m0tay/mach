#!/usr/bin/env python3
"""Filter, summarize, and merge Go coverage profiles."""

import argparse
import fnmatch
import json
from collections import defaultdict
from pathlib import Path


def load_thresholds(path):
    return json.loads(Path(path).read_text())


def excluded(filename, rules):
    return any(fnmatch.fnmatch(filename, rule["glob"]) or fnmatch.fnmatch(filename, "*" + rule["glob"]) for rule in rules)


def read_profile(path):
    lines = Path(path).read_text().splitlines()
    mode = lines[0] if lines and lines[0].startswith("mode:") else "mode: set"
    blocks = {}
    for line in lines[1:]:
        if not line.strip():
            continue
        key, count = line.rsplit(" ", 1)
        blocks[key] = max(blocks.get(key, 0), int(count))
    return mode, blocks


def write_profile(path, mode, blocks):
    output = [mode]
    output.extend(f"{key} {blocks[key]}" for key in sorted(blocks))
    Path(path).write_text("\n".join(output) + "\n")


def merge_profiles(paths, output):
    mode = "mode: set"
    merged = {}
    for path in paths:
        current_mode, blocks = read_profile(path)
        mode = current_mode
        for key, count in blocks.items():
            merged[key] = max(merged.get(key, 0), count)
    write_profile(output, mode, merged)


def filtered_blocks(blocks, rules):
    return {key: count for key, count in blocks.items() if not excluded(key.split(":", 1)[0], rules)}


def package_stats(blocks, thresholds):
    stats = defaultdict(lambda: [0, 0])
    for key, count in blocks.items():
        location, statements = key.rsplit(" ", 1)
        filename = location.split(":", 1)[0]
        package = filename.rsplit("/", 1)[0]
        stats[package][0] += int(statements)
        if int(count) == 0:
            stats[package][1] += int(statements)
    result = []
    for package in sorted(stats):
        statements, uncovered = stats[package]
        percent = 100.0 * (statements - uncovered) / statements if statements else 100.0
        threshold = thresholds.get("packages", {}).get(package, thresholds.get("default", 95))
        result.append((package, statements, uncovered, percent, threshold, percent >= threshold))
    return result


def report(blocks, thresholds):
    rows = package_stats(blocks, thresholds)
    lines = ["Package                                      Statements  Uncovered      %  Threshold  Status"]
    lines.append("-" * len(lines[0]))
    for package, statements, uncovered, percent, threshold, ok in rows:
        lines.append(f"{package:44} {statements:10d} {uncovered:10d} {percent:6.1f} {threshold:9.1f}  {'OK' if ok else 'FAIL'}")
    lines.append("")
    lines.append("Files with most uncovered statements")
    files = defaultdict(int)
    for key, count in blocks.items():
        location, statements = key.rsplit(" ", 1)
        filename = location.split(":", 1)[0]
        if int(count) == 0:
            files[filename] += int(statements)
    for filename, uncovered in sorted(files.items(), key=lambda item: (-item[1], item[0]))[:15]:
        lines.append(f"{uncovered:10d} {filename}")
    return "\n".join(lines), rows


def main(argv=None):
    parser = argparse.ArgumentParser()
    parser.add_argument("profile", nargs="?")
    parser.add_argument("--merge-output")
    parser.add_argument("--merge-inputs", nargs="+")
    parser.add_argument("--thresholds", default="coverage/thresholds.json")
    parser.add_argument("--output", help="write the filtered profile here")
    parser.add_argument("--html", help="write a Go HTML report here")
    parser.add_argument("--include-excluded", action="store_true")
    parser.add_argument("--report-only", action="store_true")
    args = parser.parse_args(argv)
    if args.merge_output:
        merge_profiles(args.merge_inputs or [], args.merge_output)
        return 0
    if not args.profile:
        parser.error("profile is required unless --merge-output is used")
    config = load_thresholds(args.thresholds)
    mode, raw = read_profile(args.profile)
    blocks = raw if args.include_excluded else filtered_blocks(raw, config.get("exclude", []))
    if args.output:
        write_profile(args.output, mode, blocks)
    text, rows = report(blocks, config)
    print(text)
    if args.html:
        import subprocess
        html_profile = args.output or args.profile
        subprocess.run(["go", "tool", "cover", f"-html={html_profile}", f"-o={args.html}"], check=True)
    return 0 if args.report_only or all(row[-1] for row in rows) else 1


if __name__ == "__main__":
    raise SystemExit(main())
