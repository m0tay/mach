# P10: coverage pass 2, `docker_backend.go`, `docker_guest.go`, `docker_machine.go`, `docker_relay.go`, `k3s_relay.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 238 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p10_<area>_test.go` (for example `p10_docker_backend_test.go`).

Prefix every helper you add with `p10`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `internal/control/docker_backend.go` | 24.1 % | 110 | 30-31, 33-35, 37-41, 48, 54-55, 58-59, 67-72, 84-86, 90-95, 101-102, 105-106, 109-113, 126-138, 140, 142, 144, 154-156, 158-160, 162-167, 169-203, 205-206, 208-209, 211-216, 222-232, 234, 236-239, 241-248 |
| `internal/control/docker_guest.go` | 57.4 % | 40 | 42-43, 48-49, 51-52, 57-58, 60-61, 68-69, 73, 80-81, 90-91, 94-95, 101-102, 105-106, 110-125, 131-132, 137-138, 140-141, 146-147, 149-150, 155-161, 164, 169-173 |
| `internal/control/docker_machine.go` | 82.1 % | 15 | 24-25, 46-47, 59-60, 67-68, 74-75, 86-87, 90-91, 111-112, 117-118, 120-121, 124-127, 129-130, 139-140 |
| `internal/control/docker_relay.go` | 54.6 % | 59 | 23-24, 29-30, 33-50, 52-76, 78-81, 83-88, 94-95, 102-103, 130, 135-136, 142-145, 161-162, 168-169, 191, 193, 198-199, 201-202, 212-213 |
| `internal/control/k3s_relay.go` | 77.8 % | 14 | 27-28, 30, 32-33, 35, 43-44, 47-48, 51-52, 55-57, 77, 103, 108-109 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P10/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P10/c.out | grep <file>
   ```
