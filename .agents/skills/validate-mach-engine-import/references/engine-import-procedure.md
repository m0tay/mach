# Engine Import Procedure

Verified against `cmd/mach/commands.go`, `cmd/mach/main.go`, `internal/control/docker_import.go`, `internal/control/k3s_relay.go`, and `docs/GO_PORT_PLAN.md`. Baseline capture and scratch signing follow `$validate-mach-go-live` (build `./cmd/mach` to `$scratch/machd`, `codesign --force --entitlements entitlements.plist --sign -`, symlink `machctl` and `mach` to it). The scratch controller is `$scratch/machd` run with the private `MACH_HOME`; readiness is a successful `machctl system status`, not a socket file.

## Preconditions

- Explicit user approval to stop the Rust Docker/K3s service and `mach-system`.
- Free space of about twice the source `disk.raw` (copy plus Go-owned import), plus the log directory.
- `machctl docker import` requires a clean absolute, symlink-free source directory outside `MACH_HOME`; it rejects active sources and an existing Go `mach-system`/`mach-docker`.

## Sequence

1. Scratch layout: `scratch=/private/tmp/mach-go-engine-live-$(date +%s)`; `mkdir -m 700` for `$scratch`, `$scratch/state`, `$scratch/docker-config`.
2. Record: `shasum -a 256 ~/.mach/machines/mach-system/{machine.yaml,disk.raw,efi_vars.bin}`, `docker context show`, `docker context ls --format '{{.Name}} {{.DockerEndpoint}}'`, `kubectl config current-context`, and the Rust engine state from the installed Rust `machctl` status commands (confirm names with its `--help`).
3. Stop the Rust Docker/K3s service and `mach-system` with the installed Rust CLI; confirm the VM process is gone.
4. Copy with `cp -c` the three files into `$scratch/source-mach-system` (outside `state`), then hash the copy; hashes must equal step 2.
5. `export MACH_HOME=$scratch/state DOCKER_CONFIG=$scratch/docker-config`, start the signed controller, then run `machctl docker import $scratch/source-mach-system` (10 minute CLI deadline; `--json` is not accepted here), `machctl docker enable`, `machctl docker start` (5 minute deadline each).
6. Status: `machctl docker status --json`, `machctl k8s status --json` (TCP reachability only). Cluster health needs `kubectl --kubeconfig $TASK_KUBECONFIG --context mach ...`, where the kubeconfig is `kubectl config view --raw --flatten > $TASK_KUBECONFIG; chmod 600`. The Go relay port defaults to 26443; make it match the server port in the copied kubeconfig.
7. Docker: `docker --context mach` under the private `DOCKER_CONFIG`; confirm the baseline images and containers; create `docker volume create --label io.machvm.test=<unique>` and write a known value.
8. K3s: a reader pod mounting an existing PVC read-only that prints known content. A writer Job is not proof because Kubernetes may rerun it.
9. Resilience: `machctl docker restart`; replace the private controller gracefully and re-check; `kill -KILL <private controller PID>` (verify its command line first), restart it, wait for a successful status RPC, and re-check Docker and K3s.
10. Re-hash the original and the copy; both must match step 2.
11. Cleanup: delete only the exact fixtures (volume, pod/PVC reader), preserving failure logs first. Stop the private controller and its worker (`docker stop` alone leaves the worker running). Restart the Rust engine only if needed to delete fixtures that live in Rust-visible state, then restore its recorded enabled/running state. Remove `$scratch` with `find "$scratch" -xdev -depth -delete` after confirming the path.
12. Re-list contexts, kube context, launchd jobs, and processes against the recorded baseline.

## Pitfalls

- Import is a full sequential disk copy, not an APFS clone; earlier runs used about 24 GB scratch.
- Guest provisioning runs on every boot, so any `bootcmd` additions must be idempotent.
- The CLI creates or updates only a `mach` Docker context with Mach's marker; a foreign `mach` context is preserved. Under a private `DOCKER_CONFIG` the real one is untouched.
- Status success, unit tests, or a completed import do not prove workloads are ready.
- Default DNS listener `127.0.0.1:5354` can collide with the Rust release; set `MACH_DNS_ADDRESS` to a task-owned port if DNS is started.
