# P14: coverage pass 2, `client.go`, `server.go`, `dns.go`, `probe.go`, `fdpass.go`, `client.go`, `state.go`, `tui.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 160 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p14_<area>_test.go` (for example `p14_client_test.go`).

Prefix every helper you add with `p14`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `internal/kubeapi/client.go` | 83.8 % | 24 | 52-53, 56-57, 105-111, 136-137, 166-167, 172-176, 206-207, 217-218, 226-227, 283-284, 311-312, 319-320, 331-332, 347-350, 352 |
| `internal/machdns/server.go` | 81.6 % | 23 | 47-48, 55-56, 62-63, 95-96, 103, 106-107, 118-119, 127-128, 130-131, 147-150, 152, 158-159, 165-166, 187, 190-191, 205-208, 230-231, 238-239 |
| `internal/machdns/dns.go` | 84.5 % | 15 | 38-39, 41-42, 50-51, 56-57, 93-94, 102-103, 110-111, 126, 134-135, 144-145, 147-148, 150-151, 156-157, 161-162, 164-165 |
| `internal/machdns/probe.go` | 70.0 % | 12 | 24-25, 28-29, 32-33, 35-36, 40-41, 43, 49-50, 54-55, 57-58, 63-64, 66-67, 70-71 |
| `internal/fdpass/fdpass.go` | 84.2 % | 15 | 47, 104, 108-109, 123-124, 128-129, 135-136, 145-146, 159-161, 172-173, 176-177, 179-180, 187-188 |
| `internal/dockerapi/client.go` | 91.5 % | 12 | 68-69, 177-178, 185-186, 190-191, 194-195, 198-199, 213-214, 224, 230-231, 255-256, 268-269, 284-285 |
| `internal/legacy/state.go` | 77.4 % | 19 | 96-97, 99-100, 114-115, 118, 122-124, 126-130, 135, 137-138, 149-150, 158-159, 162-163, 183-184, 187-188, 206-207 |
| `internal/tui/tui.go` | 93.3 % | 40 | 131-139, 142, 147, 164, 250-251, 388-389, 393-395, 448-450, 454-458, 580, 596-597, 615-616, 625-626, 645, 704, 778-782, 784-788, 843-844, 867-868, 881-882, 1033 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P14/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P14/c.out | grep <file>
   ```
