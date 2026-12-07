# U3: `cmd/mach` dashboard resources, status, kube context

**Owns:** new `cmd/mach/resources_cov_test.go`. You may add seams in `cmd/mach/tui_resources.go`, `status.go` and `kube_context.go`.

Raise to ≥ 95 %:
- `cmd/mach/tui_resources.go` (15 %): every Resource's `Name`, `Aliases`, `Columns`, `List`, `Actions`, the action `Run`/`Interactive` command building, and `Describe`.
  - Use `httptest` Docker Engine and Kubernetes servers (see `internal/dockerapi` and `internal/kubeapi` tests for fixtures) and a fake controller.
  - Cover the stopped-engine and missing-CLI error rows.
- `cmd/mach/status.go` (40 %): each status renderer, text and JSON, healthy and degraded.
- `cmd/mach/kube_context.go` (5 %): writing, merging and removing the `mach` kubeconfig context, error paths, and file permissions.
