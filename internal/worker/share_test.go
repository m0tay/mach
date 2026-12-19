package worker

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestShareTagsKeepLegacyUsersTag(t *testing.T) {
	got := ShareTags([]HostShare{{Path: "/opt/a", ReadOnly: true}, {Path: "/Users"}, {Path: "/opt/b"}})
	if want := []string{"mach_share_1", "mach_share", "mach_share_2"}; !slices.Equal(got, want) {
		t.Fatalf("tags = %v, want %v", got, want)
	}
	if got := ShareTags([]HostShare{{Path: "/Users", ReadOnly: true}}); !slices.Equal(got, []string{"mach_share_1"}) {
		t.Fatalf("read-only /Users must not reuse the writable legacy tag: %v", got)
	}
}

func TestShareArgRoundTrip(t *testing.T) {
	for _, share := range []HostShare{{Path: "/Users"}, {Path: "/x:ro", ReadOnly: false}, {Path: "/a b/c", ReadOnly: true}} {
		got, err := ParseShareArg(ShareArg(share))
		if err != nil || got != share {
			t.Fatalf("round trip %+v = %+v, %v", share, got, err)
		}
	}
	for _, bad := range []string{"", "/Users", "rw:", "rw:rel", "xx:/a", "ro:/a/../b"} {
		if _, err := ParseShareArg(bad); err == nil {
			t.Errorf("ParseShareArg(%q) accepted", bad)
		}
	}
}

func TestShareAvailable(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !shareAvailable(HostShare{Path: dir}) || shareAvailable(HostShare{Path: file}) || shareAvailable(HostShare{Path: filepath.Join(dir, "gone")}) {
		t.Fatal("shareAvailable misjudged a directory, file or missing path")
	}
}
