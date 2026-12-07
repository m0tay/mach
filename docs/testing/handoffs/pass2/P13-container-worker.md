# P13: coverage pass 2, `engine.go`, `setup.go`, `dns.go`, `config.go`, `ephemeral.go`

**Goal:** each file below reaches **≥ 95 % statement coverage**, through tests of real behaviour. Today they have 135 uncovered statements.

**Owns:**
- the production files below (seams only);
- one new test file per package, named `p13_<area>_test.go` (for example `p13_engine_test.go`).

Prefix every helper you add with `p13`. Other agents work in the same packages at the same time, so don't edit anyone else's test files or production files.

| File | Now | Uncovered | Uncovered line ranges (from `just coverage`) |
| --- | ---: | ---: | --- |
| `internal/applecontainer/engine.go` | 78.7 % | 37 | 29, 31-32, 54-55, 58-61, 69-72, 86, 93-94, 96-97, 104-105, 129-130, 143-144, 162-163, 170-171, 173-174, 181-182, 189-190, 217-218, 225-226, 244-245, 248-249, 258-259, 279-283, 286-294, 318-319, 321-322 |
| `internal/applecontainer/setup.go` | 61.5 % | 30 | 36-39, 42-45, 50-51, 54-55, 58-59, 69-70, 80-81, 90-91, 94-99, 101-114, 119-120, 129-130 |
| `internal/applecontainer/dns.go` | 75.0 % | 21 | 27-28, 38-39, 42-43, 52-53, 61-62, 69-70, 73-74, 83-84, 87-88, 98-99, 105-106, 108-109, 118-122, 137-138, 141-142, 147-149, 151-153 |
| `internal/worker/config.go` | 37.0 % | 29 | 26-27, 53-54, 58-60, 65-70, 75-83, 86-101, 103, 118-119 |
| `internal/worker/ephemeral.go` | 50.0 % | 18 | 15-21, 27-36, 42-43, 46-47, 49-50, 57-58, 66-67, 72-73 |

**How to work:**
1. Read each uncovered range and decide what input or state reaches it: an error branch, an edge case, a flag combination, a cancelled context, a malformed file.
2. Write table tests that drive those inputs through the public or package-level function and assert the result: the output, the error text or gRPC code, or the files on disk.
3. Where a branch can only be reached by calling the OS, a VM, or another process, add a package-level `var` seam in **your** production file and fake it in the test. Name the seam after what it does.
4. **Untestable code:** if a range truly can't be reached without real hardware (Virtualization.framework, AppKit, launchd itself), say which range and why in your report. If the whole file is like that, propose it for the exclusion list in `coverage/thresholds.json`. Don't game coverage.
5. Check your progress with:

   ```
   go test -cover -coverprofile=/private/tmp/mg-P13/c.out ./<pkg>
   go tool cover -func=/private/tmp/mg-P13/c.out | grep <file>
   ```
