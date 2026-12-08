# MicroVMs vs full VMs for Mach (assessment, 2026-12-06)

## Question

Should Mach run microVMs (minimal kernel, no firmware, tiny init, per-workload VMs) instead of its current full VMs (EFI firmware, distro cloud image, systemd, cloud-init, one persistent VM per machine plus one shared `mach-system` engine VM)?

## What "microVM" can mean on Apple Silicon

All options share the hardware path: Apple's Hypervisor.framework. The difference is the VMM and the guest shape.

| Option | VMM / API | Entitlement (ad-hoc OK?) | Rosetta x86 | Fit |
| --- | --- | --- | --- | --- |
| Current Mach | Virtualization.framework, EFI boot | `com.apple.security.virtualization` (yes) | yes (VZ-only share) | full distro, systemd |
| VZ direct kernel boot | Virtualization.framework, `VZLinuxBootLoader` | same (yes) | yes | same distro, skips firmware and bootloader |
| Apple `container` style | VZ + purpose-built kernel + Swift `vminitd`, one VM per container | same (yes) | yes | per-container isolation, no systemd |
| libkrun / krunkit | own VMM on Hypervisor.framework | `com.apple.security.hypervisor` (yes) | no (Rosetta for Linux is a VZ feature) | C library (Mach is `CGO_ENABLED=0` purego), TSI networking |
| Firecracker, Cloud Hypervisor | KVM/MSHV | n/a | n/a | not available on macOS |

## Where Mach spends boot time today

Measured on this Mac: fresh Debian boot to a ready agent takes 3.0–3.7 s, and warm commands take about 11 ms. The split between firmware, bootloader, kernel, systemd and cloud-init has not been measured.

## Advantages a microVM design would bring

- Faster cold start. Apple claims sub-second start for its per-container VMs; third-party libkrun claims are 100–300 ms (unverified).
- Lower idle memory per VM, with no systemd or distro services.
- Per-container isolation, as in Apple `container`.

## Costs for Mach specifically

- Mach's product is persistent, general-purpose distro VMs at OrbStack parity: `apt`, systemd services, users, opt-in `/Users` sharing, and SSH. A microVM guest without systemd breaks that contract. A full distro booted directly keeps it.
- Docker compatibility depends on one shared dockerd. That gives one image store, Compose networks, volumes, and published ports via the relay. One VM per container (Apple's model) would need a new engine and would lose `docker` CLI and API parity. Mach already integrates Apple `container` for users who want that model (`machctl container`).
- K3s needs a long-lived node.
- libkrun would drop Rosetta x86 support. It would also add a C dependency, against the purego, no-cgo build, and a second VMM to sign and debug.
- The disposable VMs and warm-exec paths are already fast. Warm `mach` commands (11 ms) do not boot anything.

## Recommendation

Do not replace the full-VM design, and keep it for v1.0.

After v1.0, if cold start matters:

1. Measure the boot phases first: firmware, GRUB, kernel, systemd, cloud-init final.
2. If firmware and GRUB are a large share, add an optional **direct kernel boot** inside Virtualization.framework, using the distro's own kernel and initrd taken from the image. It keeps the distro, systemd, Rosetta and the current entitlement. Only the firmware and bootloader steps go.
3. Consider a microVM-style guest only for a narrow new feature, such as ultra-fast disposable sandboxes. Even then, prefer VZ with a minimal kernel over libkrun, to keep Rosetta and the no-cgo build.

None of this needs a paid Apple Developer ID. Both entitlements involved work with ad-hoc signing.
