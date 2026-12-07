# P3: coverage pass 2, `status.go`, `container.go`, `kube_context.go`, `output.go`, `render.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 166 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p3_<area>_test.go` (for example `p3_status_test.go`).

Prefix every helper you add with `p3`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `cmd/mach/status.go` | 70.6 % | 52 | 68-72, 74-79, 82-106, 173-176, 178, 180, 182, 187-189, 193-197, 206-207, 211-212, 218, 245-246, 261-264, 286-287, 313-314, 316-317, 330-331, 337-338, 352-353, 360-361, 374-376, 378-383, 391-392, 398-399, 403 |
| `cmd/mach/container.go` | 0.0 % | 51 | 16-24, 26-35, 37, 41-52, 54-64, 66-74, 76-80, 82-83, 85-86, 88 |
| `cmd/mach/kube_context.go` | 50.0 % | 30 | 23-24, 27-31, 46-48, 57, 62-66, 79-80, 82-83, 85-86, 91-92, 96, 98, 100, 102, 104-107, 117-126 |
| `cmd/mach/output.go` | 55.8 % | 19 | 25, 29, 33, 41-45, 47-48, 53-57, 59-60, 70, 80, 86, 88 |
| `cmd/mach/render.go` | 88.1 % | 14 | 47-48, 60, 84-85, 90-91, 105, 124, 204-205, 210-214, 223-224, 230, 235-236 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P3/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P3/c.out | grep <file>
   ```
