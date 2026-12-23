// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// RelayStream is one relay stream that the fake agent serves.
type RelayStream struct {
	ID        uint64
	GrantID   string
	SandboxID string
	relay     *FakeRelay
}

// Send sends a payload on the stream.
func (s *RelayStream) Send(payload proto.Message) {
	s.relay.SendFrame(datapath.MustNewFrame(s.ID, s.SandboxID, payload))
}

// FakeRelay is the fake agent's RelayAgentService.Connect connection.
type FakeRelay struct {
	agent *FakeAgent
	// t is the handle that owns the relay: the handle that connectRelay got.
	// A subtest that connects the relay with its own handle owns the cleanup,
	// so a close that does not finish is a failure of that subtest, not of the
	// parent test that built the agent.
	t      testing.TB
	stream *connect.BidiStreamForClient[ownsandv1.ConnectRequest, ownsandv1.ConnectResponse]
	cancel context.CancelFunc
	sendMu sync.Mutex
	window int64
	// OnRequest serves the first request frame of a stream.
	OnRequest func(s *RelayStream, f *ownsandv1.DataFrame)
	// afterReceive is a test seam that read calls once for each received
	// response, after the receive returns and before the pause check and the
	// frame admission. It is nil outside the tests of this package.
	afterReceive func()

	mu         sync.Mutex
	paused     chan struct{}
	frames     []*ownsandv1.DataFrame
	changed    chan struct{}
	closed     chan struct{}
	receiveErr error
	streams    map[uint64]*RelayStream
	received   map[uint64]bool
	// highestStreamID is the highest stream ID that an open frame used on this
	// connection. It outlives the streams, so a retired ID stays retired.
	highestStreamID uint64
}

// ConnectRelay opens the relay connection with a fresh device session
// credential. Options apply to the relay client.
func (a *FakeAgent) ConnectRelay(onRequest func(s *RelayStream, f *ownsandv1.DataFrame), opts ...connect.ClientOption) *FakeRelay {
	a.T.Helper()
	return a.connectRelay(a.T, 8<<20, onRequest, opts...)
}

// ConnectRelayT is ConnectRelay that registers the relay cleanup on t, which a
// subtest passes as its own handle. Read frames with WaitFrameT on the same
// handle.
func (a *FakeAgent) ConnectRelayT(t testing.TB, onRequest func(s *RelayStream, f *ownsandv1.DataFrame), opts ...connect.ClientOption) *FakeRelay {
	t.Helper()
	return a.connectRelay(t, 8<<20, onRequest, opts...)
}

// ConnectRelayWithWindow sets the initial credit that the fake agent grants
// per stream. With zero credit, the test controls when to send window updates.
func (a *FakeAgent) ConnectRelayWithWindow(window int64, onRequest func(s *RelayStream, f *ownsandv1.DataFrame)) *FakeRelay {
	a.T.Helper()
	return a.connectRelay(a.T, window, onRequest)
}

func (a *FakeAgent) connectRelay(t testing.TB, window int64, onRequest func(s *RelayStream, f *ownsandv1.DataFrame), opts ...connect.ClientOption) *FakeRelay {
	t.Helper()
	// The authentication reports on t: a failure ends the subtest that
	// connects the relay, and not the parent test that owns the environment.
	cred := a.Env.SessionCredentialT(t, a.Device)
	ctx, cancel := context.WithCancel(context.Background())
	r := &FakeRelay{agent: a, t: t, cancel: cancel, window: window, OnRequest: onRequest, changed: make(chan struct{}), closed: make(chan struct{}),
		streams: map[uint64]*RelayStream{}, received: map[uint64]bool{}}
	opts = append(opts, connect.WithInterceptors(bearer{token: cred}))
	r.stream = ownsandv1connect.NewRelayAgentServiceClient(a.Env.Server.Client(), a.Env.Server.URL, opts...).Connect(ctx)
	r.SendFrame(datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{}))
	go r.read(r.stream.Receive)
	t.Cleanup(r.Close)
	return r
}

