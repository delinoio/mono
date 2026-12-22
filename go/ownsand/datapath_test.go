// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/pion/webrtc/v4"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

const (
	relayTransport = ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_RELAY
	p2pTransport   = ownsandv1.DataPathTransport_DATA_PATH_TRANSPORT_PEER_TO_PEER
)

// execResult carries the outcome of an Exec started in the background.
type execResult struct {
	res *ExecResult
	rec *recorder
	err error
	at  time.Time
}

// startExec runs one Exec in the background.
func startExec(ctx context.Context, s *Sandbox) <-chan execResult {
	out := make(chan execResult, 1)
	go func() {
		r := &recorder{}
		res, err := s.Exec(ctx, ExecParams{Command: []string{"run"}, OnEvent: r.on})
		out <- execResult{res: res, rec: r, err: err, at: time.Now()}
	}()
	return out
}

func waitExec(t *testing.T, ch <-chan execResult) execResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(20 * time.Second):
		t.Fatal("exec did not return")
		return execResult{}
	}
}

// waitGate waits until a request reached a closed gate of kind.
func waitGate(t *testing.T, cp *fakeCP, kind string) {
	t.Helper()
	select {
	case got := <-cp.gateHits:
		if got != kind {
			t.Fatalf("request reached the %q gate, want %q", got, kind)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no request reached the %q gate", kind)
	}
}

type setupWaitContext struct {
	context.Context
	observeSlot func()
}

func (ctx setupWaitContext) Done() <-chan struct{} {
	ctx.observeSlot()
	return ctx.Context.Done()
}

func startSetupWaiter(ctx context.Context, s *Sandbox) (<-chan execResult, <-chan bool) {
	occupied := make(chan bool, 1)
	// Exec first calls Done in acquireOpen after checking Err and before
	// trying to take the slot. Record whether the opener still holds it.
	ctx = setupWaitContext{Context: ctx, observeSlot: sync.OnceFunc(func() {
		occupied <- len(s.dp.openSlot) == cap(s.dp.openSlot)
	})}
	return startExec(ctx, s), occupied
}

func waitForSetupWaiter(t *testing.T, name string, occupied <-chan bool) {
	t.Helper()
	select {
	case busy := <-occupied:
		if !busy {
			t.Fatalf("waiter %s reached a free setup slot", name)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("waiter %s did not reach the setup slot", name)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func answererClosed(cp *fakeCP, i int) bool {
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if i >= len(cp.answerers) {
		return false
	}
	switch cp.answerers[i].ConnectionState() {
	case webrtc.PeerConnectionStateClosed, webrtc.PeerConnectionStateDisconnected, webrtc.PeerConnectionStateFailed:
		return true
	}
	return false
}

func (s *Sandbox) installedSession() *p2pSession {
	s.dp.mu.Lock()
	defer s.dp.mu.Unlock()
	return s.dp.sess
}

func TestCloseDuringSetupReleasesTheSetup(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	cp.iceGate = make(chan struct{})
	cp.gateHits = make(chan string, 4)
	s := cp.handle(t, cp.client(t, TransportAuto))

	ch := startExec(context.Background(), s)
	waitGate(t, cp, "ice")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	r := waitExec(t, ch)
	requireHandleClosed(t, r.err)
	waitFor(t, "the held request to end", func() bool { return cp.gateCanceledCount() == 1 })
	close(cp.iceGate)
	if s.installedSession() != nil {
		t.Fatal("a session was installed on a closed handle")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	// A closed handle rejects a later peer-to-peer operation before it calls
	// the control plane.
	before := cp.iceCallCount()
	_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
	requireHandleClosed(t, err)
	if cp.iceCallCount() != before || cp.openSessionCount() != 0 {
		t.Fatal("a closed handle called the control plane")
	}
}

func TestCloseDuringFailedSetupPreventsFallback(t *testing.T) {
	t.Parallel()
	for _, cc := range closeCases {
		t.Run(cc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.iceGate = make(chan struct{})
			cp.gateErr = connect.NewError(connect.CodeUnavailable, errors.New("ICE setup failed"))
			c := cp.client(t, TransportAuto)
			logs := captureLogs(c)
			s := cp.handle(t, c)
			transport := s.Transport()
			var setupReturned, closed atomic.Bool
			c.p2p.setupDone = func(*p2pSession, error) { setupReturned.Store(true) }
			ctx := &recvTestContext{Context: t.Context(), beforeErr: func() {
				// The failing route checks the caller after the initial
				// closed-state check and before it selects the relay.
				if setupReturned.Load() && closed.CompareAndSwap(false, true) {
					cc.close(t, s)
				}
			}}
			res, err := s.Exec(ctx, ExecParams{Command: []string{"run"}})
			requireHandleClosed(t, err)
			if res != nil || !closed.Load() || cp.iceCallCount() != 1 {
				t.Fatalf("exec result = %+v, closed = %v, GetIceServers calls = %d", res, closed.Load(), cp.iceCallCount())
			}
			if s.usesRelay() || s.Transport() != transport {
				t.Fatalf("transport = %v after close during setup, want %v", s.Transport(), transport)
			}
			if len(cp.authRequests()) != 0 || strings.Contains(logs.String(), "falls back to the relay") {
				t.Fatal("failed setup fell back to relay after the handle closed")
			}
		})
	}
}

// setupResult is the result that the setupDone hook reports.
type setupResult struct {
	sess *p2pSession
	err  error
}

// liveSetupError returns why a setup result is not a live session, or nil
// when the setup returned a live session and no error.
func liveSetupError(sess *p2pSession, err error) error {
	if err != nil {
		return fmt.Errorf("peer setup failed: %w", err)
	}
	if sess == nil || sess.isDone() {
		return errors.New("peer setup returned no live session")
	}
	return nil
}

// requireLiveSetup fails the test unless a setup returned a live session and
// no error. It must run on the test goroutine.
func requireLiveSetup(t *testing.T, sess *p2pSession, err error) {
	t.Helper()
	if precondition := liveSetupError(sess, err); precondition != nil {
		t.Fatalf("%v before the shutdown event", precondition)
	}
}

// onceSetupDone makes a setupDone hook run only for the first setup.
func onceSetupDone(f func(*p2pSession, error)) func(*p2pSession, error) {
	var once sync.Once
	return func(sess *p2pSession, err error) {
		once.Do(func() { f(sess, err) })
	}
}

// TestSetupDoneRejectsLateFirstOpen checks that the live-session precondition
// of the pre-install shutdown tests rejects a first setup that times out after
// signaling, even though the fake counts one OpenSession call.
func TestSetupDoneRejectsLateFirstOpen(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	c := cp.client(t, TransportPeerToPeer)
	s := cp.handle(t, c)
	var late atomic.Bool
	c.p2p.now = func() time.Time {
		if late.Load() {
			return time.Now().Add(c.timing.p2pOpenTimeout + time.Second)
		}
		return time.Now()
	}
	c.p2p.gateDataChannelOpen = func(_ context.Context, pc *webrtc.PeerConnection, opened <-chan struct{}) <-chan struct{} {
		t.Cleanup(func() { _ = pc.Close() })
		select {
		case <-opened:
		case <-time.After(10 * time.Second):
			t.Fatal("the loopback data channel did not open")
		}
		late.Store(true)
		released := make(chan struct{})
		close(released)
		return released
	}
	var gotSess *p2pSession
	var gotErr error
	c.p2p.setupDone = onceSetupDone(func(sess *p2pSession, err error) { gotSess, gotErr = sess, err })

	_, err := s.Exec(t.Context(), ExecParams{Command: []string{"run"}})
	var openErr *errP2POpen
	if !errors.As(err, &openErr) || !errors.Is(err, errSetupTimeout) {
		t.Fatalf("Exec error = %v, want peer setup timeout", err)
	}
	if gotSess != nil || !errors.Is(gotErr, errSetupTimeout) {
		t.Fatalf("setupDone got (%v, %v), want (nil, a setup timeout)", gotSess, gotErr)
	}
	if liveSetupError(gotSess, gotErr) == nil {
		t.Fatal("the live-session precondition accepted a timed-out setup")
	}
	if got := cp.openSessionCount(); got != 1 {
		t.Fatalf("OpenSession calls = %d, want 1", got)
	}
}

func TestCloseAfterSetupBeforeInstallClosesTheSession(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	c := cp.client(t, TransportAuto)
	s := cp.handle(t, c)
	c.p2p.setupDone = func(sess *p2pSession, err error) {
		// The setup must have produced a live session before the handle
		// closes. A timed-out setup also opens the session once and tears
		// the peer down, so the RPC count and the peer state cannot prove it.
		// The hook runs on the Exec goroutine, which is the test goroutine.
		requireLiveSetup(t, sess, err)
		_ = s.Close()
	}
	_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
	if !errors.Is(err, errHandleClosed) {
		t.Fatalf("exec: %v", err)
	}
	if s.installedSession() != nil {
		t.Fatal("a session was installed on a closed handle")
	}
	if cp.openSessionCount() != 1 {
		t.Fatalf("%d OpenSession calls, want 1", cp.openSessionCount())
	}
	waitFor(t, "the session peer to see the close", func() bool { return answererClosed(cp, 0) })
}

func TestCallerContextEndsAfterSetupBeforeInstall(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		waiter bool
		err    error
	}{
		{name: "cancel", err: context.Canceled},
		{name: "cancel-with-waiter", waiter: true, err: context.Canceled},
		{name: "deadline", err: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			c := cp.client(t, TransportAuto)
			s := cp.handle(t, c)
			initialTransport := s.Transport()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var ownerCtx context.Context = ctx
			endOwner := cancel
			if tc.err == context.DeadlineExceeded {
				deadline := newManualDeadlineCtx(ctx)
				ownerCtx = deadline
				endOwner = deadline.expire
			}

			setupDone := make(chan setupResult, 1)
			resumeSetup := make(chan struct{})
			releaseSetup := sync.OnceFunc(func() { close(resumeSetup) })
			defer releaseSetup()
			c.p2p.setupDone = onceSetupDone(func(sess *p2pSession, err error) {
				setupDone <- setupResult{sess: sess, err: err}
				<-resumeSetup
			})

			owner := startExec(ownerCtx, s)
			select {
			case setup := <-setupDone:
				// The setup ran on the owner goroutine and is still held at
				// the gate, so check its result here before the caller ends.
				requireLiveSetup(t, setup.sess, setup.err)
			case <-time.After(10 * time.Second):
				t.Fatal("peer setup did not reach the installation gate")
			}
			if got := cp.openSessionCount(); got != 1 {
				t.Fatalf("OpenSession calls at installation gate = %d, want 1", got)
			}

			var next <-chan execResult
			if tc.waiter {
				var occupied <-chan bool
				next, occupied = startSetupWaiter(t.Context(), s)
				waitForSetupWaiter(t, "live caller", occupied)
			}
			endOwner()
			releaseSetup()

			if result := waitExec(t, owner); result.res != nil || result.err != tc.err {
				t.Fatalf("owner returned (%v, %v), want (nil, %v)", result.res, result.err, tc.err)
			}
			if !tc.waiter {
				if s.installedSession() != nil || s.Transport() != initialTransport {
					t.Fatalf("ended setup installed a session or changed transport to %v", s.Transport())
				}
			}
			waitFor(t, "the discarded session peer to see the close", func() bool { return answererClosed(cp, 0) })

			if !tc.waiter {
				next = startExec(t.Context(), s)
			}
			live := waitExec(t, next)
			if live.err != nil {
				t.Fatal(live.err)
			}
			checkLines(t, live.res, live.rec, 3)
			if live.res.Transport != p2pTransport || s.installedSession() == nil {
				t.Fatalf("live caller used %v, want a newly installed peer session", live.res.Transport)
			}
			if ice, open := cp.iceCallCount(), cp.openSessionCount(); ice != 2 || open != 2 {
				t.Fatalf("GetIceServers calls = %d, OpenSession calls = %d, want 2 each", ice, open)
			}
			if got := len(cp.authRequests()); got != 0 {
				t.Fatalf("AuthorizeRelay calls = %d, want 0", got)
			}
		})
	}
}

func TestCloseClosesTheInstalledSession(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	s := cp.handle(t, cp.client(t, TransportAuto))
	res, r := runExec(t, s)
	checkLines(t, res, r, 3)
	if s.installedSession() == nil {
		t.Fatal("no session installed")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s.installedSession() != nil {
		t.Fatal("the session stayed installed after Close")
	}
	waitFor(t, "the session peer to see the close", func() bool { return answererClosed(cp, 0) })
	if err := s.Close(); err != nil {
		t.Fatalf("repeated Close: %v", err)
	}
	// The relay-only transport never opens a session, so a closed handle
	// still serves relay operations.
	rs := cp.handle(t, cp.client(t, TransportRelay))
	_ = rs.Close()
	res, r = runExec(t, rs)
	checkLines(t, res, r, 3)
}

func TestWaitingOperationCancelsWithoutEndingTheSetup(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	cp.iceGate = make(chan struct{})
	cp.gateHits = make(chan string, 4)
	s := cp.handle(t, cp.client(t, TransportAuto))

	a := startExec(t.Context(), s)
	waitGate(t, cp, "ice")
	// Waiter C keeps waiting; waiter B cancels.
	c, cOccupied := startSetupWaiter(t.Context(), s)
	bctx, cancelB := context.WithCancel(t.Context())
	defer cancelB()
	b, bOccupied := startSetupWaiter(bctx, s)
	waitForSetupWaiter(t, "B", bOccupied)
	waitForSetupWaiter(t, "C", cOccupied)
	canceledAt := time.Now()
	cancelB()
	rb := waitExec(t, b)
	if !errors.Is(rb.err, context.Canceled) {
		t.Fatalf("waiter error: %v", rb.err)
	}
	if d := rb.at.Sub(canceledAt); d > time.Second {
		t.Fatalf("waiter returned %v after its cancellation", d)
	}
	select {
	case <-a:
		t.Fatal("the opening operation ended with the waiter")
	case <-c:
		t.Fatal("another waiter ended with the canceled waiter")
	default:
	}
	if cp.gateCanceledCount() != 0 {
		t.Fatal("the waiter's cancellation canceled the setup")
	}
	close(cp.iceGate)
	for name, ch := range map[string]<-chan execResult{"opener": a, "waiter": c} {
		r := waitExec(t, ch)
		if r.err != nil {
			t.Fatalf("%s: %v", name, r.err)
		}
		checkLines(t, r.res, r.rec, 3)
		if r.res.Transport != p2pTransport {
			t.Fatalf("%s transport %v", name, r.res.Transport)
		}
	}
	if cp.iceCallCount() != 1 || cp.openSessionCount() != 1 {
		t.Fatalf("%d GetIceServers and %d OpenSession calls, want one setup", cp.iceCallCount(), cp.openSessionCount())
	}
}

// TestWaiterRunsTheSetupWhenTheOpenerEnds records the chosen behavior: when
// the operation that runs the setup ends first, a waiting operation runs the
// setup itself.
func TestWaiterRunsTheSetupWhenTheOpenerEnds(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	cp.iceGate = make(chan struct{})
	cp.gateHits = make(chan string, 4)
	s := cp.handle(t, cp.client(t, TransportAuto))

	actx, cancelA := context.WithCancel(t.Context())
	defer cancelA()
	a := startExec(actx, s)
	waitGate(t, cp, "ice")
	w, wOccupied := startSetupWaiter(t.Context(), s)
	waitForSetupWaiter(t, "W", wOccupied)
	cancelA()
	if ra := waitExec(t, a); !errors.Is(ra.err, context.Canceled) {
		t.Fatalf("opener error: %v", ra.err)
	}
	waitGate(t, cp, "ice") // the waiter became the opener
	close(cp.iceGate)
	rw := waitExec(t, w)
	if rw.err != nil {
		t.Fatal(rw.err)
	}
	checkLines(t, rw.res, rw.rec, 3)
	if rw.res.Transport != p2pTransport || cp.iceCallCount() != 2 {
		t.Fatalf("transport %v after %d GetIceServers calls", rw.res.Transport, cp.iceCallCount())
	}
}

// neverRepliesSTUN returns a STUN URL on a loopback UDP socket that reads
// requests and never answers them, so ICE gathering waits for the server. The
// channel receives one value when the socket reads its first request, which
// proves that the gathering stage reached the server.
func neverRepliesSTUN(t *testing.T) (string, <-chan struct{}) {
	t.Helper()
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	received := make(chan struct{}, 1)
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := pc.ReadFrom(buf); err != nil {
				return
			}
			select {
			case received <- struct{}{}:
			default:
			}
		}
	}()
	return "stun:" + pc.LocalAddr().String(), received
}

// stalledStage names a stage of the session setup that stalls.
type stalledStage string

const (
	stageGetIceServers stalledStage = "get-ice-servers"
	stageGathering     stalledStage = "gathering"
	stageOpenSession   stalledStage = "open-session"
	stageChannelOpen   stalledStage = "channel-open"
)

// stageCheckpointWait bounds the wait for a stage checkpoint. The checkpoint
// of a healthy setup arrives within milliseconds, so the bound only keeps a
// missing checkpoint from hanging until the package test timeout.
const stageCheckpointWait = 10 * time.Second

// stallProbe observes that a setup entered the stage that a subtest stalls. A
// result that only looks like the expected timeout or fallback cannot pass
// without the checkpoint: an earlier failure or an expired caller context
// produces the same error or route without reaching the stage.
type stallProbe struct {
	stage stalledStage
	// reached receives want when the setup entered the stage.
	reached <-chan string
	want    string
	// onOpen is the data channel open hook of the channel-open stage. It is
	// nil for the other stages.
	onOpen func(context.Context, *webrtc.PeerConnection, <-chan struct{}) <-chan struct{}
}

// stallSetup configures the fake so that the setup stalls in stage. The
// returned probe reports when the setup reaches the stage. A stage that
// observes the client needs probe.attach on the client before the first
// operation.
func stallSetup(t *testing.T, cp *fakeCP, stage stalledStage) *stallProbe {
	t.Helper()
	cp.gateHits = make(chan string, 8)
	probe := &stallProbe{stage: stage}
	switch stage {
	case stageGetIceServers:
		cp.iceGate = make(chan struct{})
		probe.reached, probe.want = cp.gateHits, "ice"
	case stageOpenSession:
		cp.openGate = make(chan struct{})
		probe.reached, probe.want = cp.gateHits, "open"
	case stageGathering:
		url, received := neverRepliesSTUN(t)
		cp.iceServers = []string{url}
		hits := make(chan string, 1)
		go func() {
			// The sink stops with the test, and its receipt channel never
			// closes, so the forwarder ends with the test context.
			select {
			case <-received:
				hits <- "stun"
			case <-t.Context().Done():
			}
		}()
		probe.reached, probe.want = hits, "stun"
	case stageChannelOpen:
		cp.iceFail = true
		hits := make(chan string, 1)
		probe.reached, probe.want = hits, "channel-open"
		// The SDK calls the hook after it applied the answer, right before
		// the final wait for the channel. The hook passes the original open
		// signal through, so the wait itself stays unchanged.
		probe.onOpen = func(_ context.Context, _ *webrtc.PeerConnection, opened <-chan struct{}) <-chan struct{} {
			select {
			case hits <- "channel-open":
			default:
			}
			return opened
		}
	}
	return probe
}

// attach installs the probe's client hook, if its stage needs one.
func (p *stallProbe) attach(c *Client) {
	if p.onOpen != nil {
		c.p2p.gateDataChannelOpen = p.onOpen
	}
}

// observe waits until the setup reached the stalled stage. It reports an error
// that names the stage when the operation returned (out), the caller's
// context ended or the bounded wait expired first. When the operation returned
// before the checkpoint, observe also returns its result with the error. When
// the operation returned at the same moment as the checkpoint, observe returns
// its result without an error.
func (p *stallProbe) observe(ctx context.Context, out <-chan execResult) (*execResult, error) {
	// A checkpoint that arrived before the end of the operation, or before
	// the caller's deadline, counts even when the end is also ready.
	checkpoint := func() bool {
		select {
		case got := <-p.reached:
			return got == p.want
		default:
			return false
		}
	}
	select {
	case got := <-p.reached:
		if got != p.want {
			return nil, fmt.Errorf("the %s stage saw %q, want %q", p.stage, got, p.want)
		}
		return nil, nil
	case r := <-out:
		if checkpoint() {
			return &r, nil
		}
		return &r, fmt.Errorf("the operation returned before the %s stage stalled (error: %v)", p.stage, r.err)
	case <-ctx.Done():
		if checkpoint() {
			return nil, nil
		}
		return nil, fmt.Errorf("the caller context ended before the %s stage stalled: %w", p.stage, context.Cause(ctx))
	case <-time.After(stageCheckpointWait):
		return nil, fmt.Errorf("the setup did not reach the %s stage", p.stage)
	}
}

// exec runs one Exec on s in the background, requires the setup to reach the
// probe's stage first and then waits for the Exec to return.
func (p *stallProbe) exec(t *testing.T, ctx context.Context, s *Sandbox) execResult {
	t.Helper()
	out := startExec(ctx, s)
	early, err := p.observe(ctx, out)
	if err != nil {
		t.Fatal(err)
	}
	if early != nil {
		return *early
	}
	return waitExec(t, out)
}

func TestStalledSetupFallsBackToRelayWithinTheSetupWindow(t *testing.T) {
	t.Parallel()
	for _, stage := range []stalledStage{stageGetIceServers, stageGathering, stageOpenSession, stageChannelOpen} {
		t.Run(string(stage), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			probe := stallSetup(t, cp, stage)
			c := cp.client(t, TransportAuto)
			probe.attach(c)
			c.timing.p2pOpenTimeout = 300 * time.Millisecond
			s := cp.handle(t, c)

			start := time.Now()
			// No caller deadline: only the setup window ends the stall.
			r := probe.exec(t, context.Background(), s)
			if r.err != nil {
				t.Fatal(r.err)
			}
			checkLines(t, r.res, r.rec, 3)
			if r.res.Transport != relayTransport || s.Transport() != relayTransport {
				t.Fatalf("transport %v", r.res.Transport)
			}
			if d := r.at.Sub(start); d > 5*time.Second {
				t.Fatalf("exec took %v with a 300ms setup window", d)
			}
			if n := len(cp.authRequests()); n != 1 {
				t.Fatalf("%d AuthorizeRelay calls, want 1", n)
			}
			switch stage {
			case stageGetIceServers, stageOpenSession:
				waitFor(t, "the held request to be canceled", func() bool { return cp.gateCanceledCount() == 1 })
			case stageGathering:
				if cp.openSessionCount() != 0 {
					t.Fatal("OpenSession was called although gathering did not complete")
				}
			}
			// The handle stays on the relay: no new setup.
			ice := cp.iceCallCount()
			runExec(t, s)
			if cp.iceCallCount() != ice {
				t.Fatal("a second setup started after the fallback")
			}
		})
	}
}

