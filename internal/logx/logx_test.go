package logx

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestLogFile(t *testing.T) {
	root := t.TempDir()
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	_, closeLog := Setup(root, "x.log", "test", "v")
	slogDefault().Info("hello")
	if err := closeLog(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(Dir(root), "x.log"))
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"component", "pid", "version"} {
		if record[key] == nil {
			t.Fatalf("missing %s", key)
		}
	}
}

func TestRotateWrite(t *testing.T) {
	w, err := newRotatingWriter(filepath.Join(t.TempDir(), "x.log"))
	if err != nil {
		t.Fatal(err)
	}
	line := []byte(strings.Repeat("x", 4096) + "\n")
	for range 3000 {
		if _, err := w.Write(line); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.path + ".1"); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentWrite(t *testing.T) {
	w, err := newRotatingWriter(filepath.Join(t.TempDir(), "x.log"))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) { defer wg.Done(); _, _ = w.Write([]byte(strings.Repeat(string(rune('a'+i)), 128) + "\n")) }(i)
	}
	wg.Wait()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(w.path)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(data), "\n"); lines != 32 {
		t.Fatalf("lines = %d", lines)
	}
}

func TestLevel(t *testing.T) {
	for _, test := range []struct {
		value string
		want  int
	}{{"debug", -4}, {"info", 0}, {"warn", 4}, {"error", 8}, {"bad", 0}} {
		if old := os.Getenv("MACH_LOG_LEVEL"); old != "" {
			t.Cleanup(func() { _ = os.Setenv("MACH_LOG_LEVEL", old) })
		} else {
			t.Cleanup(func() { _ = os.Unsetenv("MACH_LOG_LEVEL") })
		}
		_ = os.Setenv("MACH_LOG_LEVEL", test.value)
		if got := int(logLevel()); got != test.want {
			t.Fatalf("%s: %d", test.value, got)
		}
	}
}

func TestRequestIDRPC(t *testing.T) {
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer(grpc.UnaryInterceptor(UnaryServerInterceptor()))
	server.RegisterService(&grpc.ServiceDesc{ServiceName: "test.Service", HandlerType: (*testService)(nil), Methods: []grpc.MethodDesc{{MethodName: "Call", Handler: testHandler}}}, testServiceFunc(func(ctx context.Context, _ proto.Message) (proto.Message, error) {
		if RequestID(ctx) == "" {
			return nil, errors.New("request ID missing")
		}
		return &emptypb.Empty{}, nil
	}))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///buf", grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ctx, _ = outgoing(ctx)
	if md, ok := metadata.FromOutgoingContext(ctx); !ok || len(md.Get(RequestIDKey)) != 1 {
		t.Fatalf("outgoing metadata = %v", md)
	}
	if err := conn.Invoke(ctx, "/test.Service/Call", &emptypb.Empty{}, &emptypb.Empty{}); err != nil {
		t.Fatal(err)
	}
}

func TestRecover(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("panic was not re-raised")
		}
	}()
	defer Recover("test")
	panic("boom")
}

type testService interface{}
type testServiceFunc func(context.Context, proto.Message) (proto.Message, error)

func testHandler(srv interface{}, ctx context.Context, dec func(interface{}) error, interceptor grpc.UnaryServerInterceptor) (interface{}, error) {
	req := &emptypb.Empty{}
	if err := dec(req); err != nil {
		return nil, err
	}
	handler := func(ctx context.Context, req interface{}) (interface{}, error) {
		return srv.(testServiceFunc)(ctx, req.(proto.Message))
	}
	if interceptor != nil {
		return interceptor(ctx, req, &grpc.UnaryServerInfo{FullMethod: "/test.Service/Call"}, handler)
	}
	return handler(ctx, req)
}

// Keep the test's default logger available without exporting an implementation detail.
func slogDefault() *slog.Logger { return slog.Default() }
