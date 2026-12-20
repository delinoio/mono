// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// fillOutbound queues empty envelopes on conn, which has no writer, until the
// queue is full, and returns the number of queued envelopes.
func fillOutbound(t *testing.T, h *hub.Hub, conn *hub.Conn) int {
	t.Helper()
	for {
		queued, err := h.TrySend(conn.DeviceID, conn.Generation, &ownsandv1.AgentEnvelope{})
		if err != nil {
			t.Fatal(err)
		}
		if !queued {
			return conn.PendingOutbound()
		}
	}
}

// TestDeferredDeleteRechecksLeaseDeadlineAtPublication checks that a delete
// delivery that crosses the confirmed lease deadline after its admission, while
// it waits for the target lookup or for queue space, queues no command on the
// channel and returns the lease-ended error, so that the durable delete stays
// pending for the next holder. A delivery within the deadline, also of a period
// that renewed past its first deadline, still publishes
// (docs/servers-ownsand-api-foundation.md, deletes during the first state
// report).
func TestDeferredDeleteRechecksLeaseDeadlineAtPublication(t *testing.T) {
	t.Parallel()
	type scenario struct {
		name string
		// kind of the delete and the stall that carries the delivery across
		// the deadline.
		snapshot  bool
		fullQueue bool
		// renew confirms a renewal 20 seconds into the period before the
		// delivery starts: the period then runs to 50 seconds.
		renew bool
		// advance is the lease clock step during the stall.
		advance        time.Duration
		wantLeaseEnded bool
	}
	scenarios := []scenario{
		{name: "sandbox lookup crosses the deadline", advance: lease.TTL, wantLeaseEnded: true},
		{name: "sandbox lookup ends past the deadline", advance: lease.TTL + time.Second, wantLeaseEnded: true},
		{name: "sandbox queue wait crosses the deadline", fullQueue: true, advance: lease.TTL, wantLeaseEnded: true},
		{name: "snapshot queue wait crosses the deadline", snapshot: true, fullQueue: true, advance: lease.TTL, wantLeaseEnded: true},
		{name: "sandbox lookup within the deadline", advance: lease.TTL - time.Second},
		{name: "snapshot queue wait within the deadline", snapshot: true, fullQueue: true, advance: lease.TTL - time.Second},
		{name: "sandbox lookup of a renewed period past its first deadline", renew: true, advance: 15 * time.Second},
		{name: "snapshot queue wait of a renewed period past its first deadline", snapshot: true, fullQueue: true, renew: true, advance: 15 * time.Second},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()
			leaseClock := testenv.NewClock()
			ticks := make(chan time.Time, 1)
			f := newMarkerFixtureWith(t, func(o *app.Options) {
				o.LeaseDeadlineNow = leaseClock.Now
				o.LeaseRenewTicks = ticks
			})
			sandboxID := f.create(t)
			if _, err := f.env.DB.Pool.Exec(t.Context(), `UPDATE sandboxes SET delete_pending = true WHERE sandbox_id = $1`, sandboxID); err != nil {
				t.Fatal(err)
			}
			svc := f.env.App.Service
			var period *lease.Period
			if !f.env.App.Lease.WhileHeld(func(p *lease.Period) { period = p }) || period == nil {
				t.Fatal("the lease is not held")
			}
			if sc.renew {
				leaseClock.Advance(20 * time.Second)
				ticks <- time.Now()
				testenv.Eventually(t, "the renewal to extend the period", func() bool {
					ctx, cancel := period.Context(t.Context())
					defer cancel()
					deadline, _ := ctx.Deadline()
					return time.Until(deadline) > 20*time.Second
				})
			}

			// The channel has no writer, so its queue only fills.
			conn := svc.Hub.Register(t.Context(), "bare-device", f.org.ID)
			queued := 0
			if sc.fullQueue {
				queued = fillOutbound(t, svc.Hub, conn)
			}
			commands := svc.PendingCommands()

			lookupEntered := make(chan struct{})
			releaseLookup := make(chan struct{})
			if !sc.snapshot && !sc.fullQueue {
				svc.GateDeleteLookupForTest(func(ctx context.Context) {
					close(lookupEntered)
					select {
					case <-releaseLookup:
					case <-ctx.Done():
					}
				})
			}
			queueWait := make(chan struct{}, 1)
			conn.SetQueueFullWaitHook(func() {
				select {
				case queueWait <- struct{}{}:
				default:
				}
			})
			result := make(chan error, 1)
			go func() {
				id := sandboxID
				if sc.snapshot {
					id = "01900000-0000-7000-8000-0000000000aa"
				}
				result <- svc.DeliverDeleteForTest(context.Background(), conn, period, f.org.ID, id, sc.snapshot)
			}()

			// The delivery was admitted and now stalls in the lookup or in the
			// wait for queue space.
			stall := lookupEntered
			if sc.fullQueue {
				stall = queueWait
			}
			select {
			case <-stall:
			case err := <-result:
				t.Fatalf("the delivery finished before it stalled: %v", err)
			case <-time.After(fixtureLockTimeout):
				t.Fatal("the delivery did not stall")
			}
			leaseClock.Advance(sc.advance)
			if sc.fullQueue {
				// Free one slot: the waiting send reserves it and reaches the
				// publication.
				if _, ok := conn.ReceiveOutbound(); !ok {
					t.Fatal("the channel closed")
				}
				queued--
			} else {
				close(releaseLookup)
			}
			var err error
			select {
			case err = <-result:
			case <-time.After(fixtureLockTimeout):
				t.Fatal("the delivery did not finish")
			}

			if sc.wantLeaseEnded {
				if !api.IsDeleteLeaseEndedForTest(err) {
					t.Fatalf("delivery across the deadline = %v, want the lease-ended error", err)
				}
				if got := conn.PendingOutbound(); got != queued {
					t.Fatalf("queued envelopes = %d, want %d: the delete reached the old channel", got, queued)
				}
				if got := svc.PendingCommands(); got != commands {
					t.Fatalf("pending commands = %d, want %d", got, commands)
				}
				var pending bool
				if !sc.snapshot {
					if err := f.env.DB.Pool.QueryRow(t.Context(), `SELECT delete_pending FROM sandboxes WHERE sandbox_id = $1`, sandboxID).Scan(&pending); err != nil || !pending {
						t.Fatalf("the durable delete is pending = %v (%v), want it kept for the next holder", pending, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("delivery within the deadline: %v", err)
			}
			if got := conn.PendingOutbound(); got != queued+1 {
				t.Fatalf("queued envelopes = %d, want %d: the delete did not reach the channel", got, queued+1)
			}
		})
	}
}
