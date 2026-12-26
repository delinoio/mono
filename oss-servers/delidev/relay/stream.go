// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"sync"
	"time"

	"connectrpc.com/connect"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

const (
	// keepaliveInterval leaves room below the 30 seconds of the contract.
	keepaliveInterval = 20 * time.Second
	// A stream ends between streamMin and streamMin+streamJitter, before the 14
	// minutes of the contract. The jitter spreads the new connections.
	streamMin    = 12 * time.Minute
	streamJitter = time.Minute
	// writeTimeout ends a stream whose peer accepts no data.
	writeTimeout = 15 * time.Second

	// holdTime is how long an event waits for a stream.
	holdTime = 5 * time.Minute
	// maxPending limits the messages that wait for one device, and maxHeld the
	// devices without a stream that have such messages. The relay drops the
	// oldest message or the new device above the limit.
	maxPending = 200
	maxHeld    = 50_000
)

// message is a message for a desktop device. The ID is the same in every relay
// process.
type message struct {
	id      string
	body    *delidevv1.WatchEventsResponse
	expires time.Time
}

// stream is the open WatchEvents call of a device in this process.
type stream struct {
	pending []message
	// wake has one element when pending is not empty.
	wake chan struct{}
	// ended is closed with a reason when the stream must end.
	ended  chan struct{}
	reason error
}

// hub keeps the streams of this process and the messages that wait for one.
type hub struct {
	now func() time.Time

	mu      sync.Mutex
	streams map[string]*stream
	held    map[string][]message
	closed  bool
}

var (
	errReplaced = connect.NewError(connect.CodeAborted, errors.New("a newer stream of the device replaced this one"))
	errRemoved  = connect.NewError(connect.CodeUnauthenticated, errors.New("the device was deleted"))
	errStopping = connect.NewError(connect.CodeUnavailable, errors.New("the relay is stopping"))
)

func newHub(now func() time.Time) *hub {
	return &hub{now: now, streams: map[string]*stream{}, held: map[string][]message{}}
}

// unexpired returns the messages that can still be sent, at most maxPending.
func (h *hub) unexpired(messages []message) []message {
	now := h.now()
	kept := messages[:0:0]
	for _, m := range messages {
		if m.expires.After(now) {
			kept = append(kept, m)
		}
	}
	return kept[max(0, len(kept)-maxPending):]
}

func (s *stream) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// publish gives a message to the stream of a device or holds it.
func (h *hub) publish(device string, m message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s, ok := h.streams[device]; ok {
		s.pending = h.unexpired(append(s.pending, m))
		s.signal()
		return
	}
	h.hold(device, []message{m})
}

func (h *hub) hold(device string, messages []message) {
	current, ok := h.held[device]
	if h.closed || (!ok && len(h.held) >= maxHeld) {
		return
	}
	if kept := h.unexpired(append(current, messages...)); len(kept) > 0 {
		h.held[device] = kept
	} else {
		delete(h.held, device)
	}
}

// delivered forgets a message that another process sent to the device.
func (h *hub) delivered(device, id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	kept := h.held[device][:0:0]
	for _, m := range h.held[device] {
		if m.id != id {
			kept = append(kept, m)
		}
	}
	if len(kept) == 0 {
		delete(h.held, device)
	} else {
		h.held[device] = kept
	}
}

func (s *stream) end(reason error) {
	s.reason = reason
	close(s.ended)
}

// attach opens the stream of a device. It replaces an older one, because the
// peer of an older stream is usually gone, and takes over its messages.
func (h *hub) attach(device string) (*stream, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, errStopping
	}
	s := &stream{wake: make(chan struct{}, 1), ended: make(chan struct{})}
	waiting := h.held[device]
	delete(h.held, device)
	if old, ok := h.streams[device]; ok {
		waiting = append(old.pending, waiting...)
		old.pending = nil
		old.end(errReplaced)
	}
	if s.pending = h.unexpired(waiting); len(s.pending) > 0 {
		s.signal()
	}
	h.streams[device] = s
	return s, nil
}

