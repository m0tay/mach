package worker

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestParentWatchdogCancelsWorker(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(parentWatchdogEnv, strconv.Itoa(int(read.Fd())))
	ctx, stop, err := WithParentWatchdog(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := write.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("worker context was not canceled after controller pipe closed")
	}
}
