# Mach architecture contracts

## CLI ownership

- `mach` is the transparent guest interface: shell, unchanged guest commands, portal selection/environment flags, help, and version.
- Guest words such as `start`, `stop`, `docker`, and `list` remain guest commands. Host lifecycle and menu operations belong to `machctl`.
- `machctl` owns administration and infrastructure services. A capability must not be implemented in both binaries.

## Infrastructure ownership

- Docker and K3s use `mach-system` but keep separate image stores.
- Host Docker uses the `mach` context and the tunneled socket at `~/.mach/run/docker.sock`.
- Published ports, local domains, and TLS require healthy guest services plus the corresponding host daemons.

## Trust boundaries

- VirtioFS host shares (`--share-users` for `/Users`, `--share PATH[:ro]` per directory) give guest processes access to the shared host paths, at the same path in the guest; read-only shares are enforced by the host. Shares never cover Linux system directories.
- The bridge is not localhost-only; it validates peers while listening on `0.0.0.0:32222`.
- Mach uses a dedicated SSH key to avoid agent key exhaustion and authentication ambiguity.

## State and import boundaries

- Mach is Go-only; the Rust implementation (v0.15.0) is retired and survives only in git history and the `v0.15.0` tag. No Go code may call or coordinate with Rust binaries.
- Go keeps `~/.mach` as its state root. Rust-era contents are user data: disks, images, and Docker/K3s state enter only through explicit, copy-only import (`machctl docker import`, `machctl system migrate`, `internal/legacy`), never through in-place migration or rollback.
- Tests and live suites use a private `MACH_HOME`, never `~/.mach`, and never boot or mutate an original Rust-era disk.
- Check same-port collisions: the controller DNS listener defaults to `127.0.0.1:5354`, so live runs use a task-owned `MACH_DNS_ADDRESS`. Apply the same scrutiny to other defaults.

## Evidence levels

1. Source inspection establishes intended implementation.
2. Unit and CLI tests establish deterministic local behavior.
3. Live VM tests establish boot, network, mount, translation, and service behavior for the tested host and images.
4. Benchmarks are required for numeric performance or competitor comparisons.
