// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"
)

// A handle that closes while a peer file operation waits for the agent ends
// the operation with errHandleClosed at once, also when the caller's deadline
// is within the skew of the deadline classifier. A context that ended before
// the close keeps its own error.
func TestPeerFileCloseNearCallerDeadline(t *testing.T) {
	t.Parallel()
	operations := []struct {
		name string
		kind string
		run  func(context.Context, *Sandbox) error
	}{
		{"ReadFile", "read", func(ctx context.Context, s *Sandbox) error {
			_, err := s.ReadFile(ctx, "/f", io.Discard)
			return err
		}},
		{"ReadFileBytes", "read", func(ctx context.Context, s *Sandbox) error {
			_, err := s.ReadFileBytes(ctx, "/f")
			return err
		}},
		{"WriteFile", "write", func(ctx context.Context, s *Sandbox) error {
			_, err := s.WriteFile(ctx, "/f", bytes.NewReader([]byte("data")), WriteOptions{})
			return err
		}},
		{"WriteFileBytes", "write", func(ctx context.Context, s *Sandbox) error {
			return s.WriteFileBytes(ctx, "/f", []byte("data"), WriteOptions{})
		}},
	}
	// The deadline is far enough that the operation reaches the agent on a
	// loaded machine, and shorter than the wait for the operation result.
	const deadline = 15 * time.Second
	deadlines := []struct {
		name string
		// skew is the window of the deadline classifier. A skew longer than
		// the deadline puts the close inside the window without timing
		// the close against the deadline.
		skew    time.Duration
		context func(context.Context) (context.Context, context.CancelFunc)
	}{
		{"NearDeadline", time.Minute, func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, deadline)
		}},
		{"FarDeadline", 250 * time.Millisecond, func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, deadline)
		}},
		{"NoDeadline", 250 * time.Millisecond, context.WithCancel},
	}
	for _, tr := range []Transport{TransportAuto, TransportPeerToPeer} {
		for _, op := range operations {
			for _, cc := range closeCases {
				for _, dc := range deadlines {
					t.Run(tr.String()+"/"+op.name+"/"+cc.name+"/"+dc.name, func(t *testing.T) {
						t.Parallel()
						cp := newFakeCP(t)
						cp.agent.setFile("/f", []byte("data"))
						cp.agentGate = make(chan struct{})
						cp.agentHits = make(chan string, 4)
						c := cp.client(t, tr)
						c.timing.callerDeadlineSkew = dc.skew
						// A resend of the held write is not part of this case.
						c.timing.writeAttemptDeadline = time.Minute
						s := cp.handle(t, c)
						ctx, cancel := dc.context(t.Context())
						defer cancel()
						out := make(chan error, 1)
						go func() { out <- op.run(ctx, s) }()
						requireAgentGate(t, op.kind, op.kind, cp.agentHits, out)

						cc.close(t, s)

						requireHandleClosed(t, waitOpErr(t, out))
						if err := ctx.Err(); err != nil {
							t.Fatalf("operation returned after its context ended: %v", err)
						}
						requirePeerFilesWithoutRelay(t, s, cp)
					})
				}
			}
			t.Run(tr.String()+"/"+op.name+"/CanceledBeforeClose", func(t *testing.T) {
				t.Parallel()
				cp := newFakeCP(t)
				cp.agent.setFile("/f", []byte("data"))
				cp.agentGate = make(chan struct{})
				cp.agentHits = make(chan string, 4)
				c := cp.client(t, tr)
				c.timing.writeAttemptDeadline = time.Minute
				s := cp.handle(t, c)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				out := make(chan error, 1)
				go func() { out <- op.run(ctx, s) }()
				requireAgentGate(t, op.kind, op.kind, cp.agentHits, out)

				cancel()
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}

				if err := waitOpErr(t, out); err != context.Canceled {
					t.Fatalf("operation error = %v, want context.Canceled", err)
				}
			})
			t.Run(tr.String()+"/"+op.name+"/DeadlinePassedBeforeClose", func(t *testing.T) {
				t.Parallel()
				cp := newFakeCP(t)
				cp.agent.setFile("/f", []byte("data"))
				cp.agentGate = make(chan struct{})
				cp.agentHits = make(chan string, 4)
				c := cp.client(t, tr)
				c.timing.writeAttemptDeadline = time.Minute
				s := cp.handle(t, c)
				ctx := newManualDeadlineCtx(t.Context())
				defer ctx.cancel()
				out := make(chan error, 1)
				go func() { out <- op.run(ctx, s) }()
				requireAgentGate(t, op.kind, op.kind, cp.agentHits, out)

				ctx.expire()
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}

				if err := waitOpErr(t, out); err != context.DeadlineExceeded {
					t.Fatalf("operation error = %v, want context.DeadlineExceeded", err)
				}
			})
		}
	}
}
