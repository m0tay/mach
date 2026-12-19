package worker

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// HostShare is one host directory a VM sees at the same path in the guest.
type HostShare struct {
	Path     string `json:"path"`
	ReadOnly bool   `json:"read_only"`
}

// UsersSharePath is the host directory --share-users shares.
const UsersSharePath = "/Users"

// legacyShareTag is the VirtioFS tag of the writable /Users share. Guests
// built before per-path shares mount exactly this tag at /Users, so it keeps
// that meaning.
const legacyShareTag = "mach_share"

// ShareTags returns the VirtioFS tag of each share, in order: the writable
// /Users share keeps mach_share and the others are mach_share_1, _2, ...
func ShareTags(shares []HostShare) []string {
	tags := make([]string, len(shares))
	next := 1
	for i, share := range shares {
		if share == (HostShare{Path: UsersSharePath}) {
			tags[i] = legacyShareTag
			continue
		}
		tags[i] = legacyShareTag + "_" + strconv.Itoa(next)
		next++
	}
	return tags
}

// ShareArg renders a share as the worker's --share value, "ro:PATH" or
// "rw:PATH". The mode comes first so any path round-trips unambiguously.
func ShareArg(share HostShare) string {
	if share.ReadOnly {
		return "ro:" + share.Path
	}
	return "rw:" + share.Path
}

// ParseShareArg reads a value written by ShareArg.
func ParseShareArg(value string) (HostShare, error) {
	mode, path, _ := strings.Cut(value, ":")
	if (mode != "ro" && mode != "rw") || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return HostShare{}, fmt.Errorf("invalid --share %q: want ro:PATH or rw:PATH with an absolute path", value)
	}
	return HostShare{Path: path, ReadOnly: mode == "ro"}, nil
}

// shareAvailable reports whether a share's host directory exists, warning
// on stderr when it does not, so a renamed or deleted directory skips that
// share instead of stopping the VM booting. Tags come from the full list,
// so skipping one never renames the others.
func shareAvailable(share HostShare) bool {
	info, err := os.Stat(share.Path)
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("not a directory")
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "skipping host share %s: %v\n", share.Path, err)
		return false
	}
	return true
}
