package logx

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

func TestU9LogxSetupFallbackAndRotationEdges(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	_, closeLog := Setup(filepath.Join(t.TempDir(), "file"), "x", "c", "v")
	if err := closeLog(); err != nil {
		t.Fatal(err)
	}
	if _, closeLog := Setup(filepath.Join(t.TempDir(), "not-a-dir"), "x", "c", "v"); closeLog() != nil {
		t.Fatal("discard close failed")
	}
	w, err := newRotatingWriter(filepath.Join(t.TempDir(), "x"))
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 6; i++ {
		if err := os.WriteFile(w.path+"."+string(rune('0'+i)), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.Write([]byte(strings.Repeat("x", int(rotateAt)+1))); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("closed")); err == nil {
		t.Fatal("write after close succeeded")
	}
	if _, id := WithRequestID(context.Background(), "fixed"); id != "fixed" || RequestID(context.Background()) != "" {
		t.Fatal("request id context")
	}
	_ = From(context.Background())
}

type u9Stream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s u9Stream) Context() context.Context { return s.ctx }

func TestU9LogxInterceptorsAndContext(t *testing.T) {
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs(RequestIDKey, "incoming"))
	if got := RequestID(ctx); got != "" {
		t.Fatalf("raw incoming context leaked id=%q", got)
	}
	server := UnaryServerInterceptor()
	resp, err := server(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/x"}, func(ctx context.Context, _ any) (any, error) {
		if RequestID(ctx) != "incoming" {
			t.Fatal("missing incoming id")
		}
		return nil, errors.New("failed")
	})
	if resp != nil || err == nil {
		t.Fatalf("server result=%v %v", resp, err)
	}
	resp, err = server(context.Background(), nil, &grpc.UnaryServerInfo{FullMethod: "/panic"}, func(context.Context, any) (any, error) { panic("boom") })
	if resp != nil || err == nil {
		t.Fatalf("panic result=%v %v", resp, err)
	}
	var gotID string
	err = UnaryClientInterceptor()(context.Background(), "/x", nil, nil, nil, func(ctx context.Context, _ string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
		gotID = RequestID(ctx)
		return nil
	})
	if err != nil || gotID == "" {
		t.Fatalf("client interceptor id=%q err=%v", gotID, err)
	}
	stream := StreamServerInterceptor()
	err = stream(nil, u9Stream{ctx: ctx}, &grpc.StreamServerInfo{FullMethod: "/stream"}, func(_ any, s grpc.ServerStream) error {
		if RequestID(s.Context()) != "incoming" {
			t.Fatal("stream id")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = stream(nil, u9Stream{ctx: ctx}, &grpc.StreamServerInfo{FullMethod: "/panic"}, func(any, grpc.ServerStream) error { panic("stream boom") })
	if err == nil {
		t.Fatal("stream panic lost")
	}
	_, err = StreamClientInterceptor()(context.Background(), &grpc.StreamDesc{}, nil, "/stream", func(ctx context.Context, _ *grpc.StreamDesc, _ *grpc.ClientConn, _ string, _ ...grpc.CallOption) (grpc.ClientStream, error) {
		return nil, errors.New("stream fail")
	})
	if err == nil {
		t.Fatal("stream error lost")
	}
}
