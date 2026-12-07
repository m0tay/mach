# U1: coverage tooling

**Owns:** `scripts/coverage.py` (new), `scripts/test_coverage.py` (new), `coverage/thresholds.json` (new), and new `coverage`, `coverage-html` and `coverage-all` recipes in `justfile` (add recipes only; don't edit existing ones).

1. **`just coverage`** runs `go test -coverprofile` over `./...` with `TMPDIR=/private/tmp/mg` and `CGO_ENABLED=0`. Then `scripts/coverage.py`:
   - drops the excluded files listed in `coverage/thresholds.json`;
   - prints a per-package table (statements, uncovered, %, threshold, OK/FAIL) and the 15 files with the most uncovered statements;
   - exits non-zero if any package is below its threshold.
2. **`coverage/thresholds.json`** has `{"default": 95, "packages": {...}, "exclude": [globs]}`. Start each package's threshold at its current coverage rounded down, so the gate is green today and other agents raise it. The exclusions are exactly the list in `docs/testing/PLAN.md` (Coverage policy), each with a `reason` string.
3. **`just coverage-html`** writes `coverage/report.html` (gitignored) from the same filtered profile.
4. **`just coverage-all`** merges the unit profile with e2e profiles from `GOCOVERDIR` directories (`go tool covdata textfmt -i=<dirs> -o …`, then merge). It reports the combined totals, including the excluded files. If no e2e data exists, it prints that and exits 0.
5. Add `coverage/report.html` and the profile outputs to `.gitignore`.
6. `scripts/test_coverage.py` covers threshold pass/fail, exclusion globs, the profile merge (overlapping blocks take the max count) and the report text, using small fixture profiles. Run it with `python3 -m unittest`.

`go-check` already runs other script tests; add yours there only if that's a one-line change.
