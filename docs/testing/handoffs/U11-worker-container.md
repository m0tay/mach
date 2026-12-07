# U11: `internal/worker` and `internal/applecontainer` logic

**Owns:**
- in `internal/worker`: the non-glue files (`config.go`, `console.go`, `disk.go`, `efi.go`, `ephemeral.go`, `network.go` if present) and new `internal/worker/logic_cov_test.go`;
- in `internal/applecontainer`: everything, with new tests in `internal/applecontainer/cov_test.go`.

`internal/worker/*_darwin_arm64.go` is purego Virtualization.framework glue and stays excluded from unit coverage (e2e covers it). But glue files hide pure logic: argument building, config validation, MAC derivation, share and Rosetta config, console path handling and exit-code mapping.
1. Move that pure logic into new non-glue files (no behaviour change) and test it to ≥ 95 %. List each moved function in your report.
2. Take `internal/applecontainer` (58 %, `setup.go` 20 %) to ≥ 95 %, using a fake `container` CLI runner for setup, verify, DNS and doctor paths.
