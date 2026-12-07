# P1: coverage pass 2, `main.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 239 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p1_<area>_test.go` (for example `p1_main_test.go`).

Prefix every helper you add with `p1`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `cmd/mach/main.go` | 59.7 % | 239 | 51-52, 56-69, 71-73, 80, 90-91, 119-127, 130-137, 139-143, 146-157, 159-164, 166, 169-174, 177-182, 190-210, 212-214, 217-219, 221-228, 230-235, 237, 240-245, 248-253, 256-261, 264-268, 276-278, 281-295, 300-302, 310, 323, 333-339, 356-367, 379, 382-389, 391-393, 396, 398, 400, 403, 406-407, 409-410, 428-430, 432-433, 435-436, 439-441, 449-453, 463-465, 467-468, 470-471, 473-474, 476-481, 485-486, 501, 514-515, 518, 523-526, 528-529, 531-532, 534-535, 537-538, 540-541, 543-548, 551-554, 562-563, 565-567, 574-575, 584-586, 618-619, 628-629, 632-633, 635-636, 733-734, 762-763, 788, 819, 825-830, 866-867, 895-897, 899-901, 904-906, 909-910, 918-920, 976-977, 985-986, 1046-1050 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P1/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P1/c.out | grep <file>
   ```