// SetOnRequest replaces the request hook while the connection runs.
func (r *FakeRelay) SetOnRequest(fn func(s *RelayStream, f *ownsandv1.DataFrame)) {
	r.mu.Lock()
	r.OnRequest = fn
	r.mu.Unlock()
}

// SendFrame sends one frame.
func (r *FakeRelay) SendFrame(f *ownsandv1.DataFrame) {
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	_ = r.stream.Send(&ownsandv1.ConnectRequest{Frame: f})
}

// Close closes the connection.
func (r *FakeRelay) Close() {
	r.ResumeReads()
	closeStreamOrdered(r.t, "the fake relay connection", r.cancel, func() {
		r.sendMu.Lock()
		_ = r.stream.CloseRequest()
		r.sendMu.Unlock()
	}, r.closed, func() { _ = r.stream.CloseResponse() })
}

// Closed is closed when the connection ends.
func (r *FakeRelay) Closed() <-chan struct{} { return r.closed }

// PauseReads stops the fake agent from starting new reads or recording the
// result of a read already in progress.
//
// A receive that already returned its frame before PauseReads took r.mu is
// the only read that PauseReads cannot stop: that frame is already out of the
// connection, so the fake agent has read it. The pause check and the frame
// admission share one critical section, so PauseReads is atomic with the
// admission. A frame that the fake agent receives, or whose admission starts,
// after PauseReads returns stays unrecorded: it is not in Frames, does not
// wake a WaitFrame waiter, and does not reach OnRequest, until ResumeReads
// lets the read loop admit it. ResumeReads then delivers the buffered frame
// once, before the loop reads the next frame, so frames keep their order.
//
// The control plane's writer then blocks once the HTTP/2 flow control window
// of the stream is full. Sending is not affected. ResumeReads undoes it.
func (r *FakeRelay) PauseReads() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.paused == nil {
		r.paused = make(chan struct{})
	}
}

// ResumeReads lets the fake agent read its connection again.
func (r *FakeRelay) ResumeReads() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.paused != nil {
		close(r.paused)
		r.paused = nil
	}
}

// waitResumed blocks while reads are paused.
func (r *FakeRelay) waitResumed() {
	r.mu.Lock()
	gate := r.paused
	r.mu.Unlock()
	if gate != nil {
		<-gate
	}
}

// admit records a received frame like observe when reads are not paused. When
// they are paused, it records nothing and returns the gate that ResumeReads
// closes, so the caller waits on it and calls admit again. The pause check and
// the recording share one hold of r.mu, so a PauseReads call cannot take effect
// between them.
func (r *FakeRelay) admit(f *ownsandv1.DataFrame) (gate <-chan struct{}, s *RelayStream, opened, first bool, ch chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.paused != nil {
		return r.paused, nil, false, false, nil
	}
	s, opened, first, ch = r.observeLocked(f)
	return nil, s, opened, first, ch
}

