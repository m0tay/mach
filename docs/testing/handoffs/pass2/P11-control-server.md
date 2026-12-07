# P11: coverage pass 2, `server.go`, `launchd.go`, `proxy.go`, `activation_darwin.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 276 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p11_<area>_test.go` (for example `p11_server_test.go`).

Prefix every helper you add with `p11`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `internal/control/server.go` | 38.6 % | 102 | 64-71, 74-79, 89-104, 106-137, 139-164, 188-210, 212-223, 229-230, 234, 240-241, 254-255, 282-283, 286-287, 289-290, 317-318 |
| `internal/control/launchd.go` | 57.9 % | 83 | 33-34, 58-59, 84-85, 115-116, 120-121, 125-126, 128-129, 133-134, 143-144, 147-148, 155-156, 160-161, 168-169, 173-174, 177-178, 181-193, 195-198, 204-205, 207-208, 211-212, 217-218, 220-221, 227-233, 235-237, 241-244, 246-258, 264, 268-272, 274-277, 279-289, 291, 301-302, 305-306, 316-317, 319-320, 334, 337-338, 347-348, 353-354, 363, 373-374, 385-389 |
| `internal/control/proxy.go` | 0.0 % | 49 | 16-39, 41-47, 50-53, 55-56, 58-61, 63-69, 74-88 |
| `internal/control/activation_darwin.go` | 0.0 % | 42 | 16-27, 29-34, 36, 38-68 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P11/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P11/c.out | grep <file>
   ```
