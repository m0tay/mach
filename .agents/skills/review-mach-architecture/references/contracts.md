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

- VirtioFS host `/Users` sharing gives guest processes access to host files available through the share.
- The bridge is not localhost-only; it validates peers while listening on `0.0.0.0:32222`.
- Mach uses a dedicated SSH key to avoid agent key exhaustion and authentication ambiguity.

## Evidence levels

1. Source inspection establishes intended implementation.
2. Unit and CLI tests establish deterministic local behavior.
3. Live VM tests establish boot, network, mount, translation, and service behavior for the tested host and images.
4. Benchmarks are required for numeric performance or competitor comparisons.
