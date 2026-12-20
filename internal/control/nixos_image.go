package control

// The prebuilt NixOS guest that `machctl vm create nixos` downloads when no
// --image is given. The "NixOS guest image" workflow builds it from
// nixosConfigurations.nixos-guest-example on an arm64 Linux runner and
// publishes it as its own GitHub release; `just nixos-image-pin RELEASE`
// updates these values. The image does not embed mach-agent (the agent comes
// from each VM's seed), so it only needs rebuilding when the guest module or
// nixpkgs changes, not on every Mach release.
const (
	nixosImageRelease = "nixos-image-20261219"
	nixosImageSHA256  = "cf0f53b938a849e7537c1af699d6ca1db6b08a51bc38a162cf8f6362cec34790"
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
