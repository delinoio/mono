// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// newObserveRelay returns a FakeRelay that only has the bookkeeping state, so
// tests drive observe without a Connect stream.
func newObserveRelay() *FakeRelay {
	return &FakeRelay{
		changed:  make(chan struct{}),
		closed:   make(chan struct{}),
		streams:  map[uint64]*RelayStream{},
		received: map[uint64]bool{},
	}
}

func TestFakeRelayWaitFrameFindsFinalFrameAfterClosure(t *testing.T) {
	t.Parallel()

	r := newObserveRelay()
	feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "grant"})
	want := datapath.MustNewFrame(1, "sandbox", &ownsandv1.RelayStreamClose{})
	cause := errors.New("receive failed")
	ready := make(chan struct{})
	sent := false
	go r.read(func() (*ownsandv1.ConnectResponse, error) {
		if sent {
			return nil, cause
		}
		<-ready
		sent = true
		return &ownsandv1.ConnectResponse{Frame: want}, nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	match := func(f *ownsandv1.DataFrame) bool { return f.GetRelayStreamClose() != nil }
	frame, err := r.waitFrame(ctx, "stream close", func(f *ownsandv1.DataFrame) bool {
		if f.GetRelayStreamOpen() != nil {
			close(ready)
			select {
			case <-r.Closed():
			case <-ctx.Done():
			}
		}
		return match(f)
	})
	if err != nil || frame != want {
		t.Fatalf("wait racing with closure returned %v, %v, want stream close", frame, err)
	}
	buffered, err := r.waitFrame(ctx, "buffered stream close", match)
	if err != nil || buffered != frame {
		t.Fatalf("wait after closure returned %v, %v, want the buffered frame", buffered, err)
	}
}

func TestFakeRelayWaitFrameReportsReceiveError(t *testing.T) {
	t.Parallel()

	r := newObserveRelay()
	feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "grant"})
	cause := errors.New("receive failed")
	ready := make(chan struct{})
	go r.read(func() (*ownsandv1.ConnectResponse, error) {
		<-ready
		return nil, cause
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	frame, err := r.waitFrame(ctx, "stream close", func(f *ownsandv1.DataFrame) bool {
		close(ready)
		return f.GetRelayStreamClose() != nil
	})
	if frame != nil || !errors.Is(err, cause) {
		t.Fatalf("wait for a missing frame returned %v, %v, want receive error %v", frame, err, cause)
	}
}

// recordingTB is a testing.TB that records a failure instead of failing a real
// test. Fatal ends the calling goroutine like testing.T.FailNow does, so a test
// runs the code under test in its own goroutine and waits for it to end.
type recordingTB struct {
	testing.TB
	mu       sync.Mutex
	messages []string
}

func (b *recordingTB) Helper() {}

func (b *recordingTB) Fatal(args ...any) {
	b.mu.Lock()
	b.messages = append(b.messages, fmt.Sprint(args...))
	b.mu.Unlock()
	runtime.Goexit()
}

func (b *recordingTB) Fatalf(format string, args ...any) {
	b.Fatal(fmt.Sprintf(format, args...))
}

func (b *recordingTB) failures() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.messages...)
}

// runOwned runs fn on a goroutine, like a test body, and waits until it ends.
func runOwned(fn func()) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	<-done
}

func TestFakeRelayWaitFrameTReportsOnTheOwningSubtest(t *testing.T) {
	t.Parallel()

	r := newObserveRelay()
	parent, child := &recordingTB{}, &recordingTB{}
	r.agent = &FakeAgent{T: parent}
	cause := errors.New("receive failed")
	r.mu.Lock()
	r.receiveErr = cause
	r.mu.Unlock()
	close(r.closed)
	never := func(*ownsandv1.DataFrame) bool { return false }

	var got *ownsandv1.DataFrame
	runOwned(func() { got = r.WaitFrameT(child, "never", never) })
	if got != nil || len(child.failures()) != 1 {
		t.Fatalf("WaitFrameT returned %v and recorded %v on the child, want one failure and no frame", got, child.failures())
	}
	if failures := parent.failures(); len(failures) != 0 {
		t.Fatalf("a missing frame in the child failed the parent: %v", failures)
	}

	// WaitFrame keeps reporting on the handle of the agent for parent-level calls.
	runOwned(func() { r.WaitFrame("never", never) })
	if len(parent.failures()) != 1 {
		t.Fatalf("WaitFrame recorded %v on the parent, want one failure", parent.failures())
	}
	if len(child.failures()) != 1 {
		t.Fatalf("WaitFrame also failed the child: %v", child.failures())
	}
}

