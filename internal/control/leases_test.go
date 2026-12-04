package control

import (
	"context"
	"os"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestWaitPersistentWorkerLeaseWaitsForRelease(t *testing.T) {
	root := t.TempDir()
	held, err := lockPersistentWorker(root, "vm")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		held.Close()
	}()
	lease, err := waitPersistentWorkerLease(context.Background(), root, "vm")
	if err != nil {
		t.Fatal(err)
	}
	lease.Close()
}

func TestWaitPersistentWorkerLeaseTimesOutWithAborted(t *testing.T) {
	root := t.TempDir()
	held, err := lockPersistentWorker(root, "vm")
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = waitPersistentWorkerLease(ctx, root, "vm")
	if status.Code(err) != codes.Aborted || status.Convert(err).Message() != "a worker still holds the VM disk lease" {
		t.Fatalf("error = %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("waited %v", time.Since(start))
	}
}

func TestWaitPersistentWorkerLeaseReturnsOtherErrorsImmediately(t *testing.T) {
	// A root that is a file makes the lease directory unpreparable.
	file := t.TempDir() + "/file"
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err := waitPersistentWorkerLease(context.Background(), file, "vm")
	if status.Code(err) == codes.OK || status.Code(err) == codes.Aborted {
		t.Fatalf("error = %v", err)
	}
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("waited %v", time.Since(start))
	}
}
