package control

// The prebuilt NixOS guest that `machctl vm create nixos` downloads when no
// --image is given. The "NixOS guest image" workflow builds it from
// nixosConfigurations.nixos-guest-example on an arm64 Linux runner and
// publishes it as its own GitHub release; `just nixos-image-pin RELEASE`
// updates these values. The image does not embed mach-agent (the agent comes
// from each VM's seed), so it only needs rebuilding when the guest module or
// nixpkgs changes, not on every Mach release.
const (
	nixosImageRelease = "nixos-image-20261214"
	nixosImageSHA256  = "ecd64b03c15fd05367b04263fdf074cdb628e0ccec629809144f28308f0eb589"
)

func nixosCloudImage() cloudImage {
	return cloudImage{
		URL:      "https://github.com/m0tay/mach/releases/download/" + nixosImageRelease + "/nixos-guest-aarch64.tar.xz",
		SHA256:   nixosImageSHA256,
		Member:   "disk.raw",
		Filename: "nixos-guest-" + nixosImageSHA256[:16] + ".raw",
		Archive:  "xz",
	}
}
