// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
)

// TestLateHeartbeatAckDoesNotReviveChannel processes an acknowledgement around
// the deadline before the watchdog reads the acknowledgement time. Only an
// acknowledgement before the deadline may extend the channel.
func TestLateHeartbeatAckDoesNotReviveChannel(t *testing.T) {
	t.Parallel()
	const timeout = 25 * time.Second
	for _, tc := range []struct {
		name    string
		ackedAt time.Duration
		extends bool
	}{
		{name: "before the deadline", ackedAt: timeout - time.Nanosecond, extends: true},
		{name: "at the deadline", ackedAt: timeout},
		{name: "after the deadline", ackedAt: timeout + time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cp := testcp.New(t)
			st, id := enrollDevice(t, cp)
			a := newAgent(t, cp, st, id, func(opts *Options) { opts.AckTimeout = timeout })
			t.Cleanup(a.shutdown)

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				c := &conn{done: make(chan struct{}), cancel: cancel, logger: a.logger, acked: time.Now(), sentHB: 1}

				time.Sleep(tc.ackedAt)
				a.dispatch(ctx, ctx, c, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_HeartbeatAck{
					HeartbeatAck: &ownsandv1.HeartbeatAck{Sequence: 1},
				}})
				// The watchdog starts only now, so it reads the
				// acknowledgement time after the handler ran.
				go a.ackWatchdog(ctx, c, cancel)
				synctest.Wait()

				closed := func() bool {
					select {
					case <-c.done:
						return true
					default:
						return false
					}
				}
				if !tc.extends {
					if !closed() || ctx.Err() == nil {
						t.Fatal("the late acknowledgement kept the channel open")
					}
					return
				}
				time.Sleep(timeout - time.Nanosecond)
				synctest.Wait()
				if closed() {
					t.Fatal("the channel closed before the extended deadline")
				}
				time.Sleep(time.Nanosecond)
				synctest.Wait()
				if !closed() || ctx.Err() == nil {
					t.Fatal("the channel stayed open after the extended deadline")
				}
			})
		})
	}
}