func TestStalledSetupOnForcedPeerToPeerReturnsTheSetupError(t *testing.T) {
	t.Parallel()
	for _, stage := range []stalledStage{stageGetIceServers, stageGathering, stageOpenSession} {
		t.Run(string(stage), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			probe := stallSetup(t, cp, stage)
			c := cp.client(t, TransportPeerToPeer)
			probe.attach(c)
			c.timing.p2pOpenTimeout = 300 * time.Millisecond
			s := cp.handle(t, c)

			r := probe.exec(t, context.Background(), s)
			var openErr *errP2POpen
			if !errors.As(r.err, &openErr) || !errors.Is(r.err, errSetupTimeout) {
				t.Fatalf("exec error: %v", r.err)
			}
			if len(cp.authRequests()) != 0 {
				t.Fatal("AuthorizeRelay called with the transport forced to peer-to-peer")
			}
		})
	}
}

func TestCallerDeadlineEndsStalledSetupWithoutRelayRecovery(t *testing.T) {
	t.Parallel()
	for _, stage := range []stalledStage{stageGetIceServers, stageGathering, stageOpenSession} {
		t.Run(string(stage), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			probe := stallSetup(t, cp, stage)
			c := cp.client(t, TransportAuto)
			probe.attach(c)
			c.timing.p2pOpenTimeout = 5 * time.Second
			s := cp.handle(t, c)

			// The deadline leaves room for the setup to reach its stage; the
			// probe fails the subtest when the deadline ends first.
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			start := time.Now()
			r := probe.exec(t, ctx, s)
			if !errors.Is(r.err, context.DeadlineExceeded) {
				t.Fatalf("exec error: %v", r.err)
			}
			if d := r.at.Sub(start); d > 3*time.Second {
				t.Fatalf("exec took %v", d)
			}
			if len(cp.authRequests()) != 0 {
				t.Fatal("relay recovery started after the caller's deadline")
			}
			if s.Transport() == relayTransport {
				t.Fatal("the handle moved to the relay on a caller deadline")
			}
		})
	}
}