// detach closes a stream. The messages that it did not send, and the one that
// failed, wait for the next stream.
func (h *hub) detach(device string, s *stream, failed []message) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if current, ok := h.streams[device]; ok && current != s {
		if len(failed) > 0 {
			current.pending = h.unexpired(append(failed, current.pending...))
			current.signal()
		}
		return
	}
	select {
	case <-s.ended:
		if errors.Is(s.reason, errRemoved) {
			return
		}
	default:
	}
	delete(h.streams, device)
	h.hold(device, append(failed, s.pending...))
	s.pending = nil
}

// take removes and returns the messages of a stream.
func (h *hub) take(s *stream) []message {
	h.mu.Lock()
	defer h.mu.Unlock()
	messages := h.unexpired(s.pending)
	s.pending = nil
	return messages
}

// remove ends the stream of a deleted device and drops its messages.
func (h *hub) remove(device string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.held, device)
	if s, ok := h.streams[device]; ok {
		delete(h.streams, device)
		s.pending = nil
		s.end(errRemoved)
	}
}

// expire drops the held messages that are too old.
func (h *hub) expire() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for device := range h.held {
		h.hold(device, nil)
	}
}

// close ends every stream and accepts no new one.
func (h *hub) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	clear(h.held)
	for device, s := range h.streams {
		delete(h.streams, device)
		s.end(errStopping)
	}
}

// CloseStreams ends every WatchEvents call, so that an HTTP server can shut down
// without waiting for them. The apps connect again.
func (r *Relay) CloseStreams() { r.hub.close() }

func (s *service) WatchEvents(ctx context.Context, _ *connect.Request[delidevv1.WatchEventsRequest], out *connect.ServerStream[delidevv1.WatchEventsResponse]) error {
	device := deviceFrom(ctx)
	if !isDesktop(device.Platform) {
		return connect.NewError(connect.CodeFailedPrecondition, errors.New("a mobile device receives pushes"))
	}
	setWriteDeadline := func(time.Time) {}
	if l, ok := ctx.Value(requestLogKey{}).(*requestLog); ok {
		// The request is complete. Without this change, the read deadline would
		// end the stream.
		_ = l.controller.SetReadDeadline(time.Time{})
		setWriteDeadline = func(at time.Time) { _ = l.controller.SetWriteDeadline(at) }
	}
	send := func(m *delidevv1.WatchEventsResponse) error {
		setWriteDeadline(time.Now().Add(s.relay.writeTime))
		if err := out.Send(m); err != nil {
			return err
		}
		// HTTP/2 resets a stream when its deadline expires, also when no write is
		// blocked, so an idle stream must not have one.
		setWriteDeadline(time.Time{})
		return nil
	}
	// The end of the response is a write too.
	defer func() { setWriteDeadline(time.Now().Add(s.relay.writeTime)) }()
	open, err := s.relay.hub.attach(device.ID)
	if err != nil {
		return err
	}
	var failed []message
	defer func() { s.relay.hub.detach(device.ID, open, failed) }()

	keepalive := &delidevv1.WatchEventsResponse{Message: &delidevv1.WatchEventsResponse_Keepalive{Keepalive: &delidevv1.Keepalive{}}}
	if err := send(keepalive); err != nil {
		return err
	}
	ticker := time.NewTicker(s.relay.keepalive)
	defer ticker.Stop()
	end := time.NewTimer(s.relay.streamTime + rand.N(s.relay.streamJitter))
	defer end.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-open.ended:
			return open.reason
		case <-end.C:
			return nil
		case <-ticker.C:
			if err := send(keepalive); err != nil {
				return err
			}
		case <-open.wake:
			messages := s.relay.hub.take(open)
			for i, m := range messages {
				if err := send(m.body); err != nil {
					failed = messages[i:]
					return err
				}
				s.relay.bus.delivered(device.ID, m.id)
				s.relay.log.LogAttrs(ctx, slog.LevelDebug, "relay_event_streamed", slog.String("device_id", device.ID), slog.String("event_id", m.id))
			}
		}
	}
}
