# Networking beyond Virtualization.framework NAT

Status: implemented on `main` (unreleased) for phases 1–5 and the rootless
part of phase 6, on 2026-12-08:

- `internal/networkhelper` and `cmd/mach-networkd` (phase 1). The control
  protocol is a length-framed `SOCK_STREAM` socket, because macOS has no Unix
  `SOCK_SEQPACKET`. An attachment lives as long as the control connection that
  made it, because a datagram socketpair gives the helper no EOF when the VM
  side closes. The controller therefore keeps one helper connection per
  running named-network VM.
- The worker's `VZFileHandleNetworkDeviceAttachment` (phase 2).
- Controller state, allocation, attach, degraded and orphaned states, and
  restore (phase 3).
- `vm create --network`, `network ls|inspect|status` (phase 4).
- `programs.mach.networking` with a root LaunchDaemon (phase 5).
- The old vmnet code paths are retired.

The `TestNamedNetworkWithoutRoot` e2e test runs the helper in-process with no
vmnet interface. Its frame pump still switches frames between VMs, and the test
proved on real VMs:
- static pool addresses;
- VM-to-VM ping, which NAT cannot do;
- the address kept across a VM restart;
- `network ls`/`inspect`;
- a degraded state with no NAT fallback once the helper stops.

On 2026-12-08, `TestNamedNetworkRootHelper` passed against the root helper
that nix-darwin installed (opt-in: `MACH_E2E_NETWORK_SOCKET` and
`MACH_E2E_NETWORK`). It used a shared network and a private state root, and
proved on real vmnet:
- the static pool address in the guest;
- host-to-guest ping;
- guest internet through vmnet shared NAT;
- the address and MAC kept across a restart.

On the same day, `TestBridgedNetworkRootHelper` (opt-in:
`MACH_E2E_BRIDGED_NETWORK`) proved bridged mode on Wi-Fi `en0`:
- the guest leased a LAN address from the router's DHCP server;
- host-to-guest ping;
- guest internet.

Two fixes came out of that run:
- vmnet rejects an MTU in a bridged interface description, so the helper now
  omits it in bridged mode;
- a network that fails to start is now listed as unhealthy instead of
  stopping the helper and every other network.

## Constraints and current behavior

Mach is ad-hoc signed and will not require a paid Apple Developer identity. The
restricted `com.apple.vm.networking` entitlement is therefore unavailable.
`VZBridgedNetworkDeviceAttachment`, and direct use of `vmnet.framework` by the
unprivileged controller or VM workers, are out of scope permanently.

Today each non-isolated VM has one `VZNATNetworkDeviceAttachment`. Mach derives
a stable, locally administered MAC from the machine ID, and cloud-init requests
DHCP identity by MAC. Virtualization.framework chooses the `192.168.65.x`
address. The host can reach that address, but Mach does not control its lease or
subnet. Docker-published TCP ports remain controller relays bound to
`127.0.0.1`; `mach.local` DNS publishes the running address reported by the
guest. Both depend on controller, guest agent, resolver, and service health.

The dormant in-tree vmnet implementation does not change the constraint. It
loads `vmnet.framework` in the worker and creates a
`VZVmnetNetworkDeviceAttachment`, so the worker itself needs the entitlement.

## Ranked goals

| Rank | Goal | NAT today | Required outcome |
| ---: | --- | --- | --- |
| 1 | Stable per-VM IPs across restarts | **No guarantee.** The MAC is stable, but the VZ NAT DHCP address and subnet are not controlled by Mach. | A Mach-managed private address is allocated once and persisted. |
| 2 | VM-to-VM traffic | **No.** Separate VZ NAT guests are not a shared Mach L2 network. | VMs on the same named network exchange traffic directly. |
| 3 | Optional bridged LAN address per VM | **No.** | An explicitly selected network may attach to a configured host interface. LAN policy still controls DHCP and reachability. |
| 4 | Host-only networks | **No.** An isolated VM has no NIC; that is not a host-only network. | A named network connects its VMs and host without an external route. |
| 5 | Preserve published-port and DNS behavior | **Yes, subject to service health.** | Named networks must not change loopback published ports, the HTTP proxy, or `mach.local` semantics. |

