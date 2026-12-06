package control

import (
	"context"
	"sync"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
	"github.com/m0tay/mach/internal/logx"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const eventHistorySize = 128

// Events are immutable after publication. A closed notification channel
// wakes every watcher without holding a queue per connection.
type eventHistory struct {
	mu     sync.Mutex
	events [eventHistorySize]*api.WatchEventsResponse
	latest uint64
	notify chan struct{}
}

func (h *eventHistory) publish(kind, resource, message string, at *timestamppb.Timestamp) {
	logx.From(context.Background()).Info("event", "kind", kind, "resource", resource, "message", message, "occurred_at", at)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.latest++
	h.events[(h.latest-1)%eventHistorySize] = &api.WatchEventsResponse{
		Sequence: h.latest, OccurredAt: at, Kind: kind, Resource: resource, Message: message,
	}
	if h.notify != nil {
		close(h.notify)
	}
	h.notify = make(chan struct{})
}

func (h *eventHistory) next(after uint64) (*api.WatchEventsResponse, <-chan struct{}, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	after, err := retainedCursor(after, h.latest)
	if err != nil {
		return nil, nil, err
	}
	if after == h.latest {
		return nil, h.notify, nil
	}
	return h.events[after%eventHistorySize], nil, nil
}

func retainedCursor(after, latest uint64) (uint64, error) {
	if after > latest || (after != 0 && latest-after > eventHistorySize) {
		return 0, status.Error(codes.OutOfRange, "event cursor is outside the retained history")
	}
	if after == 0 && latest > eventHistorySize {
		return latest - eventHistorySize, nil
	}
	return after, nil
}

func (h *eventHistory) snapshot(after uint64) ([]*api.WatchEventsResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	after, err := retainedCursor(after, h.latest)
	if err != nil {
		return nil, err
	}
	events := make([]*api.WatchEventsResponse, 0, h.latest-after)
	for sequence := after; sequence < h.latest; sequence++ {
		events = append(events, h.events[sequence%eventHistorySize])
	}
	return events, nil
}

func (s *server) WatchEvents(req *api.WatchEventsRequest, stream grpc.ServerStreamingServer[api.WatchEventsResponse]) error {
	after := req.GetAfterSequence()
	if req.GetSnapshot() {
		events, err := s.events.snapshot(after)
		if err != nil {
			return err
		}
		for _, event := range events {
			if err := stream.Send(event); err != nil {
				return err
			}
		}
		return nil
	}
	for {
		event, notify, err := s.events.next(after)
		if err != nil {
			return err
		}
		if event != nil {
			if err := stream.Send(event); err != nil {
				return err
			}
			after = event.GetSequence()
			continue
		}
		select {
		case <-stream.Context().Done():
			return stream.Context().Err()
		case <-notify:
		}
	}
}
