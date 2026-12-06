package fdpass

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func startServer(t *testing.T, r *Registry) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "fd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- Serve(l, r) }()
	t.Cleanup(func() {
		_ = l.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return path
}

func TestSendAndTake(t *testing.T) {
	r := NewRegistry(time.Minute)
	t.Cleanup(r.Close)
	path := startServer(t, r)

	sender, err := os.CreateTemp("", "fdpass-file")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(sender.Name()); _ = sender.Close() })
	if _, err := sender.WriteString("abcdef"); err != nil {
		t.Fatal(err)
	}
	token, err := Send(path, sender)
	if err != nil {
		t.Fatal(err)
	}
	receiver, ok := r.Take(token)
	if !ok {
		t.Fatal("token was not stored")
	}
	t.Cleanup(func() { _ = receiver.Close() })

	if _, err := sender.Seek(3, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	if _, err := sender.WriteString("X"); err != nil {
		t.Fatal(err)
	}
	if offset, err := receiver.Seek(0, io.SeekCurrent); err != nil || offset != 4 {
		t.Fatalf("shared offset = %d, %v; want 4, nil", offset, err)
	}
	b := make([]byte, 1)
	if _, err := receiver.ReadAt(b, 3); err != nil || string(b) != "X" {
		t.Fatalf("received content = %q, %v; want X, nil", b, err)
	}
	if _, ok := r.Take(token); ok {
		t.Fatal("token was redeemed twice")
	}
	if _, ok := r.Take("unknown"); ok {
		t.Fatal("unknown token was accepted")
	}
}

func TestRegistryExpiresFiles(t *testing.T) {
	now := time.Now()
	r := NewRegistry(time.Minute)
	r.now = func() time.Time { return now }
	f, err := os.CreateTemp("", "fdpass-file")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(f.Name()) })
	token := r.Put(f)
	now = now.Add(time.Minute)
	if _, ok := r.Take(token); ok {
		t.Fatal("expired token was accepted")
	}
	if _, err := f.Stat(); err == nil {
		t.Fatal("expired file was not closed")
	}
}

func TestSendRejectsPipe(t *testing.T) {
	r := NewRegistry(time.Minute)
	t.Cleanup(r.Close)
	path := startServer(t, r)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close(); _ = writer.Close() })
	if _, err := Send(path, reader); err == nil {
		t.Fatal("pipe was accepted")
	}
}

func TestServeRejectsMissingFDAndContinues(t *testing.T) {
	r := NewRegistry(time.Minute)
	t.Cleanup(r.Close)
	path := startServer(t, r)
	conn, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write([]byte{'F'}); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	if _, err := conn.Read(b); !errors.Is(err, io.EOF) {
		t.Fatalf("read error = %v; want EOF", err)
	}
	_ = conn.Close()

	f, err := os.CreateTemp("", "fdpass-file")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(f.Name()); _ = f.Close() })
	if _, err := Send(path, f); err != nil {
		t.Fatalf("server stopped after invalid client: %v", err)
	}
}
