// SPDX-License-Identifier: FSL-1.1-ALv2

package relay

import (
	"errors"
	"testing"
	"testing/synctest"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestSendWriteRequestTerminalBeforeCredit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := NewConn(t.Context(), "device", 1, testLimits)
		s := openStream(t, c)
		<-c.out
		<-c.slots

		done := make(chan error, 1)
		completed := 0
		write := datapath.MustNewFrame(0, "", &ownsandv1.WriteFileRequest{Data: []byte("chunk")})
		go func() { done <- s.SendWriteRequest(t.Context(), write, nil, func() { completed++ }) }()
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("send returned %v before receiving credit or a terminal frame", err)
		default:
		}

		terminal := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.SessionEnd{})
		if err := c.dispatch(terminal); err != nil {
			t.Fatal(err)
		}
		// No credit has been granted yet: the terminal frame alone must
		// release the blocked write, so a send that missed the cancellation
		// wake cannot be rescued by a later credit.
		synctest.Wait()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("send failed before the handler could read the terminal frame: %v", err)
			}
		default:
			t.Fatal("send still pending after the terminal frame")
		}
		if completed != 1 {
			t.Fatalf("completions = %d, want 1 for the rejected write", completed)
		}
		select {
		case f := <-c.out:
			t.Fatalf("the relay queued %s after the terminal frame", f.frame.GetKind())
		default:
		}
		credit := datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.RelayWindowUpdate{IncrementBytes: 8 << 20})
		if err := c.dispatch(credit); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if completed != 1 {
			t.Fatalf("completions = %d after late credit, want 1", completed)
		}
		select {
		case f := <-c.out:
			t.Fatalf("the relay queued %s after the late credit", f.frame.GetKind())
		default:
		}
		f, err := s.Next(t.Context(), nil)
		if err != nil || f != terminal {
			t.Fatalf("Next = %v, %v, want the queued terminal frame", f, err)
		}
	})
}

func TestRelayWriteRequestCompletesOnDiscardAndZeroByteSend(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := NewConn(t.Context(), "device", 1, testLimits)
		c.SetWireWriteMeter(func(send func() error, _ func([]WireWrite)) error { return send() })
		first := openStream(t, c)
		second := openStream(t, c)
		for _, s := range []*Stream{first, second} {
			if err := s.send.Add(datapath.MinWindowSize); err != nil {
				t.Fatal(err)
			}
		}
		inFlight := datapath.MustNewFrame(0, "", &ownsandv1.WriteFileRequest{Data: []byte("in flight")})
		queued := datapath.MustNewFrame(0, "", &ownsandv1.WriteFileRequest{Data: []byte("queued")})
		started := make(chan struct{})
		release := make(chan struct{})
		released := false
		defer func() {
			if !released {
				close(release)
			}
		}()
		done := runConn(c, blockingRecv(c), func(f *ownsandv1.DataFrame) error {
			if f == inFlight {
				close(started)
				<-release
				return errors.New("write failed without bytes")
			}
			if f == queued {
				t.Error("transport received a discarded frame")
			}
			return nil
		})
		// Let Run queue and send its SupportedFrameKinds frame first, so it
		// cannot sit in the queue behind the in-flight write and the queue
		// counts below are deterministic.
		synctest.Wait()
		if n := len(c.out); n != 0 {
			t.Fatalf("queued frames = %d before the first write, want 0", n)
		}
		completed := make(chan *ownsandv1.DataFrame, 2)
		record := func(writes []WireWrite) { t.Errorf("recorded writes from a zero-byte frame: %v", writes) }
		if err := first.SendWriteRequest(t.Context(), inFlight, record, func() { completed <- inFlight }); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case <-started:
		default:
			t.Fatal("the send did not reach the writer")
		}
		if err := second.SendWriteRequest(t.Context(), queued, record, func() { completed <- queued }); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		// The second write must be admitted to the queue behind the blocked
		// in-flight write and must not complete before the connection closes,
		// or the Close below would not exercise the discard path.
		if n := len(c.out); n != 1 {
			t.Fatalf("queued frames = %d after the second write, want 1", n)
		}
		if n := len(c.slots); n != 1 {
			t.Fatalf("queue tokens held = %d after the second write, want 1", n)
		}
		if n := len(completed); n != 0 {
			t.Fatalf("%d writes completed before the connection closed, want 0", n)
		}
		c.Close(ErrConnClosed)
		synctest.Wait()
		select {
		case f := <-completed:
			if f != queued {
				t.Fatalf("completed %q while the writer was blocked, want queued write", f.GetFileWriteChunk().GetData())
			}
		default:
			t.Fatal("closing the connection did not complete the queued write")
		}
		close(release)
		released = true
		<-done.result
		synctest.Wait()
		select {
		case f := <-completed:
			if f != inFlight {
				t.Fatalf("completed %q after the writer ended, want in-flight write", f.GetFileWriteChunk().GetData())
			}
		default:
			t.Fatal("the zero-byte send did not complete")
		}
		if len(completed) != 0 {
			t.Fatal("a frame completed more than once")
		}
	})
}
