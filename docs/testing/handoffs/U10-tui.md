# U10: `internal/tui` to ≥ 95 %

**Owns:** new `internal/tui/cov_test.go`. Seams are allowed in `internal/tui` non-test files.

Take `internal/tui` from 83 % to ≥ 95 %. Cover:
- every key in every mode (list, filter, command, confirm, logs pane, help);
- view switching with filters;
- prompt history edges;
- completion with an empty `Shell`, quotes, and cycling backwards;
- jobs (start failure, interrupt after done, the buffer cap, `!` with no job);
- rendering at tiny sizes (1x1, 10x3) with `NO_COLOR` on and off;
- the error body;
- confirm-cancel;
- `Interactive` actions returning nil.
