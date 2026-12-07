# U5: `internal/control` machines, disks, images

**Owns:** new `internal/control/machines_cov_test.go`. You may add seams in `machines.go`, `machine_disks.go` and `images.go`.

Raise each to ≥ 95 %. Cover:
- **create:** every validation error, auto-naming collisions, pending-name reservation, ensure-default, vmnet rejection, image size and disk rules, and the cleanup on each failure step.
- **clone, rename, delete:** running-machine refusal, protected names, default-machine updates, and lease conflicts.
- **import, export:** round trip, bad paths, and partial failure cleanup.
- **`images.go`:** cache hit, download through an `httptest` server (checksum match and mismatch, truncated body, `.tar.xz` extraction if used), the temp-file and rename atomicity, and concurrent creates sharing one download (`imageMu`).

Reuse the create-lock tests in `create_lock_test.go` as a pattern; don't edit that file.
