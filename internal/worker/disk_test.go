package worker

import "testing"

// Regression: automatic caching served stale reads of freshly cloned sparse
// disks, so new Debian VMs hung on first boot or corrupted ext4.
func TestDiskAttachmentAvoidsAutomaticCaching(t *testing.T) {
	caching, synchronization := diskAttachmentModes()
	if caching == diskCachingAutomatic {
		t.Fatal("disk attachments must not use VZDiskImageCachingModeAutomatic")
	}
	if caching != diskCachingCached && caching != diskCachingUncached {
		t.Fatalf("caching mode %d is not a VZDiskImageCachingMode value", caching)
	}
	if synchronization != diskSyncFull {
		t.Fatalf("synchronization mode = %d, want full (%d)", synchronization, diskSyncFull)
	}
}
