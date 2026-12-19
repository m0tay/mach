package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/worker"
)

// HostShare is one host directory a VM sees at the same path in the guest.
type HostShare = worker.HostShare

const (
	hostSharesFile  = "mach-shares.json"
	usersSharePath  = worker.UsersSharePath
	maxHostShares   = 8
	hostSharesLimit = 64 << 10
)

// usersShares is the share list --share-users and the legacy marker mean.
func usersShares(share bool) []HostShare {
	if !share {
		return nil
	}
	return []HostShare{{Path: usersSharePath}}
}

// isUsersOnly reports whether shares are exactly the writable /Users share,
// the only configuration a controller without mach-shares.json understands.
func isUsersOnly(shares []HostShare) bool {
	return len(shares) == 1 && shares[0] == HostShare{Path: usersSharePath}
}

// sharesWritableUsers reports whether shares include the writable /Users
// share, which keeps the legacy mach_share tag and guest mount.
func sharesWritableUsers(shares []HostShare) bool {
	for _, share := range shares {
		if share == (HostShare{Path: usersSharePath}) {
			return true
		}
	}
	return false
}

// requestedHostShares merges share_users into the explicit shares and checks
// them against the host. It returns nil when nothing is shared.
func requestedHostShares(shareUsers bool, requested []*api.HostShare) ([]HostShare, error) {
	shares := usersShares(shareUsers)
	for _, share := range requested {
		candidate := HostShare{Path: share.GetPath(), ReadOnly: share.GetReadOnly()}
		if shareUsers && candidate.Path == usersSharePath {
			if candidate.ReadOnly {
				return nil, errors.New("--share-users shares /Users writable; drop it to share /Users read-only")
			}
			continue
		}
		shares = append(shares, candidate)
	}
	if err := checkHostShares(shares); err != nil {
		return nil, err
	}
	for _, share := range shares {
		info, err := os.Stat(share.Path)
		if err != nil {
			return nil, fmt.Errorf("share %s: %w", share.Path, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("share %s is not a directory", share.Path)
		}
	}
	return shares, nil
}

// checkHostShares validates the shape of a share list without touching the
// host, so recorded shares stay readable after a host path disappears.
func checkHostShares(shares []HostShare) error {
	if len(shares) > maxHostShares {
		return fmt.Errorf("at most %d shares are allowed", maxHostShares)
	}
	for i, share := range shares {
		if share.Path == "" || !filepath.IsAbs(share.Path) || filepath.Clean(share.Path) != share.Path || share.Path == "/" {
			return fmt.Errorf("share path %q must be an absolute, clean path other than /", share.Path)
		}
		if strings.IndexFunc(share.Path, unicode.IsControl) >= 0 || strings.TrimRightFunc(share.Path, unicode.IsSpace) != share.Path {
			return fmt.Errorf("share path %q must not contain control characters or end in whitespace", share.Path)
		}
		for _, reserved := range guestSystemPaths {
			if share.Path == reserved || nestedPath(reserved, share.Path) {
				return fmt.Errorf("share %s would hide the guest's %s; share a directory outside it", share.Path, reserved)
			}
		}
		for _, other := range shares[:i] {
			switch {
			case other.Path == share.Path:
				return fmt.Errorf("share %s is listed twice", share.Path)
			case nestedPath(other.Path, share.Path), nestedPath(share.Path, other.Path):
				return fmt.Errorf("shares %s and %s overlap", other.Path, share.Path)
			}
		}
	}
	return nil
}

// guestSystemPaths are Linux directories a share must not cover: the guest
// path equals the host path, so a share there would hide the guest's own.
var guestSystemPaths = []string{"/bin", "/boot", "/dev", "/etc", "/home", "/lib", "/lib64", "/nix", "/proc", "/root", "/run", "/sbin", "/srv", "/sys", "/tmp", "/usr", "/var"}

func nestedPath(parent, child string) bool {
	return strings.HasPrefix(child, parent+"/")
}

// writeHostShares records shares in directory: mach-shares.json for any
// shares, plus the legacy marker when they are exactly writable /Users so an
// older controller still boots the VM with its share.
func writeHostShares(directory string, shares []HostShare) error {
	if len(shares) == 0 {
		return nil
	}
	if err := checkHostShares(shares); err != nil {
		return err
	}
	encoded, err := json.Marshal(shares)
	if err != nil {
		return err
	}
	if err := atomicWrite(filepath.Join(directory, hostSharesFile), append(encoded, '\n'), 0o600); err != nil {
		return err
	}
	if isUsersOnly(shares) {
		return os.WriteFile(filepath.Join(directory, hostShareMarker), nil, 0o600)
	}
	return nil
}

// ReadHostShares returns a machine's recorded shares: mach-shares.json when
// present, otherwise the legacy mach-share-users marker as writable /Users.
func ReadHostShares(directory string) ([]HostShare, error) {
	data, _, err := readRegular(filepath.Join(directory, hostSharesFile))
	if err == nil {
		if len(data) > hostSharesLimit {
			return nil, fmt.Errorf("%s is too large", hostSharesFile)
		}
		var shares []HostShare
		if err := json.Unmarshal(data, &shares); err != nil {
			return nil, fmt.Errorf("%s: %w", hostSharesFile, err)
		}
		if err := checkHostShares(shares); err != nil {
			return nil, fmt.Errorf("%s: %w", hostSharesFile, err)
		}
		return shares, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", hostSharesFile, err)
	}
	marker, err := os.Lstat(filepath.Join(directory, hostShareMarker))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !marker.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", hostShareMarker)
	}
	return usersShares(true), nil
}

// hostShareArgs renders a machine's recorded shares as worker arguments.
func hostShareArgs(directory string) ([]string, error) {
	shares, err := ReadHostShares(directory)
	if err != nil {
		return nil, err
	}
	var args []string
	for _, share := range shares {
		args = append(args, "--share", worker.ShareArg(share))
	}
	return args, nil
}

// shareTableFile is the cidata file listing the shares the guest mounts.
const shareTableFile = "mach-shares"

// shareTable renders the guest's share table, one "TAG MODE PATH" line per
// share; the path comes last so it may contain spaces.
func shareTable(shares []HostShare) []byte {
	var table strings.Builder
	for i, tag := range worker.ShareTags(shares) {
		mode := "rw"
		if shares[i].ReadOnly {
			mode = "ro"
		}
		fmt.Fprintf(&table, "%s %s %s\n", tag, mode, shares[i].Path)
	}
	return []byte(table.String())
}
