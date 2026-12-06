# TUI resource views plan

## Goal

`machctl` with no command becomes a k9s-style console for everything Mach runs. Typing `:` and a resource name switches the main table to that resource. `Tab` completes view names and aliases, each view has keys for its own actions, and `d` describes the selected row.

```
:vm            VMs (today's view)                 s x r D, enter shell, l logs
:containers    Docker containers (:docker, :ctr)  s x r D, l logs, enter exec shell
:images        Docker images                      D remove
:pods          K3s pods, all namespaces (:k8s)    l logs, D delete, enter exec shell
:deployments   K3s deployments (:deploy)          r rollout restart
:services      K3s services (:svc)
:nodes         K3s nodes
:network       published ports and NAT addresses
:dns           DNS listener and resolver state
:config        controller settings
:system        controller status and engine VMs
:pods kube     same view, rows filtered by "kube"
:q             quit
```

The header shows the current view and its row count, for example `mach 0.22.0 · pods (12)`. `/` still filters within a view, and `esc` steps back out of panes and filters.

## Design

- **Views as resources.** Every view implements `tui.Resource` in `internal/tui/resource.go`, the contract. The dashboard is a generic engine: a table with columns that drop by priority, row actions, a describe/output pane, and the `:` view switcher. The VM view becomes one more Resource, built on the existing `Backend`.
- **Docker** is reached through the Engine REST API on Mach's relayed socket, `~/.mach/run/docker.sock`, using plain `net/http` over a Unix socket in a new package `internal/dockerapi`. It adds no new dependency.
- **K3s** is reached through the Kubernetes REST API at `127.0.0.1:<k3s port>`. The client certificates come from the controller, as `machctl k8s kubeconfig` already gets them (`readK3sKubeconfig` + `kubecontext.Build`). This is a new package `internal/kubeapi`, using `net/http` with `crypto/tls`, and it adds no client-go.
- **Status views** (network, dns, config, system) come from the controller gRPC calls that the matching `machctl … status/list` commands already use.
- **Engines stopped?** `List` returns an error, and the view shows it with the fix, for example `docker engine is stopped — machctl docker start`.
- **Shells** use `tea.ExecProcess`: `mach -m VM` for VMs, `docker --context mach exec -it ID sh` for containers, and `kubectl --context mach exec -it -n NS POD -- sh` for pods. If the CLI isn't installed, the view says so.

## Tasks

Wave 1 has four agents in parallel. Wave 2 has two, also in parallel. The coordinator finishes. Each agent has its own worktree off `main`, leaves its changes uncommitted, and gets its own `TMPDIR`/`GOCACHE` under `/private/tmp/mg-N`. Run each one with `codex exec -m gpt-5.6-luna -s workspace-write --add-dir /private/tmp/mg-N -C <worktree> -o <report> - < handoff`.

| # | Task | Owns these files | Wave |
| --- | --- | --- | --- |
| 1 | Docker Engine API client | `internal/dockerapi/*` | 1 |
| 2 | Kubernetes API client | `internal/kubeapi/*` | 1 |
| 3 | `:` command-line engine | `internal/tui/cmdline.go`, `cmdline_test.go` | 1 |
| 4 | Generic resource table | `internal/tui/table.go`, `table_test.go` | 1 |
| 5 | Dashboard engine and VM resource | `internal/tui/tui.go`, `tui_test.go`, `vmresource.go`, `backend.go` | 2 |
| 6 | Resource adapters in cmd | `cmd/mach/tui_resources.go`, `tui_resources_test.go`, the `tui.Run` call in `main.go` | 2 |
| C | Merge, `just check/test/build/test-cli`, live tmux test, release v0.22.0 | | |

The handoffs are in the coordinator's scratchpad, one per task, and their full text matches the task descriptions below.

1. **Docker client.** `dockerapi.New(socket)`. It provides:
   - `Containers(ctx, all)` and `Images(ctx)`;
   - `Start`, `Stop`, `Restart`, `RemoveContainer(force)` and `RemoveImage(force)`;
   - `Logs(ctx, id, tail)`, which demultiplexes the 8-byte stream headers;
   - `Inspect(ctx, kind, id)`, which returns indented JSON;
   - `Ping`.

   It uses API version negotiation (`/_ping`, then the `/v1.xx` prefix), and is tested against `httptest` on a Unix socket.
2. **Kubernetes client.** `kubeapi.New(kubecontext.Spec)`. It provides:
   - `Pods`, `Deployments`, `Services` and `Nodes` across all namespaces, with kubectl-like summary fields: ready `1/1`, status, restarts and age;
   - `PodLogs(tail)` and `DeletePod`;
   - `RestartDeployment`, which patches the `restartedAt` annotation the way `kubectl rollout restart` does;
   - `Get(kind, ns, name)`, which returns YAML.

   It's tested against an `httptest` TLS server.
3. **Command-line engine.** It's pure logic:
   - parse `:name [filter]`;
   - resolve aliases;
   - provide Tab completion that fills the common prefix, then cycles, over names and aliases with descriptions;
   - recognise the built-ins `q`, `quit` and `help`;
   - keep a history that remembers the draft you were typing.
4. **Resource table.** It's pure rendering and state:
   - drop columns by priority to fit the width, with ANSI-safe truncation;
   - keep the selection clamped;
   - filter across cells;
   - colour states;
   - render the header row and the body for a given width and height.
5. **Dashboard engine.** It reworks `tui.go` on top of tasks 3 and 4:
   - views are a `[]Resource`, with VM first as `vmresource.go` over `Backend`, and `Run(ctx, b, version, extra ...Resource)`;
   - add the `:` prompt with a candidate popup, the header breadcrumb, a per-view action hint line, and a confirm flow;
   - the describe/output pane reuses the logs pager;
   - refresh the current view every 2 seconds;
   - every existing behaviour stays, under its existing tests.
6. **Resource adapters.** It builds every other `tui.Resource` in `cmd/mach`:
   - containers, images, pods, deployments, services and nodes, on tasks 1 and 2, with the K3s client built lazily from the controller kubeconfig;
   - network, dns, config and system, from the controller RPCs;
   - shell and exec actions, plus a clear unavailable state when an engine or CLI is missing.

   It passes them to `tui.Run`.