> **Measured 2026-12-08 (`TestNATAddressingFacts`, two private VMs):** a VZ NAT VM kept its address (`192.168.65.7`) across a VM restart, so goal 1 is met in practice for NAT (the lease follows the stable MAC), though Mach still does not control the subnet. Two NAT VMs could **not** reach each other (100% ICMP loss), so goal 2 is unmet. The helper is therefore justified by VM-to-VM traffic, host-only networks and bridging, not by address stability.

The first goal applies fully to Mach shared and host-only networks. A bridged
LAN address is stable only if the LAN administrator provides a DHCP reservation
or a conflict-free static assignment. Mach must not claim ownership of arbitrary
LAN addresses.

## Options

| Option | What it achieves | Privilege and security surface | Performance | Failure modes | Maintenance |
| --- | --- | --- | --- | --- | --- |
| **A. Root vmnet helper** | Shared and host-only named L2 networks, VM-to-VM traffic, host reachability, shared-mode internet access, and opt-in bridging. A private address can be stable when Mach allocates it outside vmnet's DHCP pool. | A small root daemon owns vmnet interfaces. Workers remain unprivileged and use `VZFileHandleNetworkDeviceAttachment`, which needs no networking entitlement. The root daemon handles raw Ethernet frames and a narrow local control protocol, so a bug has root impact. Bridging exposes the guest to the LAN and the LAN to the guest. | Adds datagram socket crossings and userspace frame copies relative to VZ NAT. Broadcast fan-out and multiple busy VMs may add CPU and drops. Throughput, latency, CPU, packet loss under load, and scaling are **to measure**. | Helper absent or incompatible; vmnet start failure; selected bridge disappears; helper restart closes VM file descriptors; slow clients cause drops; subnet or LAN conflicts. A live VZ NIC cannot be reattached, so recovery requires VM restart. | Mach owns a small macOS-only helper, protocol compatibility, launchd configuration, and vmnet API changes. The nix-darwin module owns installation and upgrade. |
| **B. Userspace stack (for example gvisor-tap-vsock/gvproxy) over a file-handle attachment** | Stable private addressing, outbound connectivity, host-to-guest forwarding, and potentially VM-to-VM and host-only behavior when one switch instance owns all endpoints. It cannot provide a true LAN bridge. | No root daemon. The controller or a sibling user process parses Ethernet and implements DHCP, DNS, NAT, transport proxies, and policy. Compromise is limited to the Mach user's authority, but the unprivileged code and protocol surface are much larger. | More protocol processing and copies occur in userspace. It may perform differently for TCP, UDP, many flows, and large transfers; all comparisons are **to measure**. | Stack process exit removes networking; state or DHCP bugs; unsupported protocols; port-forward conflicts; version drift in a large dependency. Recovery still requires NIC/process reconnection or VM restart. | Largest dependency and integration burden. Mach would own behavior that the kernel and vmnet currently provide, plus upstream compatibility. No path to goal 3. |
| **C. NAT plus improvements only** | Keeps current outbound access, host reachability, DNS, and loopback port relays. Mach can improve address discovery, diagnostics, and retry behavior. | No new root component and the smallest new attack surface. | Retains the current VZ NAT data path. Any numeric comparison is **to measure**. | VZ DHCP changes, late address discovery, and the existing controller/agent/DNS/relay failures remain. | Lowest maintenance. It cannot guarantee stable IPs, shared guest networking, bridging, or host-only networks. |

### Recommendation

Implement **A, a Mach-specific root vmnet helper**, as an opt-in nix-darwin
feature. Keep VZ NAT as the default and supported fallback. Do not fork a full
`socket_vmnet` command-line surface: reuse its separation of a root vmnet owner
from an unprivileged VMM, but define a small datagram-native protocol for
`VZFileHandleNetworkDeviceAttachment`.

Option B is a reasonable future fallback if vmnet becomes unavailable, but it
cannot meet the bridged-LAN goal and adds substantially more networking code.
Option C remains the baseline when the helper is not configured.

## Recommended design

### Ownership and process model

