# Live validation matrix

| Change area | Minimum validation |
| --- | --- |
| CLI routing, arguments, user, working directory, file transfer | `just test-cli` |
| VMM boot, NAT, DNS, VirtioFS, clone isolation, Rosetta | `just test-live` |
| Infrastructure Docker tunnel or context | `machctl docker status`, host `docker --context mach version`, affected live suite |
| Published ports | Start a task-owned container on an allocated port and probe host `127.0.0.1` |
| K3s | Check `machctl k8s status` and the affected `kubectl --context mach` behavior without assuming Docker image availability |
| DNS/proxy/TLS | Check daemon and resolver state, then probe the exact configured name and protocol |

Before and after testing, capture `machctl list --system`, the configured default machine, relevant daemon status, and task-owned container names. Preserve logs before removing a failed fixture.