// TestStallProbeRejectsResultsThatSkipTheStalledStage checks the checkpoints
// themselves: a setup that ends in the expected result without reaching the
// named stage fails the probe with the stage name.
func TestStallProbeRejectsResultsThatSkipTheStalledStage(t *testing.T) {
	t.Parallel()
	expired := func(t *testing.T) context.Context {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		t.Cleanup(cancel)
		return ctx
	}
	for _, tc := range []struct {
		name      string
		stage     stalledStage
		transport Transport
		// earlyIceFailure makes GetIceServers fail at once.
		earlyIceFailure bool
		// holdIce holds GetIceServers through the setup window.
		holdIce bool
		ctx     func(t *testing.T) context.Context
		check   func(t *testing.T, s *Sandbox, r execResult)
	}{
		{
			// The automatic fallback to the relay succeeds without a stall.
			name: "early-get-ice-servers-failure-gathering", stage: stageGathering,
			transport: TransportAuto, earlyIceFailure: true,
			check: expectRelayFallback,
		},
		{
			name: "early-get-ice-servers-failure-channel-open", stage: stageChannelOpen,
			transport: TransportAuto, earlyIceFailure: true,
			check: expectRelayFallback,
		},
		{
			name: "early-get-ice-servers-failure-open-session", stage: stageOpenSession,
			transport: TransportAuto, earlyIceFailure: true,
			check: expectRelayFallback,
		},
		{
			// An earlier stage that uses the setup window gives the forced
			// peer-to-peer transport the same timeout.
			name: "earlier-stage-uses-the-window-gathering", stage: stageGathering,
			transport: TransportPeerToPeer, holdIce: true,
			check: expectSetupTimeout,
		},
		{
			name: "earlier-stage-uses-the-window-open-session", stage: stageOpenSession,
			transport: TransportPeerToPeer, holdIce: true,
			check: expectSetupTimeout,
		},
		{
			// A caller that is already expired returns its context error
			// before the setup starts.
			name: "expired-caller-get-ice-servers", stage: stageGetIceServers,
			transport: TransportAuto, ctx: expired,
			check: expectCallerDeadline,
		},
		{
			name: "expired-caller-gathering", stage: stageGathering,
			transport: TransportAuto, ctx: expired,
			check: expectCallerDeadline,
		},
		{
			name: "expired-caller-open-session", stage: stageOpenSession,
			transport: TransportAuto, ctx: expired,
			check: expectCallerDeadline,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			probe := stallSetup(t, cp, tc.stage)
			if tc.earlyIceFailure {
				cp.iceGate = make(chan struct{})
				cp.gateErr = connect.NewError(connect.CodeInternal, errors.New("injected GetIceServers failure"))
			}
			if tc.holdIce {
				cp.iceGate = make(chan struct{})
			}
			c := cp.client(t, tc.transport)
			probe.attach(c)
			c.timing.p2pOpenTimeout = 300 * time.Millisecond
			s := cp.handle(t, c)

			ctx := context.Background()
			if tc.ctx != nil {
				ctx = tc.ctx(t)
			}
			out := startExec(ctx, s)
			r, err := probe.observe(ctx, out)
			if err == nil {
				t.Fatal("the probe accepted a setup that skipped the stalled stage")
			}
			if !strings.Contains(err.Error(), string(tc.stage)) {
				t.Fatalf("probe error %q does not name the %s stage", err, tc.stage)
			}
			// The final result alone would have passed the matrix assertions.
			if r == nil {
				got := waitExec(t, out)
				r = &got
			}
			tc.check(t, s, *r)
		})
	}
}

