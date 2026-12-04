package machdns

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func TestAuthoritativeAAndAAAA(t *testing.T) {
	handler, err := NewMap("mach.local", map[string]netip.Addr{
		"Debian.MACH.local.": netip.MustParseAddr("192.168.75.28"),
	})
	if err != nil {
		t.Fatal(err)
	}

	a := exchange(t, handler, "DEBIAN.mach.local.", dnsmessage.TypeA)
	if !a.header.Authoritative || a.header.RCode != dnsmessage.RCodeSuccess || len(a.answers) != 1 {
		t.Fatalf("A response = %+v, answers %v", a.header, a.answers)
	}
	resource, ok := a.answers[0].Body.(*dnsmessage.AResource)
	if !ok || resource.A != [4]byte{192, 168, 75, 28} {
		t.Fatalf("A answer = %#v", a.answers[0])
	}

	aaaa := exchange(t, handler, "debian.mach.local", dnsmessage.TypeAAAA)
	if aaaa.header.RCode != dnsmessage.RCodeSuccess || len(aaaa.answers) != 0 {
		t.Fatalf("AAAA response = %+v, answers %v", aaaa.header, aaaa.answers)
	}
}

func TestUnknownAndSuffixConfusionAreNXDOMAIN(t *testing.T) {
	calls := 0
	handler, err := New("mach.local.", func(name string) (netip.Addr, bool) {
		calls++
		if name != "unknown.mach.local." {
			t.Fatalf("lookup name = %q", name)
		}
		return netip.Addr{}, false
	})
	if err != nil {
		t.Fatal(err)
	}
	if response := exchange(t, handler, "unknown.mach.local.", dnsmessage.TypeA); response.header.RCode != dnsmessage.RCodeNameError {
		t.Fatalf("unknown RCode = %v", response.header.RCode)
	}
	for _, name := range []string{"mach.local.attacker.", "notmach.local.", "mach.local.example."} {
		if response := exchange(t, handler, name, dnsmessage.TypeA); response.header.RCode != dnsmessage.RCodeNameError {
			t.Fatalf("confused name %q RCode = %v", name, response.header.RCode)
		}
	}
	if calls != 1 {
		t.Fatalf("lookup calls = %d, want only the owned unknown name", calls)
	}
}

func TestMapRejectsInvalidOrForeignRecords(t *testing.T) {
	for _, records := range []map[string]netip.Addr{
		{"outside.example.": netip.MustParseAddr("192.0.2.1")},
		{"name.mach.local.": netip.MustParseAddr("2001:db8::1")},
		{"Name.mach.local": netip.MustParseAddr("192.0.2.1"), "name.mach.local.": netip.MustParseAddr("192.0.2.2")},
	} {
		if _, err := NewMap("mach.local.", records); err == nil {
			t.Fatalf("accepted invalid records: %v", records)
		}
	}
	for _, name := range []string{"", " mach.local", ".", "mách.local."} {
		if _, err := NormalizeFQDN(name); err == nil {
			t.Fatalf("normalized invalid name %q", name)
		}
	}
}

func TestMessageBoundsAndTCPFraming(t *testing.T) {
	handler, err := NewMap("mach.local.", map[string]netip.Addr{"vm.mach.local.": netip.MustParseAddr("10.0.0.2")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handler.HandleMessage(make([]byte, 11)); err == nil {
		t.Fatal("short message accepted")
	}
	if _, err := handler.HandleMessage(make([]byte, MaxMessageSize+1)); err == nil {
		t.Fatal("oversized message accepted")
	}

	query := queryMessage(t, "vm.mach.local.", dnsmessage.TypeA)
	var framed bytes.Buffer
	if err := WriteTCPMessage(&framed, query); err != nil {
		t.Fatal(err)
	}
	if got := int(binary.BigEndian.Uint16(framed.Bytes()[:2])); got != len(query) {
		t.Fatalf("TCP prefix = %d, want %d", got, len(query))
	}
	read, err := ReadTCPMessage(&framed)
	if err != nil || !bytes.Equal(read, query) {
		t.Fatalf("TCP read = %x, %v", read, err)
	}
	for _, size := range []uint16{0, MaxMessageSize + 1} {
		var invalid bytes.Buffer
		_ = binary.Write(&invalid, binary.BigEndian, size)
		if _, err := ReadTCPMessage(&invalid); err == nil {
			t.Fatalf("TCP size %d accepted", size)
		}
	}
}

func TestProtocolErrorsAreBounded(t *testing.T) {
	handler, err := NewMap("mach.local.", nil)
	if err != nil {
		t.Fatal(err)
	}
	query := queryMessage(t, "vm.mach.local.", dnsmessage.TypeA)
	query[2] |= 0x80 // response bit
	if _, err := handler.HandleMessage(query); err == nil {
		t.Fatal("response accepted as query")
	}

	query = queryMessage(t, "vm.mach.local.", dnsmessage.TypeA)
	query[4], query[5] = 0, 2
	if _, err := handler.HandleMessage(query); err == nil {
		t.Fatal("invalid question count accepted")
	}
}

type parsedResponse struct {
	header  dnsmessage.Header
	answers []dnsmessage.Resource
}

func exchange(t *testing.T, handler *Handler, name string, kind dnsmessage.Type) parsedResponse {
	t.Helper()
	response, err := handler.HandleMessage(queryMessage(t, name, kind))
	if err != nil {
		t.Fatal(err)
	}
	var parser dnsmessage.Parser
	header, err := parser.Start(response)
	if err != nil {
		t.Fatal(err)
	}
	questions, err := parser.AllQuestions()
	if err != nil || len(questions) != 1 {
		t.Fatalf("response questions = %v, %v", questions, err)
	}
	answers, err := parser.AllAnswers()
	if err != nil {
		t.Fatal(err)
	}
	return parsedResponse{header: header, answers: answers}
}

func queryMessage(t *testing.T, name string, kind dnsmessage.Type) []byte {
	t.Helper()
	if name != "" && name[len(name)-1] != '.' {
		name += "."
	}
	dnsName, err := dnsmessage.NewName(name)
	if err != nil {
		t.Fatal(err)
	}
	builder := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 0x4242, RecursionDesired: true})
	if err := builder.StartQuestions(); err != nil {
		t.Fatal(err)
	}
	if err := builder.Question(dnsmessage.Question{Name: dnsName, Type: kind, Class: dnsmessage.ClassINET}); err != nil {
		t.Fatal(err)
	}
	message, err := builder.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return message
}
