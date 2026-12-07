# P2: coverage pass 2, `tui_resources.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 180 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p2_<area>_test.go` (for example `p2_tui_resources_test.go`).

Prefix every helper you add with `p2`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `cmd/mach/tui_resources.go` | 28.6 % | 180 | 42, 59-63, 66-68, 71-72, 77, 88-92, 96-97, 100-101, 111-112, 117-125, 148-156, 160-165, 167-172, 176-181, 191, 196-210, 214-219, 223-228, 231, 236-250, 254-259, 262, 267-281, 285-289, 299, 311-314, 328-330, 332-336, 338-339, 347, 351, 353-364, 366-370, 373, 386, 388-394, 397-398, 403, 407, 409-419, 422-423, 431, 435, 437-453, 455-460, 462, 465-466 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P2/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P2/c.out | grep <file>
   ```