func expectRelayFallback(t *testing.T, s *Sandbox, r execResult) {
	t.Helper()
	if r.err != nil || r.res == nil || r.res.Transport != relayTransport || s.Transport() != relayTransport {
		t.Fatalf("exec = %+v, error %v: want a relay fallback", r.res, r.err)
	}
}

func expectSetupTimeout(t *testing.T, _ *Sandbox, r execResult) {
	t.Helper()
	var openErr *errP2POpen
	if !errors.As(r.err, &openErr) || !errors.Is(r.err, errSetupTimeout) {
		t.Fatalf("exec error: %v, want the setup timeout", r.err)
	}
}

func expectCallerDeadline(t *testing.T, _ *Sandbox, r execResult) {
	t.Helper()
	if !errors.Is(r.err, context.DeadlineExceeded) {
		t.Fatalf("exec error: %v, want the caller deadline", r.err)
	}
}

func TestLateDataChannelOpen(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		transport     Transport
		setupTimeout  bool
		lateOpen      bool
		callerCancels bool
		wantTransport ownsandv1.DataPathTransport
		wantRelayAuth int
	}{
		{name: "auto-timeout", transport: TransportAuto, setupTimeout: true, wantTransport: relayTransport, wantRelayAuth: 1},
		{name: "forced-peer-timeout", transport: TransportPeerToPeer, setupTimeout: true},
		// The timer callback has not run: the injected clock is past the
		// setup window when the channel opens.
		{name: "auto-late-open", transport: TransportAuto, lateOpen: true, wantTransport: relayTransport, wantRelayAuth: 1},
		{name: "forced-peer-late-open", transport: TransportPeerToPeer, lateOpen: true},
		{name: "caller-cancels", transport: TransportAuto, callerCancels: true},
		{name: "timely-open", transport: TransportAuto, wantTransport: p2pTransport},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			c := cp.client(t, tc.transport)
			if tc.setupTimeout {
				c.timing.p2pOpenTimeout = 2 * time.Second
			}
			s := cp.handle(t, c)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var peer *webrtc.PeerConnection
			var late atomic.Bool
			c.p2p.now = func() time.Time {
				if late.Load() {
					return time.Now().Add(c.timing.p2pOpenTimeout + time.Second)
				}
				return time.Now()
			}
			c.p2p.gateDataChannelOpen = func(setup context.Context, pc *webrtc.PeerConnection, opened <-chan struct{}) <-chan struct{} {
				peer = pc
				t.Cleanup(func() { _ = pc.Close() })
				select {
				case <-opened:
				case <-time.After(10 * time.Second):
					t.Fatal("the loopback data channel did not open")
				}
				if tc.lateOpen {
					late.Store(true)
				}
				if tc.callerCancels {
					cancel()
				}
				if tc.setupTimeout || tc.callerCancels {
					// Bound the wait so a missing cancellation fails this case
					// instead of hanging until the package test timeout.
					select {
					case <-setup.Done():
					case <-time.After(10 * time.Second):
						t.Fatal("the peer setup context was not canceled")
					}
				}
				// Release the open notification after any cancellation so both
				// signals are already ready when the final select starts.
				released := make(chan struct{})
				close(released)
				return released
			}

			rec := &recorder{}
			res, err := s.Exec(ctx, ExecParams{Command: []string{"run"}, OnEvent: rec.on})
			switch {
			case tc.callerCancels:
				if err != context.Canceled {
					t.Fatalf("Exec error = %v, want context.Canceled", err)
				}
			case (tc.setupTimeout || tc.lateOpen) && tc.transport == TransportPeerToPeer:
				var openErr *errP2POpen
				if !errors.As(err, &openErr) || !errors.Is(err, errSetupTimeout) {
					t.Fatalf("Exec error = %v, want peer setup timeout", err)
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
				checkLines(t, res, rec, 3)
				if res.Transport != tc.wantTransport || s.Transport() != tc.wantTransport {
					t.Fatalf("Exec transport = %v, handle transport = %v, want %v", res.Transport, s.Transport(), tc.wantTransport)
				}
			}
			if got := len(cp.authRequests()); got != tc.wantRelayAuth {
				t.Fatalf("AuthorizeRelay calls = %d, want %d", got, tc.wantRelayAuth)
			}
			if peer == nil {
				t.Fatal("setup did not reach the final data channel wait")
			}
			installed := s.installedSession()
			if tc.wantTransport == p2pTransport {
				if installed == nil || installed.pc != peer {
					t.Fatal("the timely peer connection did not become the installed session")
				}
			} else {
				if installed != nil {
					t.Fatal("a peer connection was installed after setup cancellation")
				}
				waitFor(t, "the canceled peer connection to close", func() bool {
					return peer.ConnectionState() == webrtc.PeerConnectionStateClosed
				})
			}
		})
	}
}

