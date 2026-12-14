package control

// The prebuilt Arch Linux ARM guest that `machctl vm create arch` downloads
// when no --image is given. Arch has no official aarch64 disk image, so the
// "Arch Linux ARM guest image" workflow builds one with scripts/build_arch_image.sh
// from the signature-verified Arch Linux ARM generic rootfs and publishes it as
// its own GitHub release; `just arch-image-pin RELEASE` updates these values.
// The image does not embed mach-agent (the agent comes from each VM's seed), so
// it only needs rebuilding to refresh the base packages, not on every Mach
// release.
const (
	archImageRelease = "arch-image-PENDING"
	archImageSHA256  = "0000000000000000000000000000000000000000000000000000000000000000"
)

func archCloudImage() cloudImage {
	return cloudImage{
		URL:      "https://github.com/m0tay/mach/releases/download/" + archImageRelease + "/arch-aarch64.tar.xz",
		SHA256:   archImageSHA256,
		Member:   "disk.raw",
		Filename: "arch-guest-" + archImageSHA256[:16] + ".raw",
		Archive:  "xz",
	}
}
