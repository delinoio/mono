// SPDX-License-Identifier: FSL-1.1-ALv2

// Package events distributes the Postgres notifications of session changes to
// the watch streams and the background workers of one instance.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/internal/backoff"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
)

// Channel is the Postgres notification channel.
const Channel = "sandcrew_events"

// Change is one notification. It carries no session content.
type Change struct {
	SessionID      string `json:"s"`
	OrganizationID string `json:"o"`
	Sequence       uint64 `json:"q"`
	// Metadata is true when the session itself changed, not only its transcript.
	Metadata bool `json:"m,omitempty"`
	Deleted  bool `json:"d,omitempty"`
}

type listenerStage string

const (
	listenerConnect listenerStage = "CONNECT"
	listenerListen  listenerStage = "LISTEN"
	listenerWait    listenerStage = "WAIT"
	listenerPing    listenerStage = "PING"
)

type listenerFailure struct {
	stage listenerStage
	err   error
}

func (f listenerFailure) attrs() []any {
	attrs := []any{"stage", f.stage, "error_type", fmt.Sprintf("%T", f.err)}
	var pg *pgconn.PgError
	if errors.As(f.err, &pg) {
		attrs = append(attrs, "sqlstate", pg.Code)
	}
	return attrs
}

// Send queues a change that Postgres delivers when the transaction commits.
func Send(ctx context.Context, tx pgx.Tx, c Change) error {
	payload, err := json.Marshal(c)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "SELECT pg_notify($1,$2)", Channel, string(payload))
	return err
}

// Hub listens on one connection and serves every subscriber of the process.
type Hub struct {
	db  *db.DB
	log *slog.Logger

	mu        sync.Mutex
	subs      map[*Subscription]struct{}
	connected bool
	ready     chan struct{}
}

func NewHub(d *db.DB, log *slog.Logger) *Hub {
	return &Hub{db: d, log: log, subs: map[*Subscription]struct{}{}, ready: make(chan struct{})}
}

// Subscription collects changes until its owner takes them. Changes of one
// session merge, so a slow subscriber holds at most one entry per session.
type Subscription struct {
	hub     *Hub
	match   func(Change) bool
	mu      sync.Mutex
	pending map[string]Change
	lost    bool
	signal  chan struct{}
}

// Subscribe registers a filter. The caller must close the subscription.
func (h *Hub) Subscribe(match func(Change) bool) *Subscription {
	s := &Subscription{hub: h, match: match, pending: map[string]Change{}, signal: make(chan struct{}, 1)}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.subs[s] = struct{}{}
	return s
}
func (s *Subscription) Close() {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	delete(s.hub.subs, s)
}

// C signals that Take has something to return.
func (s *Subscription) C() <-chan struct{} { return s.signal }

// Take returns the collected changes. Lost reports that the listener lost its
// connection, or that it started to listen after the subscription existed, so
// changes can be missing. The owner must read the current state again.
func (s *Subscription) Take() (changes map[string]Change, lost bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changes, lost = s.pending, s.lost
	s.pending, s.lost = map[string]Change{}, false
	return changes, lost
}
func (s *Subscription) add(c Change, lost bool) {
	s.mu.Lock()
	if lost {
		s.lost = true
	} else {
		old := s.pending[c.SessionID]
		c.Metadata = c.Metadata || old.Metadata
		c.Deleted = c.Deleted || old.Deleted
		c.Sequence = max(c.Sequence, old.Sequence)
		s.pending[c.SessionID] = c
	}
	s.mu.Unlock()
	select {
	case s.signal <- struct{}{}:
	default:
	}
}
func (h *Hub) broadcast(c Change, lost bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		if lost || s.match(c) {
			s.add(c, lost)
		}
	}
}

func (h *Hub) setConnected(ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ok && !h.connected {
		close(h.ready)
	} else if !ok && h.connected {
		h.ready = make(chan struct{})
	}
	h.connected = ok
}

// Ready waits until the hub listens, so a subscription misses no change that
// commits afterwards.
func (h *Hub) Ready(ctx context.Context) error {
	h.mu.Lock()
	ready := h.ready
	h.mu.Unlock()
	select {
	case <-ready:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Run listens until ctx ends and reconnects after a failure.
func (h *Hub) Run(ctx context.Context) {
	delay := backoff.Backoff{Min: 100 * time.Millisecond, Max: 5 * time.Second}
	for ctx.Err() == nil {
		failure := h.listen(ctx, delay.Reset)
		h.setConnected(false)
		if ctx.Err() != nil {
			return
		}
		h.log.WarnContext(ctx, "event_listener_lost", failure.attrs()...)
		h.broadcast(Change{}, true)
		_ = backoff.Sleep(ctx, delay.Next())
	}
}
func (h *Hub) listen(ctx context.Context, connected func()) listenerFailure {
	attempt, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(attempt, h.db.Pool.Config().ConnConfig)
	if err != nil {
		return listenerFailure{stage: listenerConnect, err: err}
	}
	defer func() {
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = conn.Close(end)
	}()
	if _, err := conn.Exec(attempt, "LISTEN "+Channel); err != nil {
		return listenerFailure{stage: listenerListen, err: err}
	}
	connected()
	h.log.InfoContext(ctx, "event_listener_listening")
	// Postgres does not keep the notifications of the changes that committed
	// while no connection listened. A subscriber that read after the loss can
	// have missed them, and one that subscribed after the loss signal got no
	// signal at all, so signal every subscriber again. This comes before
	// setConnected: a subscriber that waits in Ready missed nothing.
	h.broadcast(Change{}, true)
	h.setConnected(true)
	for {
		// A dead connection delivers no error by itself, so check it regularly.
		wait, stop := context.WithTimeout(ctx, 30*time.Second)
		n, err := conn.WaitForNotification(wait)
		idle := wait.Err() != nil && ctx.Err() == nil
		stop()
		if err != nil {
			if !idle || conn.IsClosed() {
				return listenerFailure{stage: listenerWait, err: err}
			}
			probe, stop := context.WithTimeout(ctx, 10*time.Second)
			err := conn.Ping(probe)
			stop()
			if err != nil {
				return listenerFailure{stage: listenerPing, err: err}
			}
			continue
		}
		var c Change
		if err := json.Unmarshal([]byte(n.Payload), &c); err != nil {
			h.log.WarnContext(ctx, "event_listener_payload_invalid", "payload_bytes", len(n.Payload))
			continue
		}
		h.broadcast(c, false)
	}
}
