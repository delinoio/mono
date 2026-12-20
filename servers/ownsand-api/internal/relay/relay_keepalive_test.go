// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func echoRequest() *ownsandv1.DataFrame {
	return datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{EchoRequested: true})
}

func requireEchoReply(t *testing.T, frame *ownsandv1.DataFrame) {
	t.Helper()
	if reply := frame.GetRelayKeepalive(); frame.GetStreamId() != 0 || reply == nil || reply.GetEchoRequested() {
		t.Fatalf("sent %v, want a stream-zero keepalive with echo disabled", frame)
	}
}

// fullQueueFixture runs a connection whose writer blocks on its first
// supported-frame-kinds frame and then captures every sent frame in sent. Its
// cleanup closes the connection, releases the writer and joins Run with a
// bound, so a test that fails early leaves no Run or writer goroutine behind,
// even when the capture channel is full.
type fullQueueFixture struct {
	ctx           context.Context
	c             *Conn
	clk           *stepClock
	incoming      chan *ownsandv1.DataFrame
	sent          chan *ownsandv1.DataFrame
	writerBlocked chan struct{}
	// captureReached closes when the send callback has passed the setup gate
	// and is about to send on the capture channel. It closes only once, so it
	// marks the first send that reaches the capture channel.
	captureReached chan struct{}
	captureOnce    sync.Once
	done           *runResult
	finished       <-chan struct{} // the same channel as done.finished
	releaseOnce    sync.Once
	sends          atomic.Int32 // in-flight send callbacks
	release        chan struct{}
}

func newFullQueueFixture(t *testing.T, sentCapacity int) *fullQueueFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	t.Cleanup(cancel)
	clk := newStepClock()
	f := &fullQueueFixture{
		ctx:            ctx,
		c:              NewConnWithClock(ctx, "device", 1, stepLimits, clk),
		clk:            clk,
		incoming:       make(chan *ownsandv1.DataFrame, 5),
		sent:           make(chan *ownsandv1.DataFrame, sentCapacity),
		writerBlocked:  make(chan struct{}),
		captureReached: make(chan struct{}),
		done:           newRunResult(),
		release:        make(chan struct{}),
	}
	c := f.c
	recv := func() (*ownsandv1.DataFrame, error) {
		select {
		case fr := <-f.incoming:
			return fr, nil
		case <-c.Done():
			return nil, c.Err()
		}
	}
	send := func(fr *ownsandv1.DataFrame) error {
		f.sends.Add(1)
		defer f.sends.Add(-1)
		if fr.GetSupportedFrameKinds() != nil {
			close(f.writerBlocked)
			select {
			case <-f.release:
			case <-c.Done():
				return c.Err()
			}
		}
		f.captureOnce.Do(func() { close(f.captureReached) })
		// A full capture channel must not hold the writer past teardown.
		select {
		case f.sent <- fr:
			return nil
		case <-c.Done():
			return c.Err()
		}
	}
	f.finished = f.done.finished
	go func() { f.done.publish(c.Run(recv, send)) }()
	t.Cleanup(func() {
		c.Close(errors.New("test done"))
		f.releaseWriter()
		select {
		case <-f.finished:
		case <-time.After(stepShutdownTimeout):
			t.Error("keepalive Run did not finish after close")
		}
		deadline := time.Now().Add(stepShutdownTimeout)
		for f.sends.Load() != 0 {
			if time.Now().After(deadline) {
				t.Error("keepalive writer did not finish after close")
				break
			}
			time.Sleep(time.Millisecond)
		}
	})
	return f
}

// releaseWriter lets the blocked writer continue. It is safe to call twice.
func (f *fullQueueFixture) releaseWriter() {
	f.releaseOnce.Do(func() { close(f.release) })
}