type setupDeadlineContext struct {
	*manualDeadlineCtx
	deadline time.Time
	armed    atomic.Bool
	waiting  chan struct{}
}

func (ctx *setupDeadlineContext) Deadline() (time.Time, bool) {
	return ctx.deadline, true
}

func (ctx *setupDeadlineContext) Done() <-chan struct{} {
	if ctx.armed.Load() {
		// Relay recovery can also call Done after setup. Only the classifier's
		// call proves that it reached the wait while the context was live.
		pc, _, _, ok := runtime.Caller(1)
		if ok && strings.HasSuffix(runtime.FuncForPC(pc).Name(), ".callerDeadlineEnded") && ctx.armed.Swap(false) {
			close(ctx.waiting)
		}
	}
	return ctx.manualDeadlineCtx.Done()
}

// Connect can return a control-plane status within the caller's deadline skew
// before the caller's context ends. Keep the context live until the SDK enters
// the deadline wait so this test exercises that response order.
func TestControlPlaneDeadlineStatusBeforeCallerTimerIsTheCallerDeadline(t *testing.T) {
	t.Parallel()
	for _, stage := range []struct {
		name      stalledStage
		gate      string
		procedure string
	}{
		{stageGetIceServers, "ice", ownsandv1connect.DataPathServiceGetIceServersProcedure},
		{stageOpenSession, "open", ownsandv1connect.DataPathServiceOpenSessionProcedure},
	} {
		for _, code := range []connect.Code{connect.CodeDeadlineExceeded, connect.CodeUnavailable} {
			t.Run(string(stage.name)+"/"+code.String(), func(t *testing.T) {
				cp := newFakeCP(t)
				cp.agent.run = lineRun(3, 0)
				stallSetup(t, cp, stage.name)
				injected := connect.NewError(code, errors.New("control plane ended the request"))
				cp.gateErr = injected
				c := cp.client(t, TransportAuto)
				c.timing.p2pOpenTimeout = 10 * time.Second
				c.timing.callerDeadlineSkew = 30 * time.Second
				s := cp.handle(t, c)
				initialTransport := s.Transport()

				var wireErr error
				observeStatus := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
					return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
						res, err := next(ctx, req)
						if req.Spec().Procedure == stage.procedure {
							wireErr = err
						}
						return res, err
					}
				})
				c.dataPath = ownsandv1connect.NewDataPathServiceClient(c.httpClient, c.baseURL,
					connect.WithInterceptors(&authInterceptor{client: c}, observeStatus))

				ctx := &setupDeadlineContext{
					manualDeadlineCtx: newManualDeadlineCtx(t.Context()),
					deadline:          time.Now().Add(20 * time.Second),
					waiting:           make(chan struct{}),
				}
				defer ctx.cancel()
				setupStatus := make(chan error, 1)
				c.p2p.setupDone = func(*p2pSession, error) {
					// Setup calls the interceptor and this hook on the Exec goroutine.
					ctx.armed.Store(true)
					setupStatus <- wireErr
				}
				watchdog := time.NewTimer(10 * time.Second)
				defer watchdog.Stop()
				result := startExec(ctx, s)

				waitGate(t, cp, stage.gate)
				select {
				case err := <-setupStatus:
					var status *connect.Error
					if !errors.As(err, &status) || !connect.IsWireError(err) || status.Code() != code || status.Message() != injected.Message() {
						t.Fatalf("%s returned %v, want wire error %v", stage.procedure, err, injected)
					}
				case <-watchdog.C:
					t.Fatalf("setup did not complete after the %s gate was reached", stage.gate)
				}

				select {
				case <-ctx.waiting:
				case r := <-result:
					t.Fatalf("Exec returned before the caller deadline wait: %v", r.err)
				case <-watchdog.C:
					t.Fatal("classifier did not reach the caller deadline wait")
				}
				if err := ctx.Err(); err != nil {
					t.Fatalf("caller context ended before the deadline wait was observed: %v", err)
				}
				ctx.expire()

				if r := waitExec(t, result); !errors.Is(r.err, context.DeadlineExceeded) {
					t.Fatalf("Exec error = %v, want context.DeadlineExceeded", r.err)
				}
				if got := len(cp.authRequests()); got != 0 {
					t.Fatalf("AuthorizeRelay calls = %d, want 0", got)
				}
				if got := s.Transport(); got != initialTransport {
					t.Fatalf("handle transport = %v, want %v", got, initialTransport)
				}
			})
		}
	}
}