`mach-networkd` is a dedicated root launch daemon. It is not the controller and
does not manage VM lifecycle, disks, guest agents, DNS, Docker, K3s, or port
forwarding. Its complete responsibilities are:

1. Read one immutable, root-owned network configuration generated by Nix.
2. Start the declared vmnet shared, host-only, or bridged interfaces.
3. Authenticate the configured Mach user on a local control socket.
4. Create connected Unix datagram socket pairs for approved VM attachments.
5. Move bounded Ethernet frames between vmnet and attached VM endpoints.
6. Expose health, protocol version, configuration generation, and counters.

There is one helper process for the configured `programs.mach.user`, with one
vmnet interface per declared network. Multiple VMs attach to the same helper
network. The helper forwards frames between VM endpoints as well as vmnet so
VM-to-VM traffic does not depend on host bridge behavior.

The controller remains the sole state and lifecycle owner. Workers never open
the helper control socket and never ask for network policy.

### Helper protocol

Use a versioned Unix `SOCK_STREAM` control protocol; macOS has no Unix
`SOCK_SEQPACKET` (measured: `socket: protocol not supported`). Each request and
response is one length-framed message (initial maximum 16 KiB); an attach
response carries exactly one file descriptor with `SCM_RIGHTS`, sent in the same
write as its header. A fixed header contains magic,
major/minor protocol versions, operation, request ID, and payload length. The
payload may use a small generated representation, but it must reject unknown
required fields and trailing data.

Initial operations are deliberately narrow:

| Operation | Request | Response |
| --- | --- | --- |
| `Hello` | Supported protocol versions | Selected version, helper build, configuration generation |
| `ListNetworks` | None | Declared names, modes, CIDRs, gateways, static pools, bridge interface names, health |
| `Attach` | Network name, machine ID, persisted MAC | Network metadata, MTU, one connected `SOCK_DGRAM` descriptor |
| `Status` | Optional network name | Interface health and bounded packet/drop counters |

Closing the descriptor detaches the VM. There is no request to create a vmnet
interface, select an arbitrary host interface, set an arbitrary subnet, open a
path, execute a program, or add a forwarding rule. Network policy comes only
from the root-owned Nix-generated configuration.

For `Attach`, the helper creates `socketpair(AF_UNIX, SOCK_DGRAM)`, keeps one end
in its frame pump, and returns the other. Each datagram is exactly one Ethernet
frame, with no length prefix. The helper checks frame length, pins the source MAC
to the attachment, limits outstanding buffers, and drops rather than blocking
all endpoints behind a slow consumer. Socket buffer sizes and MTU follow
Virtualization.framework's documented requirements; final values are **to
measure**.

### Paths and permissions

The default control socket is:

```text
/var/run/mach-network/<uid>/control.sock
```

`mach-networkd` creates the parent as root, creates the socket with umask
`0077`, changes the socket owner to the configured UID, and leaves it mode
`0600`. It rejects symlinks and unexpected ownership before binding. The short
`/var/run` path also avoids Unix socket length problems.

On every accepted connection the helper uses kernel peer credentials
(`getpeereid`, and the peer PID/audit token where available) and requires the
configured UID. Filesystem mode is defense in depth, not authentication. The
controller is the only Mach component intended to connect. macOS cannot
reliably distinguish the controller from a malicious process already running as
the same UID without adding fragile process attestation; the security model
therefore treats compromise of that user as compromise of the helper client.
Other non-root users cannot connect.

### VM attach flow

1. `machctl vm create DISTRO --network NAME` sends `NAME` to the controller.
2. Under the metadata lock, the controller verifies `NAME` against
   `ListNetworks`, allocates an address if the mode has a Mach private subnet,
   derives a MAC, and persists all three before building the seed.
3. On start, the controller performs `Hello`, verifies the configuration
   generation still contains a compatible `NAME`, and requests `Attach`.
4. The controller receives the datagram descriptor and passes it to the worker
   as an inherited descriptor, not as a user-selectable path or descriptor
   number. The descriptor is included before the worker validates and starts
   the VZ configuration.
5. The worker wraps the descriptor in `NSFileHandle`, creates
   `VZFileHandleNetworkDeviceAttachment`, sets the configured MTU and MAC on a
   `VZVirtioNetworkDeviceConfiguration`, and retains the handle for the VM's
   lifetime.
