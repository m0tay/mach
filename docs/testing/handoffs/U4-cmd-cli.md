# U4: `cmd/mach` logs, completion, portal, render, output

**Owns:** new `cmd/mach/cli_cov_test.go`. You may add seams in `cmd/mach/logs.go`, `complete.go`, `portal.go`, `render.go`, `output.go`, `help.go` and `completion.go`.

Raise each of those files to ≥ 95 %:
- **logs:** every `--file` filter combination, follow with rotation, and bundle error paths.
- **complete:** every placeholder kind, flag pairs, value flags, paths, and the `__complete` output.
- **portal:** `-m`, `-u`, `-C`, `-e` and `--` parsing, edge cases, the auto-start path, signal forwarding, exit-code mapping, and the timeout hint. Use the existing fake guest and controller helpers.
- **render, output, help:** styled and plain (`NO_COLOR`), widths, every usage path, and the completion scripts for all three shells (`bash -n`/`zsh -n`/`fish -n` when installed).