// Close ends the caller deadline wait of the setup classifier. The caller's
// context stays live, so the operation returns errHandleClosed at once and not
// context.DeadlineExceeded after the caller's deadline.
func TestHandleCloseEndsCallerDeadlineWaitDuringSetup(t *testing.T) {
	t.Parallel()
	for _, stage := range []struct {
		name stalledStage
		gate string
	}{
		{stageGetIceServers, "ice"},
		{stageOpenSession, "open"},
	} {
		t.Run(string(stage.name), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			stallSetup(t, cp, stage.name)
			cp.gateErr = connect.NewError(connect.CodeUnavailable, errors.New("control plane ended the request"))
			c := cp.client(t, TransportAuto)
			c.timing.p2pOpenTimeout = 10 * time.Second
			c.timing.callerDeadlineSkew = 30 * time.Second
			s := cp.handle(t, c)

			ctx := &setupDeadlineContext{
				manualDeadlineCtx: newManualDeadlineCtx(t.Context()),
				deadline:          time.Now().Add(20 * time.Second),
				waiting:           make(chan struct{}),
			}
			defer ctx.cancel()
			c.p2p.setupDone = func(*p2pSession, error) { ctx.armed.Store(true) }
			watchdog := time.NewTimer(10 * time.Second)
			defer watchdog.Stop()
			result := startExec(ctx, s)

			waitGate(t, cp, stage.gate)
			select {
			case <-ctx.waiting:
			case r := <-result:
				t.Fatalf("Exec returned before the caller deadline wait: %v", r.err)
			case <-watchdog.C:
				t.Fatal("classifier did not reach the caller deadline wait")
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}

			// The caller's context has not ended and nothing advances it, so
			// only the close can end the wait.
			select {
			case r := <-result:
				if !errors.Is(r.err, errHandleClosed) || errors.Is(r.err, context.DeadlineExceeded) {
					t.Fatalf("Exec error = %v, want errHandleClosed", r.err)
				}
			case <-watchdog.C:
				t.Fatal("Exec kept waiting for the caller deadline after Close")
			}
			if err := ctx.Err(); err != nil {
				t.Fatalf("caller context ended: %v", err)
			}
			if got := len(cp.authRequests()); got != 0 {
				t.Fatalf("AuthorizeRelay calls = %d, want 0", got)
			}
		})
	}
}

// A deadline_exceeded status without a nearby caller deadline is a control
// plane failure: automatic routing uses the relay.
func TestControlPlaneDeadlineStatusWithoutCallerDeadlineFallsBackToRelay(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	stallSetup(t, cp, stageGetIceServers)
	cp.gateErr = connect.NewError(connect.CodeDeadlineExceeded, errors.New("server deadline"))
	c := cp.client(t, TransportAuto)
	s := cp.handle(t, c)

	r := waitExec(t, startExec(context.Background(), s))
	if r.err != nil {
		t.Fatal(r.err)
	}
	if r.res.Transport != relayTransport || len(cp.authRequests()) == 0 {
		t.Fatalf("transport %v", r.res.Transport)
	}
}

// logBuffer is a goroutine-safe log sink for the logger of a test client.
type logBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// captureLogs makes the client write its debug logs to the returned buffer.
func captureLogs(c *Client) *logBuffer {
	buf := &logBuffer{}
	c.logger = slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return buf
}

// heldOp is one operation that is in flight on the peer-to-peer session
// while the agent holds its request.
type heldOp struct {
	name string
	// start begins the operation in the background and returns when the
	// agent holds the request, with the channel of the operation's error.
	start func(t *testing.T, cp *fakeCP, s *Sandbox) <-chan error
}

var heldOps = []heldOp{
	{"exec", func(t *testing.T, cp *fakeCP, s *Sandbox) <-chan error {
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		cp.agent.run = func(_ []string, e *fakeExec) {
			<-release
			e.finish(exitedEvent(0))
		}
		out := make(chan error, 1)
		go func() {
			_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
			out <- err
		}()
		waitFor(t, "the exec to run on the agent", func() bool { return cp.agent.totalRuns() == 1 })
		return out
	}},
	{"read", func(t *testing.T, cp *fakeCP, s *Sandbox) <-chan error {
		cp.agent.setFile("/f", []byte("data"))
		cp.agentGate = make(chan struct{})
		cp.agentHits = make(chan string, 4)
		out := make(chan error, 1)
		go func() {
			_, err := s.ReadFileBytes(context.Background(), "/f")
			out <- err
		}()
		requireAgentGate(t, "read", "read", cp.agentHits, out)
		return out
	}},
	{"write", func(t *testing.T, cp *fakeCP, s *Sandbox) <-chan error {
		cp.agentGate = make(chan struct{})
		cp.agentHits = make(chan string, 4)
		out := make(chan error, 1)
		go func() { out <- s.WriteFileBytes(context.Background(), "/f", []byte("data"), WriteOptions{}) }()
		requireAgentGate(t, "write", "write", cp.agentHits, out)
		return out
	}},
}

