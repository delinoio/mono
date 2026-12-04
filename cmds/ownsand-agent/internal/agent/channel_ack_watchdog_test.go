// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// TestAckDeadlineIgnoresHeartbeatTicks stages the last acknowledgement at 12s between
// two heartbeat sends. The channel must close at the acknowledgement deadline
// and not at the first send tick after it. The probe variant keeps the
// capability probe blocked for the whole run.
func TestAckDeadlineIgnoresHeartbeatTicks(t *testing.T) {
	t.Parallel()
	for _, blockProbe := range []bool{false, true} {
		name := "idle probe"
		if blockProbe {
			name = "blocked probe"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cp := testcp.New(t)
			st, id := enrollDevice(t, cp)
			var hold <-chan struct{}
			a := newAgent(t, cp, st, id, func(opts *Options) {
				opts.HeartbeatInterval = 10 * time.Second
				opts.AckTimeout = 25 * time.Second
				opts.Runtime = capabilityRuntime{Runtime: opts.Runtime, probe: func(context.Context) vmruntime.Capabilities {
					if hold != nil {
						<-hold
					}
					return vmruntime.Capabilities{}
				}}
			})
			t.Cleanup(a.shutdown)

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				release := make(chan struct{})
				defer close(release)
				c := &conn{queue: make(chan *ownsandv1.AgentEnvelope, sendQueue), done: make(chan struct{}), cancel: cancel, acked: time.Now()}
				initial, _ := a.sampleCapabilities(ctx)
				a.conn = c
				if blockProbe {
					hold = release
				}
				start := time.Now()
				go a.heartbeats(ctx, c, cancel, time.Now(), initial)

				// The first tick (10s) sends a heartbeat and starts the probe, which
				// stays blocked in the second variant. The last valid
				// acknowledgement then arrives between two ticks, at 12s.
				time.Sleep(12 * time.Second)
				c.mu.Lock()
				c.acked = time.Now()
				c.mu.Unlock()

				time.Sleep(a.opts.AckTimeout - time.Second) // 36s
				synctest.Wait()
				select {
				case <-c.done:
					t.Fatalf("channel closed %v after start, before the acknowledgement deadline", time.Since(start))
				default:
				}
				time.Sleep(time.Second)
				synctest.Wait()
				select {
				case <-c.done:
				default:
					t.Fatalf("channel still open %v after start; the deadline is 37s, the next tick 40s", time.Since(start))
				}
				if got, want := time.Since(start), 37*time.Second; got != want {
					t.Fatalf("channel closed at %v, want the acknowledgement deadline %v", got, want)
				}
				if ctx.Err() == nil {
					t.Fatal("the context was not canceled at the deadline")
				}
			})
		})
	}
}
