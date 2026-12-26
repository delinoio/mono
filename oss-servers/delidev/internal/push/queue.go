// SPDX-License-Identifier: Apache-2.0

package push

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"time"

	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
)

const (
	// RetryTime is how long after its start a push can have another attempt.
	RetryTime = 5 * time.Minute
	workers   = 32
	// maxPushes bounds the pushes in memory, with the ones that wait for another
	// attempt.
	maxPushes = 20_000
)

// Push is a message for one device.
type Push struct {
	DeviceID string
	Platform delidevv1.Platform
	Token    string
	Message  Message
}

// Attempt describes one attempt. Err is nil when the platform accepted the
// message. The reason "expired" means that the queue dropped a retry unsent.
type Attempt struct {
	Push   Push
	Number int
	Err    *Error
	// Retry reports that another attempt follows.
	Retry    bool
	Duration time.Duration
}

type job struct {
	push    Push
	started time.Time
	attempt int
}

// Queue sends pushes in the background and tries temporary failures again.
type Queue struct {
	senders map[delidevv1.Platform]Sender
	now     func() time.Time
	// report receives every attempt.
	report func(context.Context, Attempt)
	// wait runs a function after a delay. A test replaces it.
	wait func(time.Duration, func())

	jobs chan job

	mu      sync.Mutex
	pending int
}

// NewQueue returns a queue. Call Run to send.
func NewQueue(senders map[delidevv1.Platform]Sender, now func() time.Time, report func(context.Context, Attempt)) *Queue {
	return &Queue{
		senders: senders, now: now, report: report, jobs: make(chan job, maxPushes),
		wait: func(d time.Duration, f func()) { time.AfterFunc(d, f) },
	}
}

// Supports reports whether the queue can send to the platform.
func (q *Queue) Supports(platform delidevv1.Platform) bool { return q.senders[platform] != nil }

// Add queues a push. It reports false when the queue is full or has no sender
// for the platform.
func (q *Queue) Add(p Push) bool {
	if !q.Supports(p.Platform) || p.Token == "" {
		return false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.pending >= maxPushes {
		return false
	}
	q.pending++
	// The channel has room for every pending push, so this cannot block.
	q.jobs <- job{push: p, started: q.now(), attempt: 1}
	return true
}

func (q *Queue) finish() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.pending--
}

// Run sends until the context is done. It then finishes the running attempts and
// drops the rest, because delivery is best effort.
func (q *Queue) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case j := <-q.jobs:
					q.attempt(ctx, j)
				}
			}
		})
	}
	wg.Wait()
}

func (q *Queue) attempt(ctx context.Context, j job) {
	// A retry can wait behind many slow pushes until its time is over.
	if j.attempt > 1 && q.now().After(j.started.Add(RetryTime)) {
		q.finish()
		q.report(ctx, Attempt{Push: j.push, Number: j.attempt, Err: &Error{Class: ClassTemporary, Reason: "expired"}})
		return
	}
	started := time.Now()
	sendCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
	defer cancel()
	err := q.senders[j.push.Platform].Send(sendCtx, j.push.Token, j.push.Message)
	a := Attempt{Push: j.push, Number: j.attempt, Duration: time.Since(started)}
	if err != nil {
		if !errors.As(err, &a.Err) {
			a.Err = &Error{Class: ClassRejected, Reason: "internal"}
		}
		if a.Err.Class == ClassTemporary {
			delay := delay(a.Err.After, j.attempt)
			if a.Retry = !q.now().Add(delay).After(j.started.Add(RetryTime)); a.Retry {
				j.attempt++
				q.wait(delay, func() { q.jobs <- j })
			}
		}
	}
	if !a.Retry {
		q.finish()
	}
	q.report(sendCtx, a)
}

// delay doubles after each attempt and adds up to 20 percent, so that many
// pushes do not repeat at the same time.
func delay(after time.Duration, attempt int) time.Duration {
	d := after << min(attempt-1, 10)
	return d + rand.N(d/5+1)
}
