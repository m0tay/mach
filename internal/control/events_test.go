package control

import (
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestEventHistoryRetainsBoundedWindow(t *testing.T) {
	var history eventHistory
	now := timestamppb.Now()
	for range eventHistorySize + 2 {
		history.publish("test", "fixture", "", now)
	}
	event, _, err := history.next(0)
	if err != nil || event.GetSequence() != 3 {
		t.Fatalf("retained replay starts at %v: %v", event, err)
	}
	if _, _, err := history.next(1); status.Code(err) != codes.OutOfRange {
		t.Fatalf("expired cursor: %v", err)
	}
	event, _, err = history.next(2)
	if err != nil || event.GetSequence() != 3 {
		t.Fatalf("resume at retained boundary: %v, %v", event, err)
	}
	event, notify, err := history.next(eventHistorySize + 2)
	if err != nil || event != nil || notify == nil {
		t.Fatalf("caught-up cursor: %v, %v", event, err)
	}
	history.publish("test", "fixture", "", now)
	select {
	case <-notify:
	default:
		t.Fatal("publishing did not wake the watcher")
	}
}