// observe records one received frame and updates the per-stream bookkeeping.
// It does not check the pause gate; read goes through admit.
func (r *FakeRelay) observe(f *ownsandv1.DataFrame) (s *RelayStream, opened, first bool, ch chan struct{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.observeLocked(f)
}

// observeLocked records one received frame and updates the per-stream
// bookkeeping. The caller holds r.mu. It returns the stream that the frame belongs to (nil when it is unknown or
// retired), whether the frame opened the stream, whether it is the first
// request frame of an active stream, and the channel that the caller closes to
// wake the waiters of WaitFrame.
//
// A RelayStreamClose or error frame ends the stream, like the real agent,
// which removes a stream when it finishes it. The fake then drops the stream
// and its first-request bookkeeping, so a request frame that arrives later
// does not reach OnRequest. The frame itself stays in the history.
//
// An open frame whose ID is not above highestStreamID also only stays in the
// history: the control plane never reuses a stream ID on a connection, and the
// real agent drops such a frame.
func (r *FakeRelay) observeLocked(f *ownsandv1.DataFrame) (s *RelayStream, opened, first bool, ch chan struct{}) {
	r.frames = append(r.frames, f)
	ch = r.changed
	r.changed = make(chan struct{})
	id := f.GetStreamId()
	s = r.streams[id]
	switch {
	case f.GetRelayStreamOpen() != nil:
		if id <= r.highestStreamID {
			break
		}
		r.highestStreamID = id
		s = &RelayStream{ID: id, GrantID: f.GetRelayStreamOpen().GetGrantId(), SandboxID: f.GetSandboxId(), relay: r}
		r.streams[id] = s
		opened = true
	case f.GetRelayStreamClose() != nil || f.GetError() != nil:
		delete(r.streams, id)
		delete(r.received, id)
		s = nil
	case s != nil && datapath.IsRequestKind(f.GetKind()) && !r.received[id]:
		r.received[id] = true
		first = true
	}
	return s, opened, first, ch
}

func (r *FakeRelay) read(receive func() (*ownsandv1.ConnectResponse, error)) {
	defer close(r.closed)
	for {
		r.waitResumed()
		resp, err := receive()
		if err != nil {
			r.mu.Lock()
			r.receiveErr = err
			r.mu.Unlock()
			return
		}
		if r.afterReceive != nil {
			r.afterReceive()
		}
		f := resp.GetFrame()
		var (
			s             *RelayStream
			opened, first bool
			ch            chan struct{}
		)
		for {
			var gate <-chan struct{}
			gate, s, opened, first, ch = r.admit(f)
			if gate == nil {
				break
			}
			<-gate
		}
		close(ch)
		switch {
		case opened && r.window > 0:
			r.SendFrame(datapath.MustNewFrame(s.ID, s.SandboxID, &ownsandv1.RelayWindowUpdate{IncrementBytes: r.window}))
		case first:
			r.mu.Lock()
			hook := r.OnRequest
			r.mu.Unlock()
			if hook != nil {
				go hook(s, f)
			}
		}
	}
}

// Frames returns the frames received so far.
func (r *FakeRelay) Frames() []*ownsandv1.DataFrame {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*ownsandv1.DataFrame(nil), r.frames...)
}

// WaitFrame waits up to 10 seconds for a matching frame and reports a failure
// on the test handle that NewFakeAgent stored. Only call it from the test that
// owns that handle: a subtest must call WaitFrameT with its own handle, because
// FailNow on the parent from a child goroutine aborts the parent test and
// skips the remaining subtests.
func (r *FakeRelay) WaitFrame(what string, match func(*ownsandv1.DataFrame) bool) *ownsandv1.DataFrame {
	t := r.agent.T
	t.Helper()
	return r.WaitFrameT(t, what, match)
}

// WaitFrameT waits up to 10 seconds for a matching frame and reports a missing
// frame on t, so the failure belongs to the subtest that waits. If the relay
// closes, it checks the remaining frame history before reporting the receive
// error.
func (r *FakeRelay) WaitFrameT(t testing.TB, what string, match func(*ownsandv1.DataFrame) bool) *ownsandv1.DataFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	frame, err := r.waitFrame(ctx, what, match)
	if err != nil {
		t.Fatal(err)
	}
	return frame
}

func (r *FakeRelay) waitFrame(ctx context.Context, what string, match func(*ownsandv1.DataFrame) bool) (*ownsandv1.DataFrame, error) {
	seen := 0
	for {
		r.mu.Lock()
		frames := r.frames[seen:]
		ch := r.changed
		receiveErr := r.receiveErr
		r.mu.Unlock()
		for _, f := range frames {
			seen++
			if match(f) {
				return f, nil
			}
		}
		if receiveErr != nil {
			return nil, fmt.Errorf("relay closed while waiting for frame %s: %w", what, receiveErr)
		}
		select {
		case <-ch:
		case <-r.closed:
			// Read the final frame history and receive error together.
		case <-ctx.Done():
			return nil, fmt.Errorf("timed out waiting for relay frame %s", what)
		}
	}
}
