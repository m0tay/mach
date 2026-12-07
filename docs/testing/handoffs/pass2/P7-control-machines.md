# P7: coverage pass 2, `machines.go`, `images.go`, `seed.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 199 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p7_<area>_test.go` (for example `p7_machines_test.go`).

Prefix every helper you add with `p7`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `internal/control/machines.go` | 71.3 % | 142 | 59-60, 63-64, 103-104, 111-112, 114-115, 120-125, 129-130, 133-134, 136-139, 162-165, 168-175, 179-180, 186-187, 197-209, 211-218, 220-223, 232-233, 239-240, 243-244, 252-253, 255-256, 261-262, 285-286, 289-290, 293-294, 296-297, 309-310, 312-313, 315-316, 318-319, 322-323, 326-327, 330-331, 338-339, 343-344, 349-350, 353-354, 361-362, 365-368, 371-372, 375-378, 382-383, 387-388, 391-392, 394-395, 401-402, 405-406, 408-409, 421-422, 424-425, 427-428, 430-431, 433-434, 447-448, 451-452, 477-478, 484-485, 488-489, 492-493, 501-504, 506-507, 511-512, 514-518, 524-525, 527-528, 531-533, 536-539, 551-552, 555-556, 574-575, 578-579, 586-587, 594-595, 597-598, 602-603, 612-613, 616-617, 621-622, 641-642, 658-668, 685-686, 689-690, 694-695, 698-699, 707-708, 715-716, 718-719, 722-723, 730-731, 738-739, 743-745, 747-749, 751-752 |
| `internal/control/images.go` | 80.3 % | 29 | 39-40, 71-72, 75-76, 82-83, 85-86, 98-99, 120-121, 123-124, 126-127, 129-130, 145-146, 160-163, 170-171, 174-175, 181-182, 184-185, 188-189, 200, 218-219, 230-231, 233-234, 236-237, 239-240, 242-243, 245-246, 260-261, 265-266 |
| `internal/control/seed.go` | 75.2 % | 28 | 146-147, 150-151, 159-160, 163-164, 168-169, 172-173, 202-203, 282-283, 318-319, 322-323, 326-327, 330-331, 345-346, 350-351, 354-355, 358-359, 373-374, 379-380, 382-383, 397-398, 402-403, 409-410, 414-416, 419-420, 423-424, 426-427, 435-436 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P7/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P7/c.out | grep <file>
   ```
