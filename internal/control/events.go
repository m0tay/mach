package control

import (
	"sync"

	api "github.com/m0tay/mach/internal/gen/mach/control/v1alpha1"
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
	if after > h.latest || (after != 0 && h.latest-after > eventHistorySize) {
		return nil, nil, status.Error(codes.OutOfRange, "event cursor is outside the retained history")
	}
	if after == h.latest {
		return nil, h.notify, nil
	}
	if after == 0 && h.latest > eventHistorySize {
		after = h.latest - eventHistorySize
	}
	return h.events[after%eventHistorySize], nil, nil
}

func (s *server) WatchEvents(req *api.WatchEventsRequest, stream grpc.ServerStreamingServer[api.WatchEventsResponse]) error {
	after := req.GetAfterSequence()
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