6. Readiness still comes from the guest agent. The controller records the live
   address reported by the guest and compares it with the persisted private
   address where applicable.

If the worker fails before VZ starts, all copies of the descriptor are closed.
If the helper dies later, the VM remains running but its named NIC is degraded.
The controller reports that condition; it does not pretend the configured
network is healthy. Restarting the VM obtains a new descriptor after the helper
returns.

### MAC and IP assignment

Keep the existing invariant: every NIC uses a stable, locally administered,
unicast MAC derived from immutable identity. Retain `GuestNATMAC(machineID)` for
VZ NAT. For a named network derive from a domain-separated tuple such as
`("mach-network", network identity, machine ID)`, set the local/unicast bits,
and persist the result. Persistence, rather than the hash algorithm, is the
long-term compatibility contract. Clones receive a new machine ID, MAC, and IP;
rename preserves all three.

For shared and host-only networks, the Nix declaration separates a small vmnet
DHCP range from a Mach static pool. The controller allocates the lowest free
address in the static pool while holding metadata serialization and writes a
static guest address, prefix, gateway, and DNS policy into cloud-init. This
avoids editing global `/etc/bootptab` and does not require restarting a shared
vmnet interface when a VM is added. The helper rejects overlapping ranges and
invalid gateway, network, or broadcast addresses at startup.

For bridged networks, default to LAN DHCP. The stable MAC permits an external
DHCP reservation, and guest network configuration retains
`dhcp-identifier: mac`. Mach persists the MAC but reports the current LAN IP as
observed state, not as a guaranteed reservation. A future explicit static-LAN
option requires a separate design because Mach cannot detect every conflict.

The existing cloud-init MAC match remains. `dhcp-identifier: mac` remains for
NAT and bridged DHCP. Shared and host-only static configurations match the same
MAC but set `dhcp4: false`; they do not carry a meaningless DHCP identifier.

### CLI surface

Administration remains exclusively under `machctl`; `mach` remains a
transparent guest portal.

```text
machctl vm create DISTRO --network NAME
machctl network ls
machctl network inspect NAME
machctl network status [NAME]
```

`network status` continues to show VM attachment, live IP/MAC, DNS, proxy, and
published ports. `ls` and `inspect` show the helper's declarative networks and
whether the running configuration matches controller references. JSON uses
generic `network`/`attachment` names, not the retired `vmnet` schema.

There is intentionally no `machctl network create` or `rm` in the first
version. Creating a root vmnet interface or choosing a bridge is a declarative
nix-darwin change followed by the user's own `sudo darwin-rebuild switch`.
Runtime CLI mutation would create a second source of truth and broaden the root
protocol.

Only one `--network` is accepted initially. Omitting it selects VZ NAT.
`--isolated` and `--network` are mutually exclusive. Attaching multiple named
NICs can be designed later without changing the single-NIC state format.

### Persisted state

The Nix store configuration is authoritative for network definitions: stable
network identity, name, mode, CIDR, gateway, vmnet DHCP range, Mach static pool,
and optional bridge interface. It is read-only to both the Mach user and the
helper at runtime.

Each managed machine's existing metadata gains one optional attachment record:

```yaml
network:
  name: dev
  identity: dev-v1
  mac: 02:...
  address: 192.168.106.20/24
```

The controller derives allocation occupancy by scanning machine metadata under
its existing metadata lock; it does not maintain a second allocation database.
Deletion frees an address, clone allocates a new one, rename preserves it, and
export/import must either carry the record explicitly or require the importer to
select a network and allocate anew. A removed or materially changed Nix network
leaves the record visible as `orphaned` and prevents start; it is never silently
rewritten.

### nix-darwin installation and updates

Extend `programs.mach` with an opt-in `networking.enable` and typed declarative
`networking.networks` options. Enabling it packages `mach-networkd`, renders an
immutable configuration in the Nix store, and declares a system launch daemon
running as root. The helper binary and configuration must be root-owned and not
replaceable through a user-writable prefix.

