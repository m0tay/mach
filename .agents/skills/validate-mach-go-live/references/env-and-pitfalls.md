# Env Vars And Pitfalls

Verified against `justfile`, `tests/test_go_vm.sh`, `tests/test_go_legacy_bootstrap.sh`, and `internal/control/`.

## Recipes

| Recipe | Runs | Scratch dir |
| --- | --- | --- |
| `just test-go-live` | `./tests/test_go_vm.sh` | `/tmp/mach-go-vm.XXXXXX` |
| `just test-go-live-isolated` | `MACH_GO_ISOLATED_ONLY=1 ./tests/test_go_vm.sh` (no `/Users` share, Rosetta, or vmnet) | same |
| `just test-go-legacy-bootstrap` | `./tests/test_go_legacy_bootstrap.sh` | `/tmp/mach-go-legacy.XXXXXX` |
| `just test-go-migration DIR` | `./tests/test_go_migration.sh DIR` (stopped Rust machine dir with `disk.raw`) | `/tmp/mach-go-migrate.XXXXXX` |

Each script exports `MACH_HOME=$scratch/state`, builds `machd` and `mach-agent` into the scratch dir, retains the scratch dir on failure, and deletes it on success. They require Apple Silicon, macOS 26+, and a non-root user (exit 5 otherwise).

## Environment variables

| Variable | Meaning |
| --- | --- |
| `MACH_HOME` | Private state root; set by the scripts to `$scratch/state`. |
| `MACH_GO_DISTROS` | Space-separated guest distros; default `"debian ubuntu"`. Other values exit 2. |
| `MACH_GO_ISOLATED_ONLY` | `1` skips the `/Users` share, Rosetta, and vmnet checks. |
| `MACH_GO_TEST_ROSETTA` | `1` adds Rosetta checks and an amd64 `mach-agent` build; incompatible with isolated mode. |
| `MACH_GO_SIGNING_IDENTITY` | `codesign` identity; default `-` (ad-hoc). vmnet needs an approved identity. |
| `MACH_GO_ENTITLEMENTS` | Entitlements plist; default `entitlements.plist`. vmnet needs `com.apple.vm.networking`. |
| `MACH_VMNET_SUBNET` | Test-owned private subnet (not 192.168.64.0/24), e.g. `192.168.75.0/24`. |
| `MACH_VMNET_GUEST_IP` | Guest IPv4 in that subnet. |
| `MACH_VMNET_TCP_PORT` / `MACH_VMNET_UDP_PORT` | Unused outside host ports forwarded to guest 18080/tcp and 18081/udp. |
| `MACH_VMNET_PROBE_HOST` | Host address for the outside probe; default `127.0.0.1`. |
| `MACH_DNS_ADDRESS` | Controller DNS listen address (`internal/control/dns.go`); default `127.0.0.1:5354`. |

Setting any `MACH_VMNET_*` in non-isolated mode requires all four plus the signing variables. Use `env -u MACH_VMNET_SUBNET -u MACH_VMNET_GUEST_IP -u MACH_VMNET_TCP_PORT -u MACH_VMNET_UDP_PORT` for non-vmnet runs.

## Capturing the exit code

```
just test-go-live-isolated; live_status=$?; echo MACH_GO_LIVE_EXIT=$live_status; exit $live_status
```

## Scratch signing (manual runs)

```
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -o $scratch/machd ./cmd/mach
codesign --force --entitlements entitlements.plist --sign - $scratch/machd
codesign --verify $scratch/machd
```

## Failure handling

1. Copy `*.log`, `*.jsonl`, and `state/run/*.log` from the retained scratch dir into a task-owned `failure-logs/<name>/` dir.
2. With the scratch `MACH_HOME` still set, run `machctl system logs --json` if the controller is reachable.
3. Delete only the exact scratch dir with `find <dir> -xdev -depth -delete`.
4. Never `pkill`. Confirm a PID's command line before `kill`.

## Pitfalls

- cloud-init NoCloud `dsmode=net` in a networkless isolated VM runs only `init-local`; provision from `bootcmd`.
- A unit without `DefaultDependencies=no` can deadlock `cloud-init-local` against `basic.target`.
- `systemctl enable --now` can hang on the Rosetta mount preflight when the tag is absent; wrap it in `timeout`.
- A stale unix socket after a controller kill is not readiness; wait for a successful `machctl system status`.
- On a cloned disk, a new seed is ignored unless the agent ID is derived from the seed at every boot.
- `write-files` cannot overwrite the running agent binary; stage a `.next` path and `mv` it.
- vmnet: `com.apple.vm.networking` is restricted, so an ad-hoc signature is `Killed: 9`. This Mac has no approved identity, so vmnet is blocked. Pre-bind the chosen ports to confirm they are free.
- Unix socket paths are length-limited: Go unit tests may fail under the long `/var/folders` TMPDIR. Use `TMPDIR=/tmp`; use `TMPDIR=/private/tmp` for the install-staging test, which rejects symlinked roots.
- The agent sandbox blocks unix and localhost sockets for `go test`; rerun outside it.
- A launchd-activated socket reports peer UID 0.
- Migration import is a full copy of `disk.raw`, not an APFS clone; check free space.
