package applecontainer

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestPinnedPackageCopy(t *testing.T) {
	payload := "fixture package"
	pin := dependency{PackageBytes: int64(len(payload)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))}
	var staged bytes.Buffer
	if err := copyPackage(&staged, strings.NewReader(payload), pin); err != nil || staged.String() != payload {
		t.Fatalf("stage package: %v, %q", err, staged.String())
	}
	for _, content := range []string{payload + "x", payload[:len(payload)-1], strings.Repeat("x", len(payload))} {
		if err := copyPackage(io.Discard, strings.NewReader(content), pin); err == nil {
			t.Fatal("accepted a package that differs from the pin")
		}
	}
}

func TestInstallerIdentityRequiresExactLeaf(t *testing.T) {
	identity := "Developer ID Installer: Apple Inc. - Containerization (UPBK2H6LZM)"
	if !hasInstallerIdentity("Certificate Chain:\n  1. "+identity+"\n", identity) {
		t.Fatal("rejected matching leaf")
	}
	for _, line := range []string{"  2. " + identity, "  1. " + identity + " extra"} {
		if hasInstallerIdentity(line, identity) {
			t.Fatalf("accepted %q", line)
		}
	}
}