func waitOpErr(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("operation did not return")
		return nil
	}
}

func requireHandleClosed(t *testing.T, err error) {
	t.Helper()
	var dpErr *DataPathError
	if errors.As(err, &dpErr) || err != errHandleClosed {
		t.Fatalf("operation error = %T(%v), want direct errHandleClosed", err, err)
	}
}

func TestCloseOperationErrorNormalizesSessionMarker(t *testing.T) {
	t.Parallel()
	for _, op := range []func(error) error{
		func(err error) error { return (&execOp{}).dpErr(err, false) },
		(&readOp{}).dpErr,
		(&writeOp{}).dpErr,
	} {
		requireHandleClosed(t, op(&errSessionClosedByCaller{}))
	}
}

// closeCases lists the ways that the caller ends a handle: Close and a
// successful Delete both close the data path.
var closeCases = []struct {
	name  string
	close func(t *testing.T, s *Sandbox)
}{
	{"Close", func(t *testing.T, s *Sandbox) {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}},
	{"Delete", func(t *testing.T, s *Sandbox) {
		if _, err := s.Delete(context.Background()); err != nil {
			t.Fatalf("delete: %v", err)
		}
	}},
}

// TestCloseDuringOperationKeepsThePeerToPeerTransport checks that a close
// that the caller starts while an operation runs on the session ends the
// operation with errHandleClosed. The close is not a channel failure, so the
// handle stays on peer-to-peer, asks for no relay grant and logs no fall back.
func TestCloseDuringOperationKeepsThePeerToPeerTransport(t *testing.T) {
	t.Parallel()
	for _, op := range heldOps {
		for _, cc := range closeCases {
			t.Run(op.name+"/"+cc.name, func(t *testing.T) {
				cp := newFakeCP(t)
				c := cp.client(t, TransportAuto)
				logs := captureLogs(c)
				s := cp.handle(t, c)
				ch := op.start(t, cp, s)
				if s.Transport() != p2pTransport {
					t.Fatalf("transport %v before the close, want peer-to-peer", s.Transport())
				}
				cc.close(t, s)
				requireHandleClosed(t, waitOpErr(t, ch))
				if n := len(cp.authRequests()); n != 0 {
					t.Fatalf("%d AuthorizeRelay calls after the close, want 0", n)
				}
				if got := s.Transport(); got != p2pTransport {
					t.Fatalf("transport %v after the close, want peer-to-peer", got)
				}
				s.dp.mu.Lock()
				relay := s.dp.relay
				s.dp.mu.Unlock()
				if relay {
					t.Fatal("the handle moved to the relay after a caller close")
				}
				if got := logs.String(); strings.Contains(got, "falls back to the relay") {
					t.Fatalf("a caller close logged a relay fall back:\n%s", got)
				}

				// Later operations fail with errHandleClosed and call no control
				// plane method.
				ice, open := cp.iceCallCount(), cp.openSessionCount()
				_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
				requireHandleClosed(t, err)
				_, err = s.AttachExec(context.Background(), "01900000-0000-7000-8000-000000000001", AttachParams{})
				requireHandleClosed(t, err)
				_, err = s.ReadFileBytes(context.Background(), "/f")
				requireHandleClosed(t, err)
				requireHandleClosed(t, s.WriteFileBytes(context.Background(), "/g", []byte("x"), WriteOptions{}))
				if cp.iceCallCount() != ice || cp.openSessionCount() != open {
					t.Fatal("an operation on a closed handle called the control plane")
				}
				if n := len(cp.authRequests()); n != 0 {
					t.Fatalf("%d AuthorizeRelay calls by later operations, want 0", n)
				}
			})
		}
	}
}

// TestCloseDuringOperationOnForcedPeerToPeer checks that forced
// peer-to-peer ends the operation with errHandleClosed too.
func TestCloseDuringOperationOnForcedPeerToPeer(t *testing.T) {
	t.Parallel()
	for _, op := range heldOps {
		for _, cc := range closeCases {
			t.Run(op.name+"/"+cc.name, func(t *testing.T) {
				cp := newFakeCP(t)
				s := cp.handle(t, cp.client(t, TransportPeerToPeer))
				ch := op.start(t, cp, s)
				cc.close(t, s)
				requireHandleClosed(t, waitOpErr(t, ch))
				if n := len(cp.authRequests()); n != 0 {
					t.Fatalf("%d AuthorizeRelay calls, want 0", n)
				}
				if got := s.Transport(); got != p2pTransport {
					t.Fatalf("transport %v, want peer-to-peer", got)
				}
			})
		}
	}
}

// execOnce runs one exec on s with a bounded context.
func execOnce(t *testing.T, s *Sandbox) (*ExecResult, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return s.Exec(ctx, ExecParams{Command: []string{"run"}})
}

func (s *Sandbox) usesRelay() bool {
	s.dp.mu.Lock()
	defer s.dp.mu.Unlock()
	return s.dp.relay
}

// failedPrecondition is the status of a control plane request that the sandbox
// state does not allow.
func failedPrecondition() error {
	return connect.NewError(connect.CodeFailedPrecondition, errors.New("sandbox not running"))
}

// TestGetIceServersFailedPreconditionMovesToRelay checks that a
// failed_precondition from GetIceServers has no sandbox-state meaning: the
// operation succeeds on the relay and the handle moves to the relay, so a
// later operation does not call GetIceServers again.
func TestGetIceServersFailedPreconditionMovesToRelay(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	cp.iceGate = make(chan struct{})
	cp.gateErr = failedPrecondition()
	c := cp.client(t, TransportAuto)
	logs := captureLogs(c)
	s := cp.handle(t, c)

	for i := range 2 {
		res, err := execOnce(t, s)
		if err != nil {
			t.Fatalf("exec %d: %v", i, err)
		}
		if res.Transport != relayTransport {
			t.Fatalf("exec %d transport %v, want relay", i, res.Transport)
		}
	}
	if !s.usesRelay() || s.Transport() != relayTransport {
		t.Fatalf("handle did not move to the relay: transport %v", s.Transport())
	}
	if n := cp.iceCallCount(); n != 1 {
		t.Fatalf("%d GetIceServers calls, want 1: the second operation must use the relay directly", n)
	}
	if n := cp.openSessionCount(); n != 0 {
		t.Fatalf("%d OpenSession calls, want 0", n)
	}
	if got := logs.String(); !strings.Contains(got, "falls back to the relay") || strings.Contains(got, "using the relay once") {
		t.Fatalf("unexpected logs:\n%s", got)
	}
}

