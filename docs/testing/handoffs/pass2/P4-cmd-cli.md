# P4: coverage pass 2, `logs.go`, `portal.go`, `tui.go`, `complete.go`, `transfer.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 193 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p4_<area>_test.go` (for example `p4_logs_test.go`).

Prefix every helper you add with `p4`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `cmd/mach/logs.go` | 80.2 % | 45 | 48-50, 56-57, 92-93, 105-106, 112-113, 175-176, 204, 208, 214-227, 232-233, 248-249, 251-252, 264-265, 270-272, 287, 289-290, 306-308, 310-312, 315-317, 319-321, 324-326, 334-335, 355-357, 364-365, 372-373, 385-387 |
| `cmd/mach/portal.go` | 74.1 % | 44 | 81-83, 99-100, 105-106, 109-110, 124-126, 129-131, 138-140, 146-147, 153-165, 168-169, 180-182, 190-193, 200, 202-203, 205-208, 213-214, 217-218, 221-222, 224-228, 233, 235, 254-255, 289-290 |
| `cmd/mach/tui.go` | 66.7 % | 40 | 29-30, 41-42, 64-68, 71-82, 91-92, 98-99, 109-110, 118-119, 137-138, 170-173, 194-195, 213-233 |
| `cmd/mach/complete.go` | 81.9 % | 37 | 32-42, 46-56, 74-75, 91, 94-95, 168-169, 228-235, 237, 279-280, 290-291, 302, 327, 360, 365-366, 369-370, 379 |
| `cmd/mach/transfer.go` | 64.9 % | 27 | 24-26, 29-30, 33-35, 41-43, 46-47, 54-55, 61-64, 67-68, 70-71, 78-79, 81-82, 89-90, 92-93, 115-116, 119-124, 134-135, 140-142 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P4/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P4/c.out | grep <file>
   ```
