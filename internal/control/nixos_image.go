package control

// The prebuilt NixOS guest that `machctl vm create nixos` downloads when no
// --image is given. The "NixOS guest image" workflow builds it from
// nixosConfigurations.nixos-guest-example on an arm64 Linux runner and
// publishes it as its own GitHub release; `just nixos-image-pin RELEASE`
// updates these values. The image does not embed mach-agent (the agent comes
// from each VM's seed), so it only needs rebuilding when the guest module or
// nixpkgs changes, not on every Mach release.
const (
	nixosImageRelease = "nixos-image-20261214-4"
	nixosImageSHA256  = "00539d66b51a6cd9386adf694374d57baeb2a6d2a2555fc4ad78ea3eea0b49bf"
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
