package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestK3sPortUsesConfiguredValueOrDefault(t *testing.T) {
	root := t.TempDir()
	if got := k3sPort(root); got != defaultK3sPort {
		t.Fatalf("default port = %d", got)
	}
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("k8s:\n  port: 31443\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := k3sPort(root); got != 31443 {
		t.Fatalf("configured port = %d", got)
	}
}
