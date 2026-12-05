package worker

// Values of VZDiskImageCachingMode and VZDiskImageSynchronizationMode.
const (
	diskCachingAutomatic int64 = 0
	diskCachingUncached  int64 = 1
	diskCachingCached    int64 = 2

	diskSyncFull int64 = 1
)

// diskAttachmentModes picks the caching and synchronization modes for every
// VZDiskImageStorageDeviceAttachment. Never use the automatic caching mode,
// which plain initWithURL:readOnly:error: selects. With it, Virtualization.framework
// can serve stale reads of a sparse disk image. A fresh managed disk is exactly
// that: an APFS clone of a just-downloaded image, extended with truncate. Fresh
// Debian 12 guests then hung before printing anything, or booted with
// ext4 checksum errors and kernel oopses. UTM, apple/container and Lima pin an
// explicit mode for the same reason. Full synchronization keeps flush semantics.
func diskAttachmentModes() (caching, synchronization int64) {
	return diskCachingCached, diskSyncFull
}
