# U7: `internal/control` ephemeral, server, launchd, logs, config, dns

**Owns:** new `internal/control/server_cov_test.go`. You may add seams in `ephemeral.go`, `server.go`, `launchd.go`, `logs.go`, `config.go`, `dns.go` and `socket.go`.

Raise each to ≥ 95 %:
- **ephemeral:** `vm run --rm` lifecycle and cleanup on every failure.
- **server:** `Serve` startup and shutdown paths, socket activation versus a direct listen, peer verification failures, `GetMachine`/`ListMachines`/status RPCs, and event watch cursors.
- **launchd:** plist generation for every agent, the ownership checks, install, uninstall and restart via a fake `launchctl` runner, and the logs directory creation.
- **logs:** `StreamMachineLogs` worker, console and previous, and follow cancellation.
- **config and dns:** get, set and list validation for every key; enable and disable, and the resolver file states.
