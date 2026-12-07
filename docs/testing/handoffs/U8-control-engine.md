# U8: `internal/control` Docker and K3s engine paths

**Owns:** new `internal/control/engine_cov_test.go`. You may add seams in `docker_backend.go`, `docker_import.go`, `docker_relay.go`, `docker_machine.go`, `docker_guest.go`, `docker_policy.go`, `engine.go`, `engine_provision.go`, `engine_provision_flow.go`, `k3s_relay.go`, `legacy_engines.go` and `portfwd.go`.

Raise each to ≥ 95 %. `docker_backend.go` (1 %) and `engine_provision_flow.go` (13 %) are the big ones. Put a `dockerBackend`/guest seam behind an interface if needed. Cover:
- enable, disable, start, stop and restart state machines, including every error transition;
- the provisioning flow steps and resume after failure;
- import validation (`docker import` of a stopped engine directory: bad layout, a running engine, permission errors);
- relay start, stop and reconnect;
- published-port forwarding add and remove on a `127.0.0.1` bind.
