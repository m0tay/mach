# P9: coverage pass 2, `docker_import.go`, `migration.go`, `legacy_engines.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 212 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p9_<area>_test.go` (for example `p9_docker_import_test.go`).

Prefix every helper you add with `p9`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `internal/control/docker_import.go` | 71.8 % | 118 | 52-53, 64-65, 88-89, 95-96, 100-101, 104-107, 110-111, 114-115, 125-126, 128-129, 132-133, 135-136, 141-142, 144-145, 148-149, 151-152, 156-159, 163-164, 179-180, 182-183, 191-192, 194-195, 197-198, 200-201, 203-206, 219, 222-223, 226-227, 231-232, 234-235, 238, 274-275, 278-279, 283-285, 290, 298-301, 307-309, 311-313, 316-317, 321-323, 327-329, 331-333, 341-343, 354-356, 373-375, 381-382, 401-402, 404-407, 415-416, 420-421, 425-427, 432-433, 435-436, 444-445, 447-448, 455-456, 460-461, 466-467, 469-470, 473-474, 478-479, 481-482, 484-485, 489-490, 497-498, 504-505, 514-515, 518-519, 524-525, 527-528, 530-531, 535-538, 541-542, 552-553, 559-560, 564-565, 568-569, 573, 587-588, 598-599, 616-617, 619-620, 624-625, 628-635, 639-643, 649-650, 666-667, 674-675, 680-681, 690-691 |
| `internal/control/migration.go` | 77.7 % | 42 | 28-29, 54-55, 64-65, 70-71, 76-77, 80-81, 88-89, 97-98, 102-103, 108-109, 117-118, 125-126, 128-129, 131-132, 136-137, 139-140, 147-148, 153-154, 158-159, 162-163, 166-167, 176-177, 180, 194-195, 198-199, 202-203, 205-206, 219-220, 228-229, 232-233, 246-247, 255, 265-268, 270-271, 275-276, 320-321, 323-324, 326-327, 329-330, 332-333, 340-341 |
| `internal/control/legacy_engines.go` | 38.1 % | 52 | 22-23, 28-59, 61, 63, 65, 67, 69, 72-83, 100-104, 116, 119-120, 122-124, 140-141, 144-145 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P9/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P9/c.out | grep <file>
   ```