The module supplies the configured user's numeric identity and the fixed socket
path. It creates no sudoers rule. Mach never invokes `sudo`, `launchctl`, or
`darwin-rebuild`; the user applies and updates the daemon with their normal:

```text
sudo darwin-rebuild switch
```

An update may restart `mach-networkd`, which disconnects named NICs. The module
documentation must warn users to stop named-network VMs first. If they do not,
the controller marks them degraded and a VM restart restores attachment after
the new helper is healthy. Controller/helper protocol negotiation must permit a
rolling package mismatch when the protocol major version is unchanged and fail
clearly when it is not.

### Helper absent or unhealthy

NAT is always the default fallback for VMs with no named-network record.
`machctl network ls/status` must still work and report `helper: unavailable`,
the expected socket, and the nix-darwin remediation.

An explicit `vm create --network NAME`, or start of a VM already assigned to
`NAME`, fails with an unavailable/precondition error if the helper or definition
is absent. It must not silently attach that VM to NAT: doing so changes address,
reachability, and isolation policy. The clear fallback is to create without
`--network` (or explicitly migrate the stopped VM back to NAT when such a
migration command exists).

### Restore, engines, DNS, and port forwarding

- **Restore-on-start:** the restore set remains controller-owned. Before
  restoring a named-network VM, wait for a bounded helper health check. On
  failure, leave the restore intent recorded, emit one actionable event, and
  continue restoring NAT VMs. Retry when helper health changes; never boot the
  affected VM on NAT as a substitute.
- **Docker and K3s:** `mach-system` remains protected infrastructure on VZ NAT
  in the first version. Docker and K3s keep separate image stores and their
  current relay sockets. A user network must not make Docker images available
  to K3s or expose engine APIs to a LAN.
- **Published ports:** keep the existing controller/agent relay and
  `127.0.0.1` bindings. Do not reimplement these as vmnet forwarding rules.
  This preserves behavior across NAT and named networks and keeps busy-port
  reporting unchanged.
- **DNS and proxy:** `mach.local` continues to publish the live address reported
  by the guest, including a named private or bridged address. Configuration is
  not proof of reachability. The loopback DNS listener and HTTP proxy retain
  their current enablement and health checks.

## Retired vmnet code

### Reuse

- The stable local/unicast MAC rules in `internal/worker/network.go`, while
  adding network identity domain separation and persistence.
- CIDR, reservation, gateway, and duplicate-address validation patterns, moved
  to controller/helper configuration packages rather than worker argv parsing.
- The purego Objective-C pattern used by NAT attachment code when adding
  `VZFileHandleNetworkDeviceAttachment`.
- The existing cloud-init MAC match and `dhcp-identifier: mac` behavior in
  `internal/control/seed.go`.
- The current controller-owned DNS, proxy, agent relay, and published-port
  implementations.

### Delete or replace during implementation

- Delete direct `vmnet.framework` loading and
  `VZVmnetNetworkDeviceAttachment` creation in
  `internal/worker/network_darwin_arm64.go`.
- Delete worker `networkOptions` fields for vmnet mode, subnet, reservation,
  and forwarding, plus `BootNetworkSmoke` and `worker-network-check`.
- Delete `--vmnet`, `--vmnet-shared`, and vmnet forwarding argv parsing from
  the private worker entrypoint. Replace it with one inherited descriptor and
  validated attachment metadata.
- Replace `mach-vmnet`, `VmnetReservation`, `vmnet_only`, and the old
  `CreateMachineRequest.vmnet_*` fields with generic named-network state. Old
  `mach-vmnet` files should produce a specific migration diagnostic; do not
  silently delete or interpret them as the new format.
- Delete vmnet-specific port-forward parsing. The independent
  `internal/control/portfwd.go` loopback relay remains.
- Remove the blanket CLI rejection only when `--network NAME` and helper
  capability checks are in place. Never re-expose the retired `--vmnet*`
  flags.

## Security review

### Threats

A compromised guest can emit arbitrary Ethernet frames: spoof source IPs,
attempt MAC or ARP poisoning, flood broadcast/multicast traffic, probe other VMs
on the network, attack host services reachable through vmnet, and, in bridged
mode, attack or be attacked by LAN peers. It can exhaust helper buffers or
consume CPU with small packets.

