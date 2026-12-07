package fdpass

import (
	"os"
	"testing"
	"time"
)

func TestU9FDRegistryTakeExpiryAndClose(t *testing.T) {
	r := NewRegistry(time.Hour)
	now := time.Now()
	r.now = func() time.Time { return now }
	f, err := os.CreateTemp(t.TempDir(), "f")
	if err != nil {
		t.Fatal(err)
	}
	token := r.Put(f)
	if got, ok := r.Take(token); !ok || got != f {
		t.Fatalf("take=%v %v", got, ok)
	}
	if _, ok := r.Take(token); ok {
		t.Fatal("token reused")
	}
	old, err := os.CreateTemp(t.TempDir(), "old")
	if err != nil {
		t.Fatal(err)
	}
	r.Put(old)
	now = now.Add(2 * time.Hour)
	if _, ok := r.Take("missing"); ok {
		t.Fatal("missing token found")
	}
	if _, err := old.Stat(); err == nil {
		t.Fatal("expired file remained open")
	}
	left, err := os.CreateTemp(t.TempDir(), "left")
	if err != nil {
		t.Fatal(err)
	}
	r.Put(left)
	r.Close()
	if _, err := left.Stat(); err == nil {
		t.Fatal("closed registry file still open")
	}
	if _, err := Send("", nil); err == nil {
		t.Fatal("nil fd accepted")
	}
}