func TestFakeRelayWaitFrameTFindsFrameHistoryAfterClosure(t *testing.T) {
	t.Parallel()

	r := newObserveRelay()
	feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "grant"})
	want := datapath.MustNewFrame(1, "sandbox", &ownsandv1.RelayStreamClose{})
	r.mu.Lock()
	r.frames = append(r.frames, want)
	r.receiveErr = errors.New("receive failed")
	r.mu.Unlock()
	close(r.closed)

	child := &recordingTB{}
	var got *ownsandv1.DataFrame
	runOwned(func() {
		got = r.WaitFrameT(child, "stream close", func(f *ownsandv1.DataFrame) bool { return f.GetRelayStreamClose() != nil })
	})
	if got != want || len(child.failures()) != 0 {
		t.Fatalf("WaitFrameT after closure returned %v with failures %v, want the buffered frame", got, child.failures())
	}
}

// feed passes one frame through observe, like read does, and reports whether
// the frame would dispatch OnRequest.
func feed(r *FakeRelay, streamID uint64, payload proto.Message) (dispatched bool) {
	f := datapath.MustNewFrame(streamID, "sandbox", payload)
	_, _, first, ch := r.observe(f)
	close(ch)
	return first
}

func hasBookkeeping(r *FakeRelay, id uint64) (stream, received bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, stream = r.streams[id]
	_, received = r.received[id]
	return stream, received
}

func TestObserveDispatchesTheFirstRequestOfAnActiveStreamOnce(t *testing.T) {
	r := newObserveRelay()
	feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "grant"})
	if !feed(r, 1, &ownsandv1.ExecRequest{}) {
		t.Fatal("first request of an active stream was not dispatched")
	}
	if feed(r, 1, &ownsandv1.ExecRequest{}) {
		t.Fatal("second request of the stream was dispatched")
	}
}

func TestObserveRetiresStreamOnTerminalFrame(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal proto.Message
	}{
		{"close", &ownsandv1.RelayStreamClose{}},
		{"error", &ownsandv1.ErrorDetail{Message: "failed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newObserveRelay()
			feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "grant"})
			if stream, _ := hasBookkeeping(r, 1); !stream {
				t.Fatal("stream was not registered on open")
			}
			feed(r, 1, tc.terminal)
			if stream, received := hasBookkeeping(r, 1); stream || received {
				t.Fatalf("after the terminal frame: streams entry = %v, received entry = %v, want neither", stream, received)
			}
			if feed(r, 1, &ownsandv1.ExecRequest{}) {
				t.Fatal("a first request after the terminal frame was dispatched")
			}
			if stream, received := hasBookkeeping(r, 1); stream || received {
				t.Fatalf("request after the terminal frame recreated bookkeeping: streams = %v, received = %v", stream, received)
			}
			if got := len(r.Frames()); got != 3 {
				t.Fatalf("history has %d frames, want 3 including the terminal frame", got)
			}
			if !proto.Equal(r.Frames()[1], datapath.MustNewFrame(1, "sandbox", tc.terminal)) {
				t.Fatal("history does not hold the terminal frame at its position")
			}
		})
	}
}

func TestObserveRetiresStreamAfterItsFirstRequest(t *testing.T) {
	r := newObserveRelay()
	feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "grant"})
	if !feed(r, 1, &ownsandv1.ExecRequest{}) {
		t.Fatal("first request was not dispatched")
	}
	if _, received := hasBookkeeping(r, 1); !received {
		t.Fatal("first request was not recorded")
	}
	feed(r, 1, &ownsandv1.RelayStreamClose{})
	if stream, received := hasBookkeeping(r, 1); stream || received {
		t.Fatalf("after close: streams = %v, received = %v, want neither", stream, received)
	}
}

func TestObserveTerminalFrameLeavesOtherStreamsActive(t *testing.T) {
	r := newObserveRelay()
	feed(r, 1, &ownsandv1.RelayStreamOpen{GrantId: "one"})
	feed(r, 2, &ownsandv1.RelayStreamOpen{GrantId: "two"})
	feed(r, 1, &ownsandv1.RelayStreamClose{})
	if feed(r, 1, &ownsandv1.ExecRequest{}) {
		t.Fatal("request on the closed stream was dispatched")
	}
	if !feed(r, 2, &ownsandv1.ExecRequest{}) {
		t.Fatal("request on the other stream was not dispatched")
	}
	if feed(r, 2, &ownsandv1.ExecRequest{}) {
		t.Fatal("other stream dispatched its first request twice")
	}
	if stream, _ := hasBookkeeping(r, 2); !stream {
		t.Fatal("closing stream 1 retired stream 2")
	}
}