A different local user may try to connect to the helper, request attachments,
or replace the socket. A compromised process running as the configured Mach user
can impersonate the controller, request allowed attachments, inject frames, and
consume that user's attachment limits. Root can bypass all local controls and is
outside this boundary.

The helper itself parses untrusted guest frames and runs as root. Memory-safety,
integer, descriptor-lifetime, and confused-deputy bugs therefore have higher
impact than the same bugs in the controller.

### Controls

- Use a root-created per-user directory, mode-`0600` socket, symlink/ownership
  checks, and kernel peer-credential validation on every connection.
- Permit exactly the configured UID; cap connections, attachments per network,
  descriptors per request, message size, frame size, queue depth, and counters.
- Allow one active attachment for a `(network identity, machine ID)` tuple.
- Recompute/validate the requested stable MAC and drop guest frames whose source
  MAC does not match. This does not prevent IP spoofing, so network peers must
  remain mutually untrusted.
- Load network names, modes, subnets, DHCP/static ranges, and bridge interfaces
  only from immutable Nix configuration. Do not accept arbitrary interface
  creation, external interface names, paths, port forwards, or shell commands
  from the controller.
- Make bridging separately opt-in and identify it prominently in CLI output.
- Close all received and inherited descriptors on every error path. Use bounded
  nonblocking queues and isolate a slow endpoint from other networks.
- Emit metadata and counters, never packet contents or guest secrets, to logs.

`mach-networkd` must stay minimal because it is a root, frame-facing component.
It should not embed the Mach controller, gRPC server, YAML state mutation,
cloud-init, DNS, DHCP, NAT, Docker, K3s, HTTP proxy, updater, or subprocess
execution. Every extra parser or policy owner increases both root attack surface
and the chance of controller/helper disagreement.

## Phased implementation tasks

Agents must use separate worktrees and own only the files listed for their task.
The coordinator integrates protocol/API changes first and is the only owner of
Nix activation, root-helper installation, signed live suites, and shared host
state. All unit tests use fake helper connections or datagram socket pairs and
run unprivileged.

