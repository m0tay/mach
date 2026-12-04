package machdns

import (
	"context"
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

func TestServerAnswersUDPAndTCP(t *testing.T) {
	server, cancel, stopped := startTestServer(t, ServerOptions{})
	defer cancel()
	query := queryMessage(t, "vm.mach.local.", dnsmessage.TypeA)
	probeContext, stopProbe := context.WithTimeout(context.Background(), time.Second)
	defer stopProbe()
	if err := Probe(probeContext, server.Addr().String()); err != nil {
		t.Fatalf("Probe: %v", err)
	}

	udp, err := net.Dial("udp", server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	_ = udp.SetDeadline(time.Now().Add(time.Second))
	if _, err := udp.Write(query); err != nil {
		t.Fatal(err)
	}
	buffer := make([]byte, MaxMessageSize)
	size, err := udp.Read(buffer)
	if err != nil {
		t.Fatal(err)
	}
	assertAResponse(t, buffer[:size])

	tcp, err := net.DialTimeout("tcp", server.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = tcp.SetDeadline(time.Now().Add(time.Second))
	if err := WriteTCPMessage(tcp, query); err != nil {
		t.Fatal(err)
	}
	response, err := ReadTCPMessage(tcp)
	_ = tcp.Close()
	if err != nil {
		t.Fatal(err)
	}
	assertAResponse(t, response)

	cancel()
	if err := <-stopped; err != nil {
		t.Fatalf("Serve after cancellation: %v", err)
	}
}

func TestServerBoundsTCPConnectionsAndDeadline(t *testing.T) {
	server, cancel, stopped := startTestServer(t, ServerOptions{
		TCPTimeout: 100 * time.Millisecond, MaxTCPConnections: 1,
	})
	defer cancel()

	first, err := net.DialTimeout("tcp", server.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	// Hold the sole slot with an incomplete framed message.
	if _, err := first.Write([]byte{0, 20, 1}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)

	second, err := net.DialTimeout("tcp", server.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	_ = second.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := second.Write([]byte{0, 12}); err != nil {
		t.Fatal(err)
	}
	var byteBuffer [1]byte
	if _, err := second.Read(byteBuffer[:]); err == nil {
		t.Fatal("TCP connection beyond configured limit remained open")
	}

	_ = first.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := first.Read(byteBuffer[:]); err == nil {
		t.Fatal("idle TCP connection remained open beyond its deadline")
	}
	cancel()
	if err := <-stopped; err != nil {
		t.Fatalf("Serve after cancellation: %v", err)
	}
}

func TestServerRejectsUnsafeListenOptions(t *testing.T) {
	handler, err := NewMap("mach.local.", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, options := range []ServerOptions{
		{Address: "0.0.0.0:0"},
		{Address: "localhost:0"},
		{TCPTimeout: -time.Second},
		{MaxTCPConnections: -1},
	} {
		if server, err := Listen(handler, options); err == nil {
			_ = server.Close()
			t.Fatalf("accepted unsafe options: %+v", options)
		}
	}
}

func startTestServer(t *testing.T, options ServerOptions) (*Server, context.CancelFunc, <-chan error) {
	t.Helper()
	handler, err := NewMap("mach.local.", map[string]netip.Addr{
		"vm.mach.local.": netip.MustParseAddr("192.168.75.28"),
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := Listen(handler, options)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(ctx) }()
	return server, cancel, stopped
}

func assertAResponse(t *testing.T, message []byte) {
	t.Helper()
	var parser dnsmessage.Parser
	header, err := parser.Start(message)
	if err != nil {
		t.Fatal(err)
	}
	if header.RCode != dnsmessage.RCodeSuccess || !header.Authoritative {
		t.Fatalf("response header = %+v", header)
	}
	if _, err := parser.AllQuestions(); err != nil {
		t.Fatal(err)
	}
	answers, err := parser.AllAnswers()
	if err != nil || len(answers) != 1 {
		t.Fatalf("answers = %v, %v", answers, err)
	}
	answer, ok := answers[0].Body.(*dnsmessage.AResource)
	if !ok || binary.BigEndian.Uint32(answer.A[:]) != 0xc0a84b1c {
		t.Fatalf("answer = %#v", answers[0])
	}
}
