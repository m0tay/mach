package control

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func minimalArm64ELF() []byte {
	var b bytes.Buffer
	ident := []byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	b.Write(ident)
	for _, v := range []any{
		uint16(2), uint16(183), uint32(1), uint64(0x400000), uint64(64), uint64(0),
		uint32(0), uint16(64), uint16(56), uint16(1), uint16(64), uint16(0), uint16(0),
	} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	for _, v := range []any{
		uint32(1), uint32(5), uint64(0), uint64(0x400000), uint64(0x400000), uint64(120), uint64(120), uint64(0x1000),
	} {
		_ = binary.Write(&b, binary.LittleEndian, v)
	}
	return b.Bytes()
}

func TestBundledGuestAgentFollowsExecutableSymlink(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "real")
	bin := filepath.Join(root, "bin")
	for _, dir := range []string{real, bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	agent := minimalArm64ELF()
	if err := os.WriteFile(filepath.Join(real, "machd"), []byte("machd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(real, "mach-agent"), agent, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(bin, "mach")
	if err := os.Symlink("../real/machd", link); err != nil {
		t.Fatal(err)
	}
	previous := currentExecutable
	currentExecutable = func() (string, error) { return link, nil }
	t.Cleanup(func() { currentExecutable = previous })

	got, err := bundledGuestAgent()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, agent) {
		t.Fatal("bundledGuestAgent returned unexpected bytes")
	}
}