| Phase / owner | Exact owned files | Acceptance and proof | Root daemon/user needed? |
| --- | --- | --- | --- |
| 1. Helper protocol and frame pump | New `internal/networkhelper/protocol.go`, `internal/networkhelper/protocol_test.go`, `internal/networkhelper/config.go`, `internal/networkhelper/config_test.go`, `internal/networkhelper/vmnet_darwin_arm64.go`, `internal/networkhelper/vmnet_stub.go`, `cmd/mach-networkd/main.go`, `cmd/mach-networkd/main_test.go` | Unprivileged tests cover version negotiation, malformed/bounded messages, `SCM_RIGHTS`, peer-credential injection, MAC pinning, queue limits, and cleanup with fake vmnet. Run `just check`, `just test`, `just build`. A focused signed helper smoke proves real shared/host/bridged vmnet only after integration. | Unit: no. Live: **yes; user installs via nix-darwin**. |
| 2. Worker file-handle NIC | New `internal/worker/filehandle_network_darwin_arm64.go`, `internal/worker/filehandle_network_test.go`; modify `internal/worker/config.go`, `internal/worker/config_darwin_arm64.go` | Fake/pure rendering tests reject invalid FD, MAC, and MTU and prove lifetime cleanup; no vmnet calls occur in the worker. Run `just check`, `just test`, `just build`. The signed network live suite proves VZ accepts the datagram descriptor. | Unit: no. Live: **yes**. |
| 3. Controller state, allocation, and broker | Modify `internal/control/network.go`, `internal/control/network_test.go`, `internal/control/machines.go`, `internal/control/machines_test.go`, `internal/control/workers.go`, `internal/control/workers_test.go`, `internal/control/seed.go`, `internal/control/seed_test.go`, `internal/legacy/state.go`, `internal/legacy/state_test.go`; add `internal/control/network_helper.go`, `internal/control/network_helper_test.go` | Fake-helper tests prove atomic allocation, restart/rename stability, clone uniqueness, delete reuse, static versus DHCP seed rendering, inherited-FD cleanup, absent-helper failure, orphaned definitions, and restore retry without NAT downgrade. Run `just check`, `just test`, `just build`; later run `just test-cli`, `just test-live`, and the focused network suite. | Unit: no. Live: **yes**. |
| 4. API and CLI | Modify `api/mach/control/v1alpha1/control.proto`, `internal/gen/mach/control/v1alpha1/control.pb.go`, `internal/gen/mach/control/v1alpha1/control_grpc.pb.go`, `cmd/mach/commands.go`, `cmd/mach/main.go`, `cmd/mach/status.go`, `cmd/mach/output.go`, `cmd/mach/contract_test.go`, `cmd/mach/main_test.go`, `cmd/mach/complete.go`, `cmd/mach/complete_test.go`, `cmd/mach/completion.go`, `cmd/mach/completion_test.go`, `man/man1/machctl.1` | In-process fake-controller tests cover `vm create --network`, mutual exclusion with `--isolated`, `network ls/inspect/status`, stable JSON fields, exit codes, completions, and no `mach` routing. Run `just fmt`, `just go-check`, `just check`, `just test`, `just build`, `just test-cli`. | No for deterministic/CLI tests. |
| 5. nix-darwin packaging | Modify `nix/package.nix`, `nix/darwin-module.nix`, `flake.nix`; add `nix/network-module-test.nix` | Nix evaluation checks typed modes, subnet/pool overlap, required bridge interface, one configured UID, root LaunchDaemon, immutable config path, and no sudoers/user LaunchAgent. Run `nix fmt -- --check .`, `just nix-check`, `just package`, and `just verify-go-package ARCHIVE`. | Evaluation: no. Activation proof: **yes; user runs `sudo darwin-rebuild switch`**. |
| 6. Cross-subsystem and live acceptance | Add `tests/test_go_network_live.sh`; modify `tests/test_go_vm.sh`, `tests/e2e/system_test.go`, `tests/e2e/restore_test.go`, `justfile`, `docs/CLI_CONTRACT.md` | Add an unprivileged fake-helper E2E path. The signed private-`MACH_HOME` live suite proves stable IP across restart/controller restore, two-VM traffic, host-only isolation, shared internet, DNS, existing loopback published ports, helper crash diagnostics, and bridged DHCP only when explicitly enabled. Record baseline processes/VMs, use task-owned fixtures, and restore state. Run `just agent-check`, `just go-check`, `just test-cli`, `just test-live`, `just test-go-fresh-engine-live`, `just test-go-portfwd-live`, and the new network suite. Bridged throughput/latency/CPU/drop benchmarks remain **to measure**, not release claims. | Fake E2E: no. Signed vmnet/bridged suites: **yes; user installs and authorizes declarative daemon**. |

## Open questions

1. **Minimum macOS version for the helper?** Recommended default: keep Mach's
   current macOS floor and use static private pools, avoiding newer
   DHCP-disable APIs as a requirement.
2. **Should bridged mode allow a Mach-managed static LAN IP?** Recommended
   default: no; use LAN DHCP plus the persisted MAC and an administrator-owned
   reservation.
3. **Should more than one named NIC be supported initially?** Recommended
   default: no; ship one named NIC or NAT, then design multi-NIC routing and DNS
   precedence separately.
4. **What should a helper upgrade do to running named-network VMs?** Recommended
   default: warn before activation, mark disconnected VMs degraded, and require
   explicit VM restart rather than automatically rebooting workloads.
5. **Should network definitions ever be mutable through `machctl`?** Recommended
   default: no; keep privileged topology declarative in nix-darwin and keep the
   helper protocol free of interface-creation operations.

## References

- Apple documents `VZFileHandleNetworkDeviceAttachment` as a connected datagram
  socket attachment that does not require `com.apple.vm.networking`:
  <https://developer.apple.com/documentation/virtualization/vzfilehandlenetworkdeviceattachment>
- `socket_vmnet` demonstrates a root vmnet owner serving unprivileged VMMs and
  documents multi-VM, shared, host, and bridged modes:
  <https://github.com/lima-vm/socket_vmnet>
- `gvisor-tap-vsock` is the representative userspace-stack alternative:
  <https://github.com/containers/gvisor-tap-vsock>
