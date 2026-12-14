package control

// The prebuilt NixOS guest that `machctl vm create nixos` downloads when no
// --image is given. The "NixOS guest image" workflow builds it from
// nixosConfigurations.nixos-guest-example on an arm64 Linux runner and
// publishes it as its own GitHub release; `just nixos-image-pin RELEASE`
// updates these values. The image does not embed mach-agent (the agent comes
// from each VM's seed), so it only needs rebuilding when the guest module or
// nixpkgs changes, not on every Mach release.
const (
	nixosImageRelease = "nixos-image-20261214-2"
	nixosImageSHA256  = "a2cc0d1addd10075bcc331bf4066e1af68fc92740b673c42643b81f1e7c5eaae"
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
