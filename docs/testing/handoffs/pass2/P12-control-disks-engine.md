# P12: coverage pass 2, `machine_disks.go`, `engine.go`, `engine_provision_flow.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 211 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p12_<area>_test.go` (for example `p12_machine_disks_test.go`).

Prefix every helper you add with `p12`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `internal/control/machine_disks.go` | 68.5 % | 100 | 50-51, 54-55, 58-59, 61-62, 64-65, 68-69, 74-75, 79-80, 84-87, 92-93, 100-101, 104-105, 108-109, 111-112, 114-117, 123-126, 133-134, 136-139, 144-145, 156-157, 160-161, 164-165, 167-168, 171-172, 182-184, 188-189, 191-192, 194-195, 197-198, 200-201, 207-208, 212-215, 218-219, 222-223, 227-228, 233-234, 237-238, 241-242, 245-246, 248-249, 251-252, 255-258, 262-265, 268-269, 276-277, 279-280, 283-284, 286-287, 289-290, 292-294, 297-299, 312, 318-319, 322-323, 326-327, 330-331, 335-336, 339-341, 347-348, 351-352, 355-356, 360-361, 380-381, 384-385, 390-391, 399-400, 403-404, 408-409, 411-412, 416-417, 419-420, 423-424, 428-429, 434-435, 442-443, 445-446, 449-450, 458, 471-472, 476-477, 484-485, 488-489, 499, 508 |
| `internal/control/engine.go` | 47.3 % | 58 | 16-31, 33, 37, 39-44, 46, 48-61, 68-87, 103-104, 112-119, 126, 129-130, 145-146, 154-155, 159-160, 168, 176-177, 192-193 |
| `internal/control/engine_provision_flow.go` | 35.4 % | 53 | 23-32, 35-53, 56-75, 86, 90-100, 102-103, 111-112, 116-117, 119-120, 128-129, 132, 147-149 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P12/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P12/c.out | grep <file>
   ```
