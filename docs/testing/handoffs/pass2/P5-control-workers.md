# P5: coverage pass 2, `workers.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 177 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p5_<area>_test.go` (for example `p5_workers_test.go`).

Prefix every helper you add with `p5`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `internal/control/workers.go` | 55.4 % | 177 | 58-71, 80-81, 91-92, 114-116, 119-121, 123-128, 131-133, 137-138, 140-141, 146, 149-150, 154-155, 157-158, 163-164, 167-168, 171-172, 176-177, 180-181, 191-192, 196-197, 202-206, 209-210, 212-238, 244-245, 247-248, 252-255, 260-261, 263-267, 271-272, 284-285, 289-290, 292-296, 302-305, 307-311, 313-317, 340-342, 349-350, 358-359, 371-372, 387-388, 393-399, 401, 403-404, 406-408, 410-413, 416-426, 428, 430, 432-434, 437, 441-449, 453-477, 479, 481-483, 490-491, 497, 517, 566-574, 578-586, 614-615, 618, 652-653 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P5/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P5/c.out | grep <file>
   ```
