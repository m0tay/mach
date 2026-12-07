# E3: e2e for Docker, K3s and `container` commands

**Owns:** `tests/e2e/engine_test.go`. Build on the merged E1 harness (`tests/e2e/harness`): read its README and API first, and don't change it except by adding small helpers, listed in your report.

You can't run VMs in your sandbox. Write the cases so they compile (`go vet -tags e2e ./tests/e2e/...`) and are obviously correct; the coordinator runs them live and sends you failures. Every case calls `harness.Covers("group verb")` for each command it exercises, uses `e.Name`, and leaves nothing behind.

Cover:
- `docker enable|disable|start|stop|restart|status|logs`;
- `docker --context mach run -d -p 127.0.0.1:0:80 nginx:alpine`, then the port answers from the Mac and the published port shows in `network status`;
- `docker import` rejection paths;
- `k8s status`;
- `k8s kubeconfig`, then `kubectl --context mach` creates a deployment and a service, the pod is reachable through the service's published or forwarded port, then cleanup;
- that Docker images don't appear in K3s containerd (the documented separation);
- `container setup|start|stop|status|doctor|dns` (gated on Apple's `container` CLI being present).

Engines are slow: one engine per test run, shared by these cases, under `harness.Require(t, harness.Docker)` and `harness.K3s`.