// startPausedRelay starts an in-memory FakeRelay whose reader pauses on its
// first receive, before the frame is admitted, and returns once the pause is in
// effect. The reader then holds the open and request frames back at the
// admission gate. Cleanup closes the receive side, resumes the reads and waits
// for the reader to exit, so a test that returns before ResumeReads does not
// leak the reader.
func startPausedRelay(t *testing.T) (r *FakeRelay, open, request *ownsandv1.DataFrame, requests chan *ownsandv1.DataFrame) {
	t.Helper()

	r = newObserveRelay()
	open = datapath.MustNewFrame(1, "sandbox", &ownsandv1.RelayStreamOpen{GrantId: "grant"})
	request = datapath.MustNewFrame(1, "sandbox", &ownsandv1.ExecRequest{})
	queue := []*ownsandv1.DataFrame{open, request}
	end := make(chan struct{})
	t.Cleanup(func() {
		close(end)
		// The reader waits at the admission gate while reads are paused and
		// cannot see end until it passes the gate.
		r.ResumeReads()
		select {
		case <-r.Closed():
		case <-time.After(10 * time.Second):
			t.Error("the fake relay reader did not exit after cleanup")
		}
	})
	requests = make(chan *ownsandv1.DataFrame, 4)
	r.OnRequest = func(_ *RelayStream, f *ownsandv1.DataFrame) { requests <- f }

	// The hook pauses on the first receive only: the frame was already read
	// from the connection but is not admitted yet.
	var once sync.Once
	paused := make(chan struct{})
	r.afterReceive = func() {
		once.Do(func() {
			r.PauseReads()
			close(paused)
		})
	}
	go r.read(func() (*ownsandv1.ConnectResponse, error) {
		if len(queue) == 0 {
			<-end
			return nil, errors.New("receive stopped")
		}
		f := queue[0]
		queue = queue[1:]
		return &ownsandv1.ConnectResponse{Frame: f}, nil
	})
	<-paused
	return r, open, request, requests
}

// TestFakeRelayPauseReadsReleasesTheReaderOnEarlyExit checks that the fixture
// cleanup releases a reader that is still paused at the admission gate. The
// subtest returns before ResumeReads, and its reader must already be closed
// when the subtest ends.
func TestFakeRelayPauseReadsReleasesTheReaderOnEarlyExit(t *testing.T) {
	t.Parallel()

	var r *FakeRelay
	t.Run("exits while paused", func(t *testing.T) {
		r, _, _, _ = startPausedRelay(t)
	})
	select {
	case <-r.Closed():
	default:
		t.Fatal("the fake relay reader was still running after the early exit")
	}
}

// TestFakeRelayPauseReadsHoldsBackAFrameReceivedBeforeTheAdmission pauses the
// relay in the window between a receive and the admission of its frame. The
// frame must stay unrecorded, wake no WaitFrame waiter and not reach OnRequest
// until ResumeReads, which then delivers the buffered frames once and in order.
func TestFakeRelayPauseReadsHoldsBackAFrameReceivedBeforeTheAdmission(t *testing.T) {
	t.Parallel()

	r, open, request, requests := startPausedRelay(t)

	// A waiter that starts while the relay is paused must not wake for the
	// frames that the paused loop holds back.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if got, err := r.waitFrame(ctx, "any frame", func(*ownsandv1.DataFrame) bool { return true }); got != nil || err == nil {
		t.Fatalf("WaitFrame returned %v, %v while reads are paused, want a timeout", got, err)
	}
	if frames := r.Frames(); len(frames) != 0 {
		t.Fatalf("history has %d frames while reads are paused, want none", len(frames))
	}
	select {
	case f := <-requests:
		t.Fatalf("OnRequest ran for %v while reads are paused", f)
	default:
	}

	// A waiter that is already blocked wakes up only after the resume.
	woken := make(chan *ownsandv1.DataFrame, 1)
	go func() {
		wctx, wcancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer wcancel()
		f, _ := r.waitFrame(wctx, "request", func(f *ownsandv1.DataFrame) bool { return datapath.IsRequestKind(f.GetKind()) })
		woken <- f
	}()
	select {
	case f := <-woken:
		t.Fatalf("a blocked WaitFrame woke with %v while reads are paused", f)
	case <-time.After(50 * time.Millisecond):
	}

	r.ResumeReads()
	select {
	case f := <-woken:
		if f != request {
			t.Fatalf("WaitFrame woke with %v, want the request frame", f)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("WaitFrame did not wake after ResumeReads")
	}
	select {
	case f := <-requests:
		if f != request {
			t.Fatalf("OnRequest received %v, want the request frame", f)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("OnRequest did not run after ResumeReads")
	}
	if frames := r.Frames(); len(frames) != 2 || frames[0] != open || frames[1] != request {
		t.Fatalf("history after resume is %v, want the open and request frames once, in order", frames)
	}
	select {
	case f := <-requests:
		t.Fatalf("OnRequest ran a second time for %v", f)
	case <-time.After(50 * time.Millisecond):
	}
}
