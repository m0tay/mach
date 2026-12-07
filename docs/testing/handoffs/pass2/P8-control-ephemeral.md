# P8: coverage pass 2, `ephemeral.go`, `boot_gate.go`, `socket.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 177 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p8_<area>_test.go` (for example `p8_ephemeral_test.go`).

Prefix every helper you add with `p8`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `internal/control/ephemeral.go` | 31.4 % | 127 | 47-48, 52-53, 58-65, 67, 78, 82-85, 95-96, 110-132, 134-146, 148-164, 166-167, 169-188, 190-203, 205-206, 208-209, 211-217, 219, 221-226, 229-239, 243-257, 259, 275-276, 278-279, 282, 303-304 |
| `internal/control/boot_gate.go` | 67.9 % | 27 | 18-19, 21-22, 50-51, 58-60, 78-79, 81-83, 98-99, 118-124, 129-130, 141-152, 157-158 |
| `internal/control/socket.go` | 72.9 % | 23 | 29-30, 35-36, 41-44, 47-48, 69, 96-98, 107-108, 116-117, 120-121, 127-128, 133-134, 137-138, 144-145, 147-149, 160-161, 171-172, 174-175, 178-179, 181-182, 184-185 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P8/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P8/c.out | grep <file>
   ```
