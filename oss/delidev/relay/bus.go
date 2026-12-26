// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

const (
	// maxNoticeDevices keeps a notice below the 8000 bytes of a PostgreSQL
	// notification. An event has less than 1 KiB, and a device needs 39 bytes.
	maxNoticeDevices = 100
	// noticeQueue is how many notices wait while the database is slow. Later ones
	// are lost for the other processes, because delivery is best effort.
	noticeQueue   = 1024
	noticeTimeout = 5 * time.Second
	// Reconnect delays of the listener.
	listenRetryMin = 500 * time.Millisecond
	listenRetryMax = 30 * time.Second
)

type noticeKind string

const (
	// noticeMessage carries a message for desktop devices.
	noticeMessage noticeKind = "message"
	// noticeDelivered says that a process sent a message to a device.
	noticeDelivered noticeKind = "delivered"
	// noticeRemoved says that a device was deleted.
	noticeRemoved noticeKind = "removed"
)

// notice is what relay processes tell each other through PostgreSQL
// notifications. PostgreSQL does not store a notification in a table.
type notice struct {
	Origin  string     `json:"origin"`
	Kind    noticeKind `json:"kind"`
	Devices []string   `json:"devices"`
	ID      string     `json:"id,omitempty"`
	// Body is a WatchEventsResponse in the binary Protobuf format.
	Body []byte `json:"body,omitempty"`
	// Expires is when a message is too old, so that a late notice does not give it
	// more time.
	Expires time.Time `json:"expires,omitzero"`
}

// bus connects the hubs of all relay processes that share a database. The hub of
// this process gets every message directly, so that a lost listener connection
// affects only the other processes.
type bus struct {
	relay  *Relay
	origin string
	queue  chan notice
	// listening is closed when the listener is ready for the first time.
	listening chan struct{}
}

func newBus(r *Relay) (*bus, error) {
	origin, err := uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	return &bus{relay: r, origin: origin, queue: make(chan notice, noticeQueue), listening: make(chan struct{})}, nil
}

func (b *bus) enqueue(n notice) {
	n.Origin = b.origin
	select {
	case b.queue <- n:
	default:
		b.relay.log.Warn("relay_notice_dropped", "kind", n.Kind)
	}
}

// send gives a message to desktop devices in every process.
func (b *bus) send(devices []string, id string, body *delidevv1.WatchEventsResponse) {
	if len(devices) == 0 {
		return
	}
	m := message{id: id, body: body, expires: b.relay.now().Add(holdTime)}
	// The other processes must learn of the message before a stream of this one
	// can report its delivery, so enqueue it first.
	if encoded, err := proto.Marshal(body); err != nil {
		b.relay.log.LogAttrs(context.Background(), slog.LevelError, "relay_notice_failed", errorAttr(err))
	} else {
		for start := 0; start < len(devices); start += maxNoticeDevices {
			b.enqueue(notice{Kind: noticeMessage, Devices: devices[start:min(start+maxNoticeDevices, len(devices))], ID: id, Body: encoded, Expires: m.expires})
		}
	}
	for _, device := range devices {
		b.relay.hub.publish(device, m)
	}
}

func (b *bus) delivered(device, id string) {
	b.enqueue(notice{Kind: noticeDelivered, Devices: []string{device}, ID: id})
}

func (b *bus) removed(device string) {
	b.relay.hub.remove(device)
	b.enqueue(notice{Kind: noticeRemoved, Devices: []string{device}})
}

// run sends the queued notices until the context is done.
func (b *bus) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case n := <-b.queue:
			b.notify(ctx, n)
		}
	}
}

func (b *bus) notify(ctx context.Context, n notice) {
	payload, err := json.Marshal(n)
	if err == nil {
		notifyCtx, cancel := context.WithTimeout(ctx, noticeTimeout)
		defer cancel()
		err = b.relay.store.Notify(notifyCtx, string(payload))
	}
	if err != nil && ctx.Err() == nil {
		b.relay.log.LogAttrs(ctx, slog.LevelWarn, "relay_notice_failed", slog.Any("kind", n.Kind), errorAttr(err))
	}
}

// listen receives the notices of the other processes until the context is done.
func (b *bus) listen(ctx context.Context) {
	delay := listenRetryMin
	first := true
	for ctx.Err() == nil {
		err := b.relay.store.Listen(ctx, func() {
			delay = listenRetryMin
			if first {
				first = false
				close(b.listening)
			}
		}, b.receive)
		if ctx.Err() != nil {
			return
		}
		b.relay.log.LogAttrs(ctx, slog.LevelWarn, "relay_listener_lost", errorAttr(err), slog.Duration("retry_in", delay))
		select {
		case <-ctx.Done():
		case <-time.After(delay):
		}
		delay = min(delay*2, listenRetryMax)
	}
}

func (b *bus) receive(payload string) {
	var n notice
	if err := json.Unmarshal([]byte(payload), &n); err != nil {
		b.relay.log.Warn("relay_notice_invalid")
		return
	}
	if n.Origin == b.origin {
		return
	}
	switch n.Kind {
	case noticeMessage:
		body := &delidevv1.WatchEventsResponse{}
		if err := proto.Unmarshal(n.Body, body); err != nil {
			b.relay.log.Warn("relay_notice_invalid")
			return
		}
		m := message{id: n.ID, body: body, expires: n.Expires}
		for _, device := range n.Devices {
			b.relay.hub.publish(device, m)
		}
	case noticeDelivered:
		for _, device := range n.Devices {
			b.relay.hub.delivered(device, n.ID)
		}
	case noticeRemoved:
		for _, device := range n.Devices {
			b.relay.hub.remove(device)
		}
	}
}
