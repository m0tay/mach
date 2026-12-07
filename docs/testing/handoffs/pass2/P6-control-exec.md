# P6: coverage pass 2, `exec.go`, `transfer.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 186 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p6_<area>_test.go` (for example `p6_exec_test.go`).

Prefix every helper you add with `p6`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `internal/control/exec.go` | 34.7 % | 143 | 26-39, 41-46, 49-55, 57-65, 67-70, 72-73, 75-78, 80-81, 83, 85, 87-88, 90, 92, 94-96, 103-111, 113, 121, 123, 127-128, 137-138, 141, 145-146, 154-168, 170-171, 174-175, 181-185, 187, 202, 209-223, 231-241, 251-252, 269-270, 281-289, 291-292, 295-297, 303-324, 367-368, 371, 380-383, 386-387, 389-390 |
| `internal/control/transfer.go` | 48.8 % | 43 | 26-27, 37-38, 42, 44-60, 62-66, 68-91, 129-130, 141-142, 144-145, 150-153 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P6/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P6/c.out | grep <file>
   ```
