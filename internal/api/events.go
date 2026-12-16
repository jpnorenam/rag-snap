package api

import (
	"sync"
	"time"
)

// Event types streamed over the events websocket.
const (
	eventTypeOperation = "operation"
	eventTypeLogging   = "logging"
)

// event is a single typed message published to events subscribers.
type event struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	Metadata  any       `json:"metadata"`

	// owner is the owning principal's key for operation events (never sent).
	owner string
}

// eventsHub fans out events to all connected subscribers. Each subscriber has a
// buffered channel and an optional set of types it wants; a subscriber whose
// buffer is full is skipped for that event (slow consumers drop messages rather
// than block the publisher), matching LXD's best-effort delivery.
type eventsHub struct {
	mu   sync.Mutex
	subs map[*subscriber]struct{}
}

type subscriber struct {
	ch    chan event
	types map[string]bool // nil/empty means all types
	// viewer is the subscribing principal: administrators receive every event,
	// others only events for operations they own and no logging events.
	viewer Principal
}

func newEventsHub() *eventsHub {
	return &eventsHub{subs: map[*subscriber]struct{}{}}
}

// subscribe registers a subscriber for viewer and the given event types (empty =
// all) and returns it along with an unsubscribe function.
func (h *eventsHub) subscribe(viewer Principal, types []string) (sub *subscriber, unsubscribe func()) {
	set := map[string]bool{}
	for _, t := range types {
		set[t] = true
	}
	sub = &subscriber{ch: make(chan event, 64), types: set, viewer: viewer}
	h.mu.Lock()
	h.subs[sub] = struct{}{}
	h.mu.Unlock()
	return sub, func() {
		h.mu.Lock()
		delete(h.subs, sub)
		h.mu.Unlock()
	}
}

// wants reports whether the subscriber wants, and may receive, the event.
func (s *subscriber) wants(e event) bool {
	if !s.viewer.Admin {
		if e.Type != eventTypeOperation || !canSee(s.viewer, e.owner) {
			return false
		}
	}
	if len(s.types) == 0 {
		return true
	}
	return s.types[e.Type]
}

// broadcast delivers an event to every interested subscriber, dropping it for
// any subscriber whose buffer is full.
func (h *eventsHub) broadcast(e event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for sub := range h.subs {
		if !sub.wants(e) {
			continue
		}
		select {
		case sub.ch <- e:
		default:
			// Slow consumer; drop this event for them.
		}
	}
}

// log publishes a logging event with a level and message.
func (h *eventsHub) log(level, message string) {
	h.broadcast(event{
		Type:      eventTypeLogging,
		Timestamp: time.Now(),
		Metadata: map[string]any{
			"level":   level,
			"message": message,
		},
	})
}
