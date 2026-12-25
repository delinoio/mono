// SPDX-License-Identifier: FSL-1.1-ALv2

package analytics

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Queue captures events in the background, so that PostHog never delays an
// RPC. It drops events when too many are in progress.
type Queue struct {
	client Client
	log    *slog.Logger
	slots  chan struct{}
	group  sync.WaitGroup
}

func NewQueue(c Client, log *slog.Logger) *Queue {
	return &Queue{client: c, log: log, slots: make(chan struct{}, 64)}
}

// Capture sends one event. Without an API key, it does nothing.
func (q *Queue) Capture(user, org string, event Event, p Properties) {
	if q.client.APIKey == "" {
		return
	}
	select {
	case q.slots <- struct{}{}:
	default:
		q.log.Warn("analytics_event_dropped", "event", string(event))
		return
	}
	q.group.Go(func() {
		defer func() { <-q.slots }()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := q.client.Capture(ctx, user, org, event, p); err != nil {
			q.log.Warn("analytics_event_failed", "event", string(event))
		}
	})
}

// Wait returns when no event is in progress.
func (q *Queue) Wait() { q.group.Wait() }