// TestOpenSessionFailedPreconditionUsesRelayOnce checks that a
// failed_precondition from OpenSession (a sandbox that is not RUNNING) still
// uses the relay for that attempt only: the next operation sets up again.
func TestOpenSessionFailedPreconditionUsesRelayOnce(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.run = lineRun(3, 0)
	cp.mu.Lock()
	cp.openErr = failedPrecondition()
	cp.mu.Unlock()
	s := cp.handle(t, cp.client(t, TransportAuto))

	for i := range 2 {
		res, err := execOnce(t, s)
		if err != nil {
			t.Fatalf("exec %d: %v", i, err)
		}
		if res.Transport != relayTransport {
			t.Fatalf("exec %d transport %v, want relay", i, res.Transport)
		}
	}
	if s.usesRelay() {
		t.Fatal("the handle moved to the relay on an OpenSession failed_precondition")
	}
	if ice, open := cp.iceCallCount(), cp.openSessionCount(); ice != 2 || open != 2 {
		t.Fatalf("%d GetIceServers and %d OpenSession calls, want 2 and 2", ice, open)
	}
}

// TestForcedPeerToPeerFailedPreconditionReturnsTheError checks that a forced
// peer-to-peer handle returns the failed_precondition of either setup step
// with its status code and asks for no relay grant.
func TestForcedPeerToPeerFailedPreconditionReturnsTheError(t *testing.T) {
	t.Parallel()
	for _, stage := range []stalledStage{stageGetIceServers, stageOpenSession} {
		t.Run(string(stage), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			if stage == stageGetIceServers {
				cp.iceGate = make(chan struct{})
				cp.gateErr = failedPrecondition()
			} else {
				cp.mu.Lock()
				cp.openErr = failedPrecondition()
				cp.mu.Unlock()
			}
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))
			_, err := execOnce(t, s)
			if got := connect.CodeOf(err); got != connect.CodeFailedPrecondition {
				t.Fatalf("code %v, want failed_precondition (err %v)", got, err)
			}
			if n := len(cp.authRequests()); n != 0 {
				t.Fatalf("%d AuthorizeRelay calls, want 0", n)
			}
		})
	}
}

// canceledStatus is a canceled status that the control plane sends on the
// wire. It is a failure of the control plane, not a cancellation by the
// caller, whose context is still live.
func canceledStatus() error {
	return connect.NewError(connect.CodeCanceled, errors.New("canceled by the server"))
}

// failSetupStage makes the fake control plane answer the request of stage with
// err.
func failSetupStage(cp *fakeCP, stage stalledStage, err error) {
	if stage == stageGetIceServers {
		cp.iceGate = make(chan struct{})
		cp.gateErr = err
		return
	}
	cp.mu.Lock()
	cp.openErr = err
	cp.mu.Unlock()
}

// TestWireCanceledStatusMovesToRelay checks that a canceled status from
// GetIceServers or OpenSession, with a live caller context, is a failure of the
// control plane like any other: the operation succeeds on the relay and the
// handle moves to the relay.
func TestWireCanceledStatusMovesToRelay(t *testing.T) {
	t.Parallel()
	for _, stage := range []stalledStage{stageGetIceServers, stageOpenSession} {
		t.Run(string(stage), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			failSetupStage(cp, stage, canceledStatus())
			s := cp.handle(t, cp.client(t, TransportAuto))

			res, err := execOnce(t, s)
			if err != nil {
				t.Fatalf("exec: %v", err)
			}
			if res.Transport != relayTransport {
				t.Fatalf("transport %v, want relay", res.Transport)
			}
			if !s.usesRelay() {
				t.Fatal("the handle did not move to the relay")
			}
			if n := len(cp.authRequests()); n == 0 {
				t.Fatal("the relay was not used")
			}
		})
	}
}

// TestForcedPeerToPeerWireCanceledStatusReturnsTheError checks that a forced
// peer-to-peer handle returns the canceled status of either setup step with
// its code and asks for no relay grant.
func TestForcedPeerToPeerWireCanceledStatusReturnsTheError(t *testing.T) {
	t.Parallel()
	for _, stage := range []stalledStage{stageGetIceServers, stageOpenSession} {
		t.Run(string(stage), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			failSetupStage(cp, stage, canceledStatus())
			s := cp.handle(t, cp.client(t, TransportPeerToPeer))

			_, err := execOnce(t, s)
			if got := connect.CodeOf(err); got != connect.CodeCanceled {
				t.Fatalf("code %v, want canceled (err %v)", got, err)
			}
			if errors.Is(err, context.Canceled) {
				t.Fatalf("a wire canceled status was reported as the caller's cancellation: %v", err)
			}
			if n := len(cp.authRequests()); n != 0 {
				t.Fatalf("%d AuthorizeRelay calls, want 0", n)
			}
		})
	}
}

// TestCallerCanceledDuringSetupEndsTheOperation checks that a cancellation by
// the caller while GetIceServers or OpenSession is in flight stays terminal:
// the operation returns the context error and asks for no relay grant.
func TestCallerCanceledDuringSetupEndsTheOperation(t *testing.T) {
	t.Parallel()
	for _, stage := range []stalledStage{stageGetIceServers, stageOpenSession} {
		t.Run(string(stage), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			stallSetup(t, cp, stage)
			s := cp.handle(t, cp.client(t, TransportAuto))

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ch := startExec(ctx, s)
			waitGate(t, cp, map[stalledStage]string{stageGetIceServers: "ice", stageOpenSession: "open"}[stage])
			cancel()
			r := waitExec(t, ch)
			if !errors.Is(r.err, context.Canceled) {
				t.Fatalf("exec error %v, want context.Canceled", r.err)
			}
			if n := len(cp.authRequests()); n != 0 {
				t.Fatalf("%d AuthorizeRelay calls, want 0", n)
			}
			if s.usesRelay() {
				t.Fatal("the handle moved to the relay on a caller cancellation")
			}
		})
	}
}

// TestGetIceServersTerminalErrorsEndTheOperation checks that the errors that
// are terminal for OpenSession are terminal for GetIceServers too.
func TestGetIceServersTerminalErrorsEndTheOperation(t *testing.T) {
	t.Parallel()
	billing := billingErr(ownsandv1.BillingReason_BILLING_REASON_SUSPENDED)
	for _, err := range []error{
		connect.NewError(connect.CodeUnauthenticated, errors.New("bad credential")),
		connect.NewError(connect.CodePermissionDenied, errors.New("denied")),
		connect.NewError(connect.CodeNotFound, errors.New("no such sandbox")),
		connect.NewError(connect.CodeInvalidArgument, errors.New("bad request")),
		billing,
	} {
		t.Run(connect.CodeOf(err).String(), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.run = lineRun(3, 0)
			cp.iceGate = make(chan struct{})
			cp.gateErr = err
			s := cp.handle(t, cp.client(t, TransportAuto))
			_, got := execOnce(t, s)
			if got == nil || connect.CodeOf(got) != connect.CodeOf(err) {
				t.Fatalf("exec error %v, want code %v", got, connect.CodeOf(err))
			}
			if n := len(cp.authRequests()); n != 0 {
				t.Fatalf("%d AuthorizeRelay calls, want 0", n)
			}
			if s.usesRelay() {
				t.Fatal("the handle moved to the relay")
			}
		})
	}
}
