package machdns

import (
	"bytes"
	"testing"
)

func TestU9MachDNSResolverAddressAndFramingErrors(t *testing.T) {
	for _, address := range []string{"", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:bad", "8.8.8.8:53", "[::1]:53"} {
		if _, err := ResolverContent(address); err == nil {
			t.Fatalf("accepted resolver address %q", address)
		}
	}
	for _, data := range [][]byte{nil, []byte("nameserver 127.0.0.1\n"), []byte("nameserver 8.8.8.8\nport 53\n"), []byte("nameserver 127.0.0.1\nport 0\n"), []byte("nameserver 127.0.0.1\nnameserver 127.0.0.1\nport 53\n")} {
		if mineResolver(data) {
			t.Fatalf("foreign resolver accepted: %q", data)
		}
	}
	content, err := ResolverContent("127.0.0.1:53")
	if err != nil {
		t.Fatal(err)
	}
	if got := canonicalResolver(append([]byte("# comment\n"), content...)); !bytes.Equal(got, content) {
		t.Fatalf("canonical=%q", got)
	}
	for _, input := range [][]byte{{0}, {0, 3, 1}} {
		if _, err := ReadTCPMessage(bytes.NewReader(input)); err == nil {
			t.Fatal("short frame accepted")
		}
	}
	var out bytes.Buffer
	if err := WriteTCPMessage(&out, bytes.Repeat([]byte("x"), 65536)); err == nil {
		t.Fatal("oversized frame written")
	}
}