func TestKeepaliveEchoWhileOutboundQueueIsFull(t *testing.T) {
	fx := newFullQueueFixture(t, outboundQueue+3)
	ctx, c, clk, incoming, sent := fx.ctx, fx.c, fx.clk, fx.incoming, fx.sent
	writerBlocked, done := fx.writerBlocked, fx.done
	awaitSendEntry(t, writerBlocked, done)
	closing := openStream(t, c)
	receiving := openStream(t, c)
	for i := 2; i < outboundQueue; i++ {
		f := datapath.MustNewFrame(closing.ID, closing.SandboxID, &ownsandv1.RelayWindowUpdate{IncrementBytes: int64(i)})
		if err := closing.Send(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	closing.Close(true)
	if got := len(c.out); got != outboundQueue+1 {
		t.Fatalf("queued frame count = %d, want %d with the reserved final", got, outboundQueue+1)
	}

	clk.advance(time.Millisecond)
	for range 4 {
		incoming <- echoRequest()
	}
	incoming <- acceptedFrame(receiving)
	if f, err := receiving.Next(ctx, nil); err != nil || f.GetRequestAccepted() == nil {
		t.Fatalf("Next while the writer was blocked = %v, %v, want request accepted", f, err)
	}
	if got := c.LastReceive(); !got.Equal(clk.Now()) {
		t.Fatalf("LastReceive = %v, want %v", got, clk.Now())
	}

	fx.releaseWriter()
	sc := &stepConn{sent: sent, done: done}
	if f := sc.awaitFrame(t); f.GetSupportedFrameKinds() == nil {
		t.Fatalf("sent %v, want supported frame kinds", f)
	}
	requireEchoReply(t, sc.awaitFrame(t))
	for _, s := range []*Stream{closing, receiving} {
		if f := sc.awaitFrame(t); f.GetRelayStreamOpen() == nil || f.GetStreamId() != s.ID {
			t.Fatalf("sent %v, want open frame for stream %d", f, s.ID)
		}
	}
	for i := 2; i < outboundQueue; i++ {
		f := sc.awaitFrame(t)
		if f.GetStreamId() != closing.ID || f.GetRelayWindowUpdate().GetIncrementBytes() != int64(i) {
			t.Fatalf("sent %v, want window update %d for stream %d", f, i, closing.ID)
		}
	}
	if f := sc.awaitFrame(t); f.GetRelayStreamClose() == nil || f.GetStreamId() != closing.ID {
		t.Fatalf("sent %v, want final frame for stream %d", f, closing.ID)
	}
	sc.expectNoFrame(t, "overlapping echo requests shared one reply")
	c.Close(ErrConnClosed)
	waitRun(t, done, time.Second)
}

func TestKeepaliveEchoRestartsOutboundIdleInterval(t *testing.T) {
	// The bubble makes the writer's progress observable: synctest.Wait returns
	// only when the writer has stored lastSend for the frame it sent and is
	// blocked again, so no store can land after the clock moves.
	synctest.Test(t, func(t *testing.T) {
		sc := runStepConn(t, stepLimits)
		if f := sc.awaitFrame(t); f.GetSupportedFrameKinds() == nil {
			t.Fatalf("sent %v, want supported frame kinds", f)
		}
		synctest.Wait()
		// The setup frame went out at monotonic time zero. The echo below is
		// sent at a later time, so its lastSend value differs from this one.
		setupSend := int64(sc.clk.Elapsed())
		if got := sc.c.lastSend.Load(); got != setupSend {
			t.Fatalf("lastSend after the setup send = %d, want %d", got, setupSend)
		}

		sc.clk.advance(stepLimits.Keepalive * 3 / 4)
		sc.deliver(t, echoRequest())
		requireEchoReply(t, sc.awaitFrame(t))
		echoSend := int64(sc.clk.Elapsed())
		if echoSend == setupSend {
			t.Fatal("the echo send time equals the setup send time")
		}
		// Observe the echo's own store before the quiet interval starts.
		awaitStepValue(t, "lastSend", &sc.c.lastSend, echoSend)
		synctest.Wait()

		sc.clk.advance(stepLimits.Keepalive / 2)
		sc.expectNoFrame(t, "the echo restarted the outbound idle interval")
		sc.clk.advance(stepLimits.Keepalive / 2)
		requireEchoReply(t, sc.awaitFrame(t))
	})
}

// TestKeepaliveFixtureJoinsRunAfterEarlyFailure covers a test that stops before
// its regular join while the capture channel is full: the cleanup must still
// release the writer and join Run. The subtest returns only after the writer
// has passed the setup gate and is blocked on the full capture channel with
// the connection still open, so the cleanup exercises that blocked send.
func TestKeepaliveFixtureJoinsRunAfterEarlyFailure(t *testing.T) {
	var joined bool
	// The subtest's cleanup runs when it returns, as for a test that failed
	// early with Run and the writer still running.
	t.Run("early exit", func(t *testing.T) {
		// The bubble makes "blocked" observable: synctest.Wait returns only
		// when every goroutine, including the writer, is durably blocked.
		synctest.Test(t, func(t *testing.T) {
			var fx *fullQueueFixture
			// Cleanups run last in, first out, so this one runs after the
			// fixture's own cleanup. It records the result outside the bubble,
			// because the fixture's channels cannot be read from there.
			t.Cleanup(func() {
				select {
				case <-fx.finished:
					joined = true
				default:
				}
			})
			fx = newFullQueueFixture(t, 1)
			awaitSendEntry(t, fx.writerBlocked, fx.done)
			// Fill the capture channel that nobody reads, so the writer blocks
			// on its first frame after the release.
			fx.sent <- echoRequest()
			fx.releaseWriter()
			// The writer reaches the capture send past the setup gate, and
			// the channel is already full, so that send cannot complete.
			awaitSendEntry(t, fx.captureReached, fx.done)
			synctest.Wait()
			if got := len(fx.sent); got != cap(fx.sent) {
				t.Fatalf("capture channel holds %d frames, want it full at %d", got, cap(fx.sent))
			}
			if got := fx.sends.Load(); got != 1 {
				t.Fatalf("in-flight sends = %d, want the writer blocked in one send", got)
			}
			if err := fx.c.Err(); err != nil {
				t.Fatalf("connection closed with %v, want it open while the writer is blocked", err)
			}
			select {
			case <-fx.finished:
				t.Fatal("Run finished while the writer was blocked on the capture channel")
			default:
			}
		})
	})
	if !joined {
		t.Fatal("Run was still running after the fixture cleanup")
	}
}
