// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadFileBothTransports(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			want := randomBytes(t, 3*datapath.MaxFileChunkSize+123)
			cp.agent.setFile("/tmp/a", want)
			s := cp.handle(t, cp.client(t, tr))
			got, err := s.ReadFileBytes(context.Background(), "/tmp/a")
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("got %d bytes, want %d", len(got), len(want))
			}
		})
	}
}

// TestReadFileFinalSizeMismatch checks that a read whose end event reports a
// size that differs from the delivered bytes fails with a DataPathError and
// does not retry, and that a matching size still succeeds.
func TestReadFileFinalSizeMismatch(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			want := randomBytes(t, 20)
			cp.agent.setFile("/f", want)
			s := cp.handle(t, cp.client(t, tr))

			cp.agent.setEndSizeDelta(3)
			var out bytes.Buffer
			_, err := s.ReadFile(context.Background(), "/f", &out)
			var dp *DataPathError
			if !errors.As(err, &dp) {
				t.Fatalf("want a DataPathError, got %v", err)
			}
			wantMsg := fmt.Sprintf("file read ended at %d bytes but reported %d", len(want), len(want)+3)
			if !strings.Contains(err.Error(), wantMsg) {
				t.Fatalf("error %q does not contain %q", err, wantMsg)
			}
			if !bytes.Equal(out.Bytes(), want) {
				t.Fatalf("delivered %d bytes, want %d", out.Len(), len(want))
			}
			if n := len(cp.agent.readRequests()); n != 1 {
				t.Fatalf("%d read requests, want 1: a size mismatch must not retry", n)
			}

			cp.agent.setEndSizeDelta(0)
			got, err := s.ReadFileBytes(context.Background(), "/f")
			if err != nil {
				t.Fatalf("a matching size must succeed: %v", err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("got %d bytes, want %d", len(got), len(want))
			}
		})
	}
}

func TestFakeReadRejectsChangedPath(t *testing.T) {
	t.Parallel()
	agent := newFakeAgent()
	agent.setFile("/a", []byte("abcde"))
	agent.setFile("/b", []byte("vwxyz"))
	salt := randomBytes(t, relaybinding.SaltSize)

	read := func(id, path string, offset int64) ([]*ownsandv1.FileReadEvent, error) {
		var events []*ownsandv1.FileReadEvent
		err := agent.serveRead(&ownsandv1.ReadFileRequest{
			SandboxId:   "sandbox",
			ReadId:      id,
			Path:        path,
			Offset:      offset,
			BindingSalt: salt,
		}, func(event *ownsandv1.FileReadEvent) error {
			events = append(events, event)
			return nil
		})
		return events, err
	}
	checkRead := func(id, path string, offset int64, want string) {
		t.Helper()
		events, err := read(id, path, offset)
		if err != nil {
			t.Fatalf("read %s at offset %d: %v", path, offset, err)
		}
		if len(events) != 2 {
			t.Fatalf("read %s at offset %d: got %d events, want a chunk and an end event", path, offset, len(events))
		}
		chunk := events[0].GetChunk()
		if chunk.GetOffset() != offset || string(chunk.GetData()) != want {
			t.Errorf("read %s at offset %d: got chunk at offset %d with data %q, want %q", path, offset, chunk.GetOffset(), chunk.GetData(), want)
		}
		if size := events[1].GetEnd().GetSizeBytes(); size != 5 {
			t.Errorf("read %s at offset %d: got end size %d, want 5", path, offset, size)
		}
	}

	checkRead("first", "/a", 0, "abcde")
	events, err := read("first", "/b", 2)
	var connectErr *connect.Error
	const wantMessage = "request does not match the recorded operation"
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodePermissionDenied || connectErr.Message() != wantMessage {
		t.Errorf("changed path: got %v, want permission_denied with message %q", err, wantMessage)
	}
	if len(events) != 0 {
		t.Errorf("changed path: got %d events, want none", len(events))
	}

	// Any other difference in the recorded binding is rejected the same way.
	for name, mutate := range map[string]func(*ownsandv1.ReadFileRequest){
		"changed salt":       func(r *ownsandv1.ReadFileRequest) { r.BindingSalt = randomBytes(t, relaybinding.SaltSize) },
		"changed sandbox id": func(r *ownsandv1.ReadFileRequest) { r.SandboxId = "other-sandbox" },
	} {
		req := &ownsandv1.ReadFileRequest{SandboxId: "sandbox", ReadId: "first", Path: "/a", Offset: 2, BindingSalt: salt}
		mutate(req)
		var got int
		err := agent.serveRead(req, func(*ownsandv1.FileReadEvent) error { got++; return nil })
		if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodePermissionDenied || connectErr.Message() != wantMessage {
			t.Errorf("%s: got %v, want permission_denied with message %q", name, err, wantMessage)
		}
		if got != 0 {
			t.Errorf("%s: got %d events, want none", name, got)
		}
	}

	agent.setFile("/a", []byte("123456"))
	checkRead("first", "/a", 2, "cde")
	checkRead("second", "/b", 2, "xyz")

	checkRead("first", "/a", 4, "e")
	events, err = read("first", "/a", 5)
	if err != nil || len(events) != 1 || events[0].GetEnd().GetSizeBytes() != 5 {
		t.Errorf("read at snapshot end: got events %v and error %v, want one end event with size 5", events, err)
	}

	events, err = read("first", "/a", 6)
	if connect.CodeOf(err) != connect.CodeOutOfRange || len(events) != 0 {
		t.Errorf("read beyond snapshot end: got events %v and error %v, want out_of_range with no events", events, err)
	}
}

func TestReadFileResumesWithSameReadID(t *testing.T) {
	t.Parallel()
	// A regression that re-requests an already delivered offset keeps getting
	// accepted streams, so the SDK would restart forever; bound every read.
	const readTimeout = 20 * time.Second
	cases := map[string]func(cp *fakeCP){
		"relay disconnect after a chunk": func(cp *fakeCP) {
			cp.relayScript = func(_ string, n int) relayAction {
				if n == 1 {
					return relayAction{abortAfter: 2}
				}
				return relayAction{}
			}
		},
		"relay rotation": func(cp *fakeCP) {
			cp.relayScript = func(string, int) relayAction { return relayAction{endAfter: 1} }
		},
		"accepted continuations without data": func(cp *fakeCP) {
			cp.relayScript = func(_ string, n int) relayAction {
				if n == 1 {
					return relayAction{abortAfter: 1}
				}
				if n <= 3 {
					return relayAction{stallAccepted: true}
				}
				return relayAction{}
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.readChunk = 10
			want := randomBytes(t, 95)
			cp.agent.setFile("/f", want)
			setup(cp)
			s := cp.handle(t, cp.client(t, TransportRelay))
			ctx, cancel := context.WithTimeout(t.Context(), readTimeout)
			defer cancel()
			got, err := s.ReadFileBytes(ctx, "/f")
			if err != nil {
				offsets := cp.relayReadOffsets()
				t.Fatalf("read made no progress within %s or failed: %v (%d read calls, first offsets %v)", readTimeout, err, len(offsets), offsets[:min(len(offsets), 15)])
			}
			if !bytes.Equal(got, want) {
				t.Fatal("content differs")
			}
			if name == "relay rotation" {
				wantOffsets := []int64{0, 10, 20, 30, 40, 50, 60, 70, 80, 90, 95}
				if offsets := cp.relayReadOffsets(); !slices.Equal(offsets, wantOffsets) {
					t.Fatalf("read offsets = %v, want %v", offsets, wantOffsets)
				}
			}
			cp.agent.mu.Lock()
			reads := len(cp.agent.reads)
			cp.agent.mu.Unlock()
			if reads != 1 {
				t.Fatalf("%d read snapshots, want 1 (one read_id)", reads)
			}
		})
	}
}

func TestReadFileStreamClosedWithoutAcceptedResumesAtNextOffset(t *testing.T) {
	t.Parallel()
	const resumeOffset = 20
	const readTimeout = 5 * time.Second
	cp := newFakeCP(t)
	cp.agent.readChunk = 10
	want := randomBytes(t, 95)
	cp.agent.setFile("/f", want)
	firstChunksReceived := make(chan struct{})
	cp.relayScript = func(_ string, n int) relayAction {
		switch n {
		case 1:
			return relayAction{abortAfter: 2, readAbortGate: firstChunksReceived}
		case 2:
			return relayAction{noAccept: true}
		}
		return relayAction{}
	}
	c := cp.client(t, TransportRelay)
	// Let the request deadline fail the read if the abort gate never opens.
	c.timing.streamStall = 2 * readTimeout
	s := cp.handle(t, c)
	var out bytes.Buffer
	writer := writerFunc(func(p []byte) (int, error) {
		before := out.Len()
		n, err := out.Write(p)
		if before < resumeOffset && out.Len() >= resumeOffset {
			close(firstChunksReceived)
		}
		return n, err
	})
	ctx, cancel := context.WithTimeout(t.Context(), readTimeout)
	defer cancel()
	size, err := s.ReadFile(ctx, "/f", writer)
	if err != nil || size != int64(len(want)) || !bytes.Equal(out.Bytes(), want) {
		t.Fatalf("read %d bytes: %v", size, err)
	}
	if n := cp.relayCount("ReadFile"); n != 3 {
		t.Fatalf("%d ReadFile calls, want 3", n)
	}
	wantOffsets := []int64{0, resumeOffset, resumeOffset}
	if got := cp.relayReadOffsets(); !slices.Equal(got, wantOffsets) {
		t.Fatalf("ReadFile offsets = %v, want %v", got, wantOffsets)
	}
	cp.agent.mu.Lock()
	reads := len(cp.agent.reads)
	cp.agent.mu.Unlock()
	if reads != 1 {
		t.Fatalf("%d read snapshots, want 1 (one read_id)", reads)
	}
}

func TestReadFileStreamClosedWithoutAcceptedEndsWithLastErrorAtWindow(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.setFile("/f", randomBytes(t, 20))
	cp.relayScript = func(string, int) relayAction { return relayAction{noAccept: true} }
	c := cp.client(t, TransportRelay)
	s := cp.handle(t, c)
	start := time.Now()
	_, err := s.ReadFileBytes(context.Background(), "/f")
	var dp *DataPathError
	// The window usually ends in a back-off or a stream attempt, and the
	// operation ends with the last stream error. On a slow runner it can end
	// while the renewal before the next attempt is in flight; the SDK then
	// cancels that AuthorizeRelay call and ends with errAuthorizeDeadline
	// (see TestStalledAuthorizeRelayEndsWithTheWindow).
	if !errors.As(err, &dp) || !(errors.Is(err, errNotAccepted) || errors.Is(err, errAuthorizeDeadline)) {
		t.Fatalf("want a DataPathError with errNotAccepted or errAuthorizeDeadline, got %v", err)
	}
	if time.Since(start) > c.timing.recoveryWindow+time.Second {
		t.Fatal("unaccepted streams must end within the recovery window")
	}
	if n := cp.relayCount("ReadFile"); n < 3 {
		t.Fatalf("%d ReadFile calls, want repeated attempts", n)
	}
}

func TestReadFileContinuationNotAcceptedEndsAtRecoveryDeadline(t *testing.T) {
	t.Parallel()
	for name, act := range map[string]relayAction{
		"blocked receive": {holdOpen: true},
		"keepalives only": {keepalivesOnly: true},
	} {
		t.Run(name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.readChunk = 10
			cp.agent.setFile("/f", randomBytes(t, 95))
			cp.relayScript = func(_ string, n int) relayAction {
				if n == 1 {
					return relayAction{abortAfter: 2}
				}
				return act
			}
			c := recoveryDeadlineClient(t, cp, 300*time.Millisecond)
			s := cp.handle(t, c)
			start := time.Now()
			var out bytes.Buffer
			_, err := s.ReadFile(context.Background(), "/f", &out)
			elapsed := time.Since(start)
			var dp *DataPathError
			if !errors.As(err, &dp) || !errors.Is(err, errRecoveryDeadline) {
				t.Fatalf("want a DataPathError with errRecoveryDeadline, got %v", err)
			}
			if elapsed > c.timing.recoveryWindow+time.Second {
				t.Fatalf("operation took %v, want about the recovery window %v", elapsed, c.timing.recoveryWindow)
			}
			held := cp.heldDurations()
			if len(held) != 1 || held[0] > c.timing.recoveryWindow+500*time.Millisecond {
				t.Fatalf("held streams %v, want one that the SDK cancelled within the recovery window", held)
			}
			if n := cp.relayCount("ReadFile"); n != 2 {
				t.Fatalf("%d ReadFile calls, want 2: no continuation starts after expiry", n)
			}
			if out.Len() == 0 || out.Len() >= 95 {
				t.Fatalf("delivered %d bytes before the interruption", out.Len())
			}
		})
	}
}

func TestReadFileContinuationAcceptedBeforeDeadlineStaysOpenPastIt(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.readChunk = 10
	want := randomBytes(t, 95)
	cp.agent.setFile("/f", want)
	cp.relayScript = func(_ string, n int) relayAction {
		if n == 1 {
			return relayAction{abortAfter: 2}
		}
		return relayAction{acceptedKeepalives: 700 * time.Millisecond}
	}
	c := recoveryDeadlineClient(t, cp, 300*time.Millisecond)
	s := cp.handle(t, c)
	start := time.Now()
	got, err := s.ReadFileBytes(context.Background(), "/f")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("read: %v", err)
	}
	if time.Since(start) < 2*c.timing.recoveryWindow {
		t.Fatalf("read took %v; the accepted continuation did not outlive the window", time.Since(start))
	}
}

func TestReadFileInterruptedAfterAcceptanceResumesSavedBudget(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.readChunk = 10
	cp.agent.setFile("/f", randomBytes(t, 95))
	cp.relayScript = func(_ string, n int) relayAction {
		switch n {
		case 1:
			return relayAction{abortAfter: 2}
		case 2:
			return relayAction{delay: time.Second, acceptedKeepalives: 2200 * time.Millisecond, abortAfterKeepalives: true}
		}
		return relayAction{holdOpen: true}
	}
	c := recoveryDeadlineClient(t, cp, 2*time.Second)
	s := cp.handle(t, c)
	_, err := s.ReadFileBytes(context.Background(), "/f")
	if !errors.Is(err, errRecoveryDeadline) {
		t.Fatalf("want errRecoveryDeadline, got %v", err)
	}
	held := cp.heldDurations()
	// A fresh window would hold the continuation for about 2 seconds; the
	// saved budget is about 1 second. A shortened budget would end it well
	// before that.
	if len(held) != 1 || held[0] > 1600*time.Millisecond || held[0] < 700*time.Millisecond {
		t.Fatalf("held streams %v, want one held for the saved budget of about 1s", held)
	}
}

func TestReadFileResumesOnNewSession(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.readChunk = 10
	want := randomBytes(t, 95)
	cp.agent.setFile("/f", want)
	cp.p2pScript = func(n int) p2pAction {
		if n == 1 {
			return p2pAction{endAfter: 3, reason: ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED}
		}
		return p2pAction{}
	}
	s := cp.handle(t, cp.client(t, TransportAuto))
	got, err := s.ReadFileBytes(context.Background(), "/f")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("read: %v", err)
	}
	if cp.openSessionCount() != 2 {
		t.Fatalf("%d sessions", cp.openSessionCount())
	}
}

// checkReadRequests checks that every read request that reached the agent
// used one read_id and the offsets of want, in order.
func checkReadRequests(t *testing.T, cp *fakeCP, want []int64) {
	t.Helper()
	reqs := cp.agent.readRequests()
	if len(reqs) != len(want) {
		t.Fatalf("%d read requests, want %d", len(reqs), len(want))
	}
	for i, r := range reqs {
		if r.GetReadId() != reqs[0].GetReadId() {
			t.Fatalf("request %d used read_id %s, want %s", i, r.GetReadId(), reqs[0].GetReadId())
		}
		if r.GetOffset() != want[i] {
			t.Fatalf("request %d used offset %d, want %d", i, r.GetOffset(), want[i])
		}
	}
}

// servedReadKeepaliveTimeout bounds the wait of retireServedReadSession for
// the client to queue the keepalive of a read.
const servedReadKeepaliveTimeout = 10 * time.Second

// servedReadRetirement arms the client-side observer of the installed session
// of s and returns the afterReadKeepalive callback that retires that session
// once the client queued the keepalive. Call it from the p2pScript callback,
// which runs before the agent sends the keepalive. The client delays the
// handling of every message, so a retirement that only sleeps would end the
// session before the client queued the keepalive and count an unserved
// retirement as a failure.
func servedReadRetirement(t *testing.T, s *Sandbox) func(error) {
	t.Helper()
	// A nil *p2pSession in the interface would not compare equal to nil.
	var ender interface{ end(error) }
	if sess := s.installedSession(); sess != nil {
		ender = sess
	}
	observed := tapReadKeepalive(t, s, 60*time.Millisecond)
	return retireServedReadSession(t, ender, observed, servedReadKeepaliveTimeout)
}

// readRetirementReporter is the part of testing.TB that
// retireServedReadSession uses, so a fixture control can record its reports.
type readRetirementReporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// retireServedReadSession returns the afterReadKeepalive callback that
// retires sess after the client queued the keepalive of the read, which
// marks the attempt as served. A fixed sleep cannot prove that: a completed
// send does not show that the client received the event. observed comes from
// tapReadKeepalive. The callback reports an error of the keepalive send and a
// missing queue observation within timeout. Both reports retire the session,
// so a failing test ends instead of waiting for its own context.
func retireServedReadSession(t readRetirementReporter, sess interface{ end(error) }, observed <-chan struct{}, timeout time.Duration) func(error) {
	return func(sendErr error) {
		t.Helper()
		switch {
		case sendErr != nil:
			t.Errorf("the agent could not send the read keepalive, so the client cannot queue it: %v", sendErr)
		case observed == nil:
			t.Errorf("no observer of the client queue for the read keepalive")
		default:
			timer := time.NewTimer(timeout)
			defer timer.Stop()
			select {
			case <-observed:
			case <-timer.C:
				t.Errorf("the client did not queue the read keepalive on its session stream within %v", timeout)
			}
		}
		if sess != nil {
			sess.end(&errSessionRetired{})
		}
	}
}

// recordingReadRetirementReporter records the reports of
// retireServedReadSession.
type recordingReadRetirementReporter struct {
	mu      sync.Mutex
	reports []string
}

func (*recordingReadRetirementReporter) Helper() {}

func (r *recordingReadRetirementReporter) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reports = append(r.reports, fmt.Sprintf(format, args...))
}

func (r *recordingReadRetirementReporter) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.reports)
}

// endRecorder stands in for the session that retireServedReadSession retires.
type endRecorder struct {
	ended chan error
}

func newEndRecorder() *endRecorder { return &endRecorder{ended: make(chan error, 1)} }

func (e *endRecorder) end(err error) { e.ended <- err }

// TestRetireServedReadSessionWaitsForTheClientQueue checks the fixture
// control: the retirement waits until the client queued the keepalive, then
// retires the captured session as a retirement without a report.
func TestRetireServedReadSessionWaitsForTheClientQueue(t *testing.T) {
	t.Parallel()
	rep := &recordingReadRetirementReporter{}
	sess := newEndRecorder()
	observed := make(chan struct{})
	retire := retireServedReadSession(rep, sess, observed, 10*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		retire(nil)
	}()
	select {
	case err := <-sess.ended:
		t.Fatalf("the session ended before the client queued the keepalive: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(observed)
	select {
	case err := <-sess.ended:
		var retired *errSessionRetired
		if !errors.As(err, &retired) {
			t.Fatalf("want a session retirement, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the session was not retired after the client queued the keepalive")
	}
	<-done
	if reports := rep.snapshot(); len(reports) != 0 {
		t.Fatalf("unexpected reports: %q", reports)
	}
}

// TestRetireServedReadSessionReportsAFailedKeepaliveSend checks the fixture
// control: a failed keepalive send is reported and does not wait for the
// client queue.
func TestRetireServedReadSessionReportsAFailedKeepaliveSend(t *testing.T) {
	t.Parallel()
	rep := &recordingReadRetirementReporter{}
	sess := newEndRecorder()
	retire := retireServedReadSession(rep, sess, make(chan struct{}), 10*time.Second)
	retire(errors.New("data channel closed"))
	reports := rep.snapshot()
	if len(reports) != 1 || !strings.Contains(reports[0], "could not send the read keepalive") || !strings.Contains(reports[0], "data channel closed") {
		t.Fatalf("want one report of the failed keepalive send, got %q", reports)
	}
	select {
	case <-sess.ended:
	default:
		t.Fatal("the session was not retired after the failed send")
	}
}

// TestRetireServedReadSessionReportsAMissingQueueObservation checks the
// fixture control: a keepalive that the client never queued is reported after
// the bounded wait.
func TestRetireServedReadSessionReportsAMissingQueueObservation(t *testing.T) {
	t.Parallel()
	rep := &recordingReadRetirementReporter{}
	sess := newEndRecorder()
	retire := retireServedReadSession(rep, sess, make(chan struct{}), 20*time.Millisecond)
	retire(nil)
	reports := rep.snapshot()
	if len(reports) != 1 || !strings.Contains(reports[0], "did not queue the read keepalive") {
		t.Fatalf("want one report of the missing queue observation, got %q", reports)
	}
	select {
	case <-sess.ended:
	default:
		t.Fatal("the session was not retired after the timeout")
	}
}

// TestReadFileServedSessionRetirementsDoNotHitFailureCap checks that a read
// outlives more session retirements than the failure cap of 5 allows when the
// agent served the read of every retired session (here with a keepalive
// event): a retirement is not a failure. The replacement session stays
// peer-to-peer and continues the same read_id at the same offset.
func TestReadFileServedSessionRetirementsDoNotHitFailureCap(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.readChunk = 10
	want := randomBytes(t, 95)
	cp.agent.setFile("/f", want)
	s := cp.handle(t, cp.client(t, TransportAuto))
	cp.p2pScript = func(n int) p2pAction {
		if n <= quietRotations {
			return p2pAction{afterReadKeepalive: servedReadRetirement(t, s)}
		}
		return p2pAction{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	got, err := s.ReadFileBytes(ctx, "/f")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("read: %v", err)
	}
	if cp.openSessionCount() != quietRotations+1 {
		t.Fatalf("%d sessions, want %d", cp.openSessionCount(), quietRotations+1)
	}
	if s.Transport() != p2pTransport {
		t.Fatalf("transport %v, want peer-to-peer", s.Transport())
	}
	if len(cp.authRequests()) != 0 {
		t.Fatal("a retirement moved the read to the relay")
	}
	offsets := make([]int64, quietRotations+1)
	checkReadRequests(t, cp, offsets)
}

// TestReadFileServedRetirementsContinueAtDeliveredOffset checks that the
// retirements of served sessions after some bytes arrived continue the read at
// the next undelivered offset, so the caller receives each byte once.
func TestReadFileServedRetirementsContinueAtDeliveredOffset(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.agent.readChunk = 10
	want := randomBytes(t, 95)
	cp.agent.setFile("/f", want)
	s := cp.handle(t, cp.client(t, TransportAuto))
	cp.p2pScript = func(n int) p2pAction {
		switch {
		case n == 1:
			// Deliver the first chunk (10 bytes), then end the session.
			return p2pAction{endAfter: 1, reason: ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED}
		case n <= quietRotations+1:
			return p2pAction{afterReadKeepalive: servedReadRetirement(t, s)}
		}
		return p2pAction{}
	}
	var buf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	size, err := s.ReadFile(ctx, "/f", &buf)
	if err != nil || size != int64(len(want)) || !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("read: size %d, %v", size, err)
	}
	if cp.openSessionCount() != quietRotations+2 {
		t.Fatalf("%d sessions, want %d", cp.openSessionCount(), quietRotations+2)
	}
	if len(cp.authRequests()) != 0 {
		t.Fatal("a retirement moved the read to the relay")
	}
	offsets := make([]int64, quietRotations+2)
	for i := 1; i < len(offsets); i++ {
		offsets[i] = 10
	}
	checkReadRequests(t, cp, offsets)
}

func TestReadFileRepeatedUnservedSessionRetirementsHitFailureCap(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		cancel bool
	}{
		{"Active", false},
		{"Canceled", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const chunkSize = 10
			cp := newFakeCP(t)
			cp.agent.readChunk = chunkSize
			want := randomBytes(t, 2*chunkSize)
			cp.agent.setFile("/f", want)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			c := cp.client(t, TransportAuto)
			if tc.cancel {
				cancelOnSixthSessionError(c, "ownsand data path session retired after an interrupted frame", cancel)
			}
			s := cp.handle(t, c)
			retire := retireInstalledSession(s)
			cp.p2pScript = func(n int) p2pAction {
				// A served session delivers a chunk before the six unserved retirements.
				if n == 1 {
					return p2pAction{endAfter: 1, reason: ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED}
				}
				return p2pAction{onRequest: retire}
			}
			var buf bytes.Buffer
			size, err := s.ReadFile(ctx, "/f", &buf)
			var dp *DataPathError
			var retired *errSessionRetired
			if tc.cancel {
				if !errors.Is(err, context.Canceled) || errors.As(err, &dp) {
					t.Fatalf("want the caller's cancellation, got %v", err)
				}
			} else if !errors.As(err, &dp) || !errors.As(err, &retired) {
				t.Fatalf("want a DataPathError caused by a session retirement, got %v", err)
			}
			if size != chunkSize || !bytes.Equal(buf.Bytes(), want[:chunkSize]) {
				t.Fatalf("want the first %d bytes, got %d bytes (%q)", chunkSize, size, buf.Bytes())
			}
			if got := cp.openSessionCount(); got != 7 {
				t.Fatalf("%d sessions, want 7 (one served session and six failures)", got)
			}
			checkReadRequests(t, cp, []int64{0, chunkSize, chunkSize, chunkSize, chunkSize, chunkSize, chunkSize})
			if got := s.Transport(); got != p2pTransport {
				t.Fatalf("transport %v, want peer-to-peer", got)
			}
		})
	}
}

// prefixWriter accepts at most accept bytes on its failing call, then returns
// err with the accepted count, as an io.Writer may (a short write with an
// error). Earlier calls accept everything.
type prefixWriter struct {
	buf         bytes.Buffer
	failOnCall  int
	accept      int
	err         error
	calls       int
	acceptedSum int
}

func (w *prefixWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls == w.failOnCall {
		n := min(w.accept, len(p))
		w.buf.Write(p[:n])
		w.acceptedSum += n
		return n, w.err
	}
	w.buf.Write(p)
	w.acceptedSum += len(p)
	return len(p), nil
}

func TestReadFileCallbackErrorCountsAcceptedPrefix(t *testing.T) {
	t.Parallel()
	writeErr := errors.New("writer full")
	for _, tr := range []Transport{TransportRelay, TransportPeerToPeer} {
		for _, accept := range []int{0, 3} {
			t.Run(fmt.Sprintf("%s/accept-%d", tr, accept), func(t *testing.T) {
				cp := newFakeCP(t)
				cp.agent.readChunk = 10
				want := randomBytes(t, 95)
				cp.agent.setFile("/f", want)
				s := cp.handle(t, cp.client(t, tr))
				// The writer takes the first chunk (10 bytes) and a strict
				// prefix of the second.
				w := &prefixWriter{failOnCall: 2, accept: accept, err: writeErr}
				size, err := s.ReadFile(context.Background(), "/f", w)
				if !errors.Is(err, writeErr) {
					t.Fatalf("want the writer's error, got %v", err)
				}
				var dp *DataPathError
				if errors.As(err, &dp) {
					t.Fatalf("callback error must not be wrapped: %v", err)
				}
				if wantSize := int64(10 + accept); size != wantSize || size != int64(w.acceptedSum) {
					t.Fatalf("returned %d bytes, writer accepted %d, want %d", size, w.acceptedSum, wantSize)
				}
				if !bytes.Equal(w.buf.Bytes(), want[:size]) {
					t.Fatal("writer content is not a prefix of the file")
				}
				if tr == TransportRelay {
					if n := cp.relayCount("ReadFile"); n != 1 {
						t.Fatalf("%d ReadFile calls, want 1: a callback error is not retried", n)
					}
				}
			})
		}
	}
}

// silentShortWriter violates the io.Writer contract on its failing call: it
// accepts a strict prefix and returns a nil error.
type silentShortWriter struct {
	buf        bytes.Buffer
	failOnCall int
	calls      int
}

func (w *silentShortWriter) Write(p []byte) (int, error) {
	w.calls++
	if w.calls == w.failOnCall {
		n := len(p) - 1
		w.buf.Write(p[:n])
		return n, nil
	}
	w.buf.Write(p)
	return len(p), nil
}

func TestReadFileShortWriteWithoutErrorFails(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportRelay, TransportPeerToPeer} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.readChunk = 10
			want := randomBytes(t, 95)
			cp.agent.setFile("/f", want)
			s := cp.handle(t, cp.client(t, tr))
			w := &silentShortWriter{failOnCall: 2}
			size, err := s.ReadFile(context.Background(), "/f", w)
			if !errors.Is(err, io.ErrShortWrite) {
				t.Fatalf("want io.ErrShortWrite, got %v", err)
			}
			var dp *DataPathError
			if errors.As(err, &dp) {
				t.Fatalf("callback error must not be wrapped: %v", err)
			}
			if size != 19 || int64(w.buf.Len()) != size || !bytes.Equal(w.buf.Bytes(), want[:size]) {
				t.Fatalf("returned %d bytes, writer accepted %d, want 19", size, w.buf.Len())
			}
			if tr == TransportRelay {
				if n := cp.relayCount("ReadFile"); n != 1 {
					t.Fatalf("%d ReadFile calls, want 1: a short write is not retried", n)
				}
			}
		})
	}
}

func TestReadFileCompleteChunksCountOnce(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportRelay, TransportPeerToPeer} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.readChunk = 10
			want := randomBytes(t, 95)
			cp.agent.setFile("/f", want)
			s := cp.handle(t, cp.client(t, tr))
			w := &prefixWriter{failOnCall: -1}
			size, err := s.ReadFile(context.Background(), "/f", w)
			if err != nil || size != int64(len(want)) || !bytes.Equal(w.buf.Bytes(), want) {
				t.Fatalf("read %d bytes: %v", size, err)
			}
		})
	}
}

func TestReadFileNotFoundIsVisible(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	for _, tr := range []Transport{TransportRelay, TransportPeerToPeer} {
		s := cp.handle(t, cp.client(t, tr))
		_, err := s.ReadFileBytes(context.Background(), "/missing")
		// Callers see the code through the public Connect error API on
		// both transports, not only through SDK internals.
		var dp *DataPathError
		if !errors.As(err, &dp) || connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("%v: want not_found, got %v", tr, err)
		}
		var ce *connect.Error
		if !errors.As(err, &ce) || ce.Code() != connect.CodeNotFound {
			t.Fatalf("%v: want a *connect.Error, got %v", tr, err)
		}
		if tr == TransportPeerToPeer {
			// The error frame's ErrorDetail is a Connect error detail, as
			// the control plane attaches it on the relay.
			var detail *ownsandv1.ErrorDetail
			for _, d := range ce.Details() {
				if v, derr := d.Value(); derr == nil {
					if ed, ok := v.(*ownsandv1.ErrorDetail); ok {
						detail = ed
					}
				}
			}
			if detail == nil || detail.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
				t.Fatalf("%v: want the ErrorDetail as a Connect detail, got %v", tr, ce.Details())
			}
		}
	}
}

// These fixtures send full-size chunks over WebRTC and assert exact
// attempt counts. The usual fast test deadline can force an unrelated
// fallback when the runner is slow to acknowledge a 1 MiB chunk.
const fullChunkWriteAttemptDeadline = 5 * time.Second

func TestWriteFileChunkedBothTransports(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			want := randomBytes(t, 2*datapath.MaxFileChunkSize+77)
			c := cp.client(t, tr)
			c.timing.writeAttemptDeadline = fullChunkWriteAttemptDeadline
			s := cp.handle(t, c)
			n, err := s.WriteFile(context.Background(), "/out", bytes.NewReader(want), WriteOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if n != int64(len(want)) || !bytes.Equal(must(cp.agent.file("/out")), want) {
				t.Fatalf("wrote %d bytes", n)
			}
			reqs := cp.agent.writeRequests()
			if len(reqs) != 3 {
				t.Fatalf("%d chunks, want 3", len(reqs))
			}
			for i, r := range reqs {
				if len(r.GetData()) > datapath.MaxFileChunkSize {
					t.Fatal("chunk above 1 MiB")
				}
				if (i == 0) != (r.GetPath() != "") {
					t.Fatal("only the first chunk carries the path")
				}
				if (i == 2) != (r.GetFinish() != nil) {
					t.Fatal("only the last chunk finishes")
				}
			}
		})
	}
}

func TestWriteFileRejectsAckWithWrongID(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			t.Run("empty first acknowledgement", func(t *testing.T) {
				cp := newFakeCP(t)
				cp.agent.mutateWriteReply = func(_ int, res *ownsandv1.WriteFileResponse) {
					res.WriteId = ""
				}
				s := cp.handle(t, cp.client(t, tr))
				var progress []int64
				n, err := s.WriteFile(context.Background(), "/out", strings.NewReader("hello"), WriteOptions{
					OnProgress: func(written int64) { progress = append(progress, written) },
				})
				reqs := checkWriteAttempts(t, cp, tr, 1)
				checkWriteAckError(t, err, reqs[0].GetWriteId())
				if n != 0 || len(progress) != 0 {
					t.Fatalf("acknowledged %d bytes with progress %v, want no acknowledgement", n, progress)
				}
				err = s.WriteFileBytes(context.Background(), "/bytes", []byte("hello"), WriteOptions{})
				reqs = checkWriteAttempts(t, cp, tr, 2)
				checkWriteAckError(t, err, reqs[1].GetWriteId())
			})
			t.Run("different ID after a valid chunk", func(t *testing.T) {
				cp := newFakeCP(t)
				otherID := mustID(t)
				cp.agent.mutateWriteReply = func(attempt int, res *ownsandv1.WriteFileResponse) {
					if attempt == 2 {
						res.WriteId = otherID
					}
				}
				c := cp.client(t, tr)
				c.timing.writeAttemptDeadline = fullChunkWriteAttemptDeadline
				s := cp.handle(t, c)
				var progress []int64
				data := make([]byte, 2*datapath.MaxFileChunkSize+7)
				n, err := s.WriteFile(context.Background(), "/out", bytes.NewReader(data), WriteOptions{
					OnProgress: func(written int64) { progress = append(progress, written) },
				})
				reqs := checkWriteAttempts(t, cp, tr, 2)
				checkWriteAckError(t, err, reqs[1].GetWriteId())
				if n != datapath.MaxFileChunkSize || !slices.Equal(progress, []int64{datapath.MaxFileChunkSize}) {
					t.Fatalf("acknowledged %d bytes with progress %v, want one acknowledged chunk", n, progress)
				}
			})
		})
	}
}

func TestWriteFileChecksRangeAfterMatchingAckID(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.mutateWriteReply = func(_ int, res *ownsandv1.WriteFileResponse) {
				res.Length++
			}
			s := cp.handle(t, cp.client(t, tr))
			n, err := s.WriteFile(context.Background(), "/out", strings.NewReader("hello"), WriteOptions{})
			reqs := checkWriteAttempts(t, cp, tr, 1)
			var dp *DataPathError
			if n != 0 || !errors.As(err, &dp) || dp.Operation != "write-file" || dp.OperationID != reqs[0].GetWriteId() ||
				!strings.Contains(dp.Err.Error(), "write result for offset") {
				t.Fatalf("WriteFile = (%d, %v), want no acknowledged bytes and a range error", n, err)
			}
		})
	}
}

func checkWriteAckError(t *testing.T, err error, writeID string) {
	t.Helper()
	var dp *DataPathError
	if !errors.As(err, &dp) || dp.Operation != "write-file" || dp.OperationID != writeID {
		t.Fatalf("error = %v, want a write data path error for %s", err, writeID)
	}
	if code := connect.CodeOf(err); code != connect.CodeInternal {
		t.Fatalf("error code = %v, want %v", code, connect.CodeInternal)
	}
}

func checkWriteAttempts(t *testing.T, cp *fakeCP, tr Transport, want int) []*ownsandv1.WriteFileRequest {
	t.Helper()
	reqs := cp.agent.writeRequests()
	wantRelayCalls := 0
	wantSessions := 1
	if tr == TransportRelay {
		wantRelayCalls = want
		wantSessions = 0
	}
	if relayCalls, sessions := cp.relayCount("WriteFile"), cp.openSessionCount(); len(reqs) != want || relayCalls != wantRelayCalls || sessions != wantSessions {
		t.Fatalf("got %d write requests, %d relay calls and %d peer sessions, want %d/%d/%d", len(reqs), relayCalls, sessions, want, wantRelayCalls, wantSessions)
	}
	return reqs
}

func TestWriteFileFinalSizeMismatch(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			cp.agent.writeSizeDelta = 3
			c := cp.client(t, tr)
			c.timing.writeAttemptDeadline = fullChunkWriteAttemptDeadline
			s := cp.handle(t, c)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			data := make([]byte, datapath.MaxFileChunkSize+7)
			var progress []int64
			n, err := s.WriteFile(ctx, "/stream", bytes.NewReader(data), WriteOptions{
				OnProgress: func(written int64) {
					progress = append(progress, written)
					if written == int64(len(data)) {
						cancel()
					}
				},
			})
			var dp *DataPathError
			if !errors.As(err, &dp) || dp.Operation != "write-file" {
				t.Fatalf("WriteFile error = %v, want a write data path error", err)
			}
			if n != int64(len(data)) || len(progress) != 2 || progress[0] != datapath.MaxFileChunkSize || progress[1] != n {
				t.Fatalf("acknowledged %d bytes with progress %v, want %d bytes over two chunks", n, progress, len(data))
			}
			err = s.WriteFileBytes(context.Background(), "/bytes", []byte("hello"), WriteOptions{})
			if !errors.As(err, &dp) || dp.Operation != "write-file" {
				t.Fatalf("WriteFileBytes error = %v, want a write data path error", err)
			}
			if got := len(cp.agent.writeRequests()); got != 3 {
				t.Fatalf("%d write requests, want 3 without retries", got)
			}
		})
	}
}

func TestWriteFileReturnsCancellationFromFinalProgress(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, tr))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var progress []int64
			n, err := s.WriteFile(ctx, "/out", strings.NewReader("hello"), WriteOptions{
				OnProgress: func(written int64) {
					progress = append(progress, written)
					cancel()
				},
			})
			if n != 5 || err != context.Canceled || !slices.Equal(progress, []int64{5}) {
				t.Fatalf("WriteFile = (%d, %v), progress %v, want (5, context.Canceled), progress [5]", n, err, progress)
			}
			req := checkWriteAttempts(t, cp, tr, 1)[0]
			if req.GetFinish().GetSizeBytes() != 5 || string(must(cp.agent.file("/out"))) != "hello" {
				t.Fatal("the acknowledged request did not finish the file")
			}
		})
	}
}

// countingReader counts Read calls and runs onRead, when set, with the call
// number before it serves the bytes.
type countingReader struct {
	r      io.Reader
	reads  int
	onRead func(n int)
}

func (c *countingReader) Read(p []byte) (int, error) {
	c.reads++
	if c.onRead != nil {
		c.onRead(c.reads)
	}
	return c.r.Read(p)
}

func TestWriteFileChecksClosedHandleBeforeReading(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportAuto, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, tr))
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			src := &countingReader{r: strings.NewReader("data")}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if n, err := s.WriteFile(ctx, "/out", src, WriteOptions{}); n != 0 || err != context.Canceled || src.reads != 0 {
				t.Fatalf("canceled WriteFile = (%d, %v), %d reads, want (0, context.Canceled) and no reads", n, err, src.reads)
			}
			n, err := s.WriteFile(context.Background(), "/out", src, WriteOptions{})
			if tr == TransportRelay {
				if n != 4 || err != nil || src.reads == 0 {
					t.Fatalf("forced-relay WriteFile = (%d, %v), %d reads, want (4, nil) with source reads", n, err, src.reads)
				}
				checkWriteAttempts(t, cp, tr, 1)
				return
			}
			if n != 0 || err != errHandleClosed || src.reads != 0 {
				t.Fatalf("closed WriteFile = (%d, %v), %d reads, want (0, errHandleClosed) and no reads", n, err, src.reads)
			}
			if cp.iceCallCount() != 0 || cp.openSessionCount() != 0 || len(cp.authRequests()) != 0 || cp.relayCount("WriteFile") != 0 || len(cp.agent.writeRequests()) != 0 {
				t.Fatal("the closed handle started a transport request")
			}
		})
	}
}

func TestWriteFileObservesCancellationBeforeReadingTheSource(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			chunk := datapath.MaxFileChunkSize
			t.Run("already canceled", func(t *testing.T) {
				cp := newFakeCP(t)
				s := cp.handle(t, cp.client(t, tr))
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				src := &countingReader{r: bytes.NewReader([]byte("data"))}
				n, err := s.WriteFile(ctx, "/out", src, WriteOptions{})
				if !errors.Is(err, context.Canceled) || n != 0 {
					t.Fatalf("got %d, %v, want 0 and context.Canceled", n, err)
				}
				if src.reads != 0 {
					t.Fatalf("source read %d times, want none", src.reads)
				}
				if got := len(cp.agent.writeRequests()); got != 0 {
					t.Fatalf("%d write requests reached the agent", got)
				}
			})
			t.Run("canceled before the read-ahead", func(t *testing.T) {
				cp := newFakeCP(t)
				s := cp.handle(t, cp.client(t, tr))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				src := &countingReader{r: bytes.NewReader(randomBytes(t, 3*chunk)), onRead: func(n int) {
					if n == 1 {
						cancel()
					}
				}}
				n, err := s.WriteFile(ctx, "/out", src, WriteOptions{})
				if !errors.Is(err, context.Canceled) || n != 0 {
					t.Fatalf("got %d, %v, want 0 and context.Canceled", n, err)
				}
				if src.reads != 1 {
					t.Fatalf("source read %d times, want only the first read", src.reads)
				}
			})
			t.Run("returns the acknowledged offset", func(t *testing.T) {
				cp := newFakeCP(t)
				s := cp.handle(t, cp.client(t, tr))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				src := &countingReader{r: bytes.NewReader(randomBytes(t, 3*chunk))}
				// Cancel once the first chunk is acknowledged, before the
				// loop reads the rest of the second chunk.
				n, err := s.WriteFile(ctx, "/out", src, WriteOptions{OnProgress: func(int64) { cancel() }})
				if !errors.Is(err, context.Canceled) || n != int64(chunk) {
					t.Fatalf("got %d, %v, want %d and context.Canceled", n, err, chunk)
				}
				if src.reads != 2 {
					t.Fatalf("source read %d times, want 2 (first chunk and one read-ahead)", src.reads)
				}
			})
		})
	}
}

// scriptedReader serves one scripted read per call. A read after the script
// returns the sentinel error errScriptedReaderExhausted so that an unexpected
// extra source call is visible.
type scriptedReader struct {
	steps []func(p []byte) (int, error)
	reads int
}

var errScriptedReaderExhausted = errors.New("scripted reader: unexpected extra read")

func (s *scriptedReader) Read(p []byte) (int, error) {
	i := s.reads
	s.reads++
	if i >= len(s.steps) {
		return 0, errScriptedReaderExhausted
	}
	return s.steps[i](p)
}

// fullChunk fills p with the byte b and reports a read that fills p.
func fullChunk(b byte) func(p []byte) (int, error) {
	return func(p []byte) (int, error) {
		for i := range p {
			p[i] = b
		}
		return len(p), nil
	}
}

func TestWriteFileSendsChunkAfterOneByteOfLookahead(t *testing.T) {
	t.Parallel()
	const chunk = datapath.MaxFileChunkSize
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			c := cp.client(t, tr)
			c.timing.writeAttemptDeadline = fullChunkWriteAttemptDeadline
			s := cp.handle(t, c)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			firstAck := make(chan struct{})
			src := &scriptedReader{steps: []func([]byte) (int, error){
				fullChunk('a'),
				func(p []byte) (int, error) { return copy(p, "b"), nil },
				func(p []byte) (int, error) {
					select {
					case <-firstAck:
						return copy(p, "cd"), io.EOF
					case <-ctx.Done():
						return 0, ctx.Err()
					}
				},
			}}
			var progress []int64
			n, err := s.WriteFile(ctx, "/out", src, WriteOptions{Mode: 0o600, OnProgress: func(written int64) {
				progress = append(progress, written)
				if len(progress) == 1 {
					close(firstAck)
				}
			}})
			if n != chunk+3 || err != nil || !slices.Equal(progress, []int64{chunk, chunk + 3}) {
				t.Fatalf("WriteFile = (%d, %v), progress %v, want %d bytes over two chunks", n, err, progress, chunk+3)
			}
			reqs := checkWriteAttempts(t, cp, tr, 2)
			first, last := reqs[0], reqs[1]
			if first.GetOffset() != 0 || len(first.GetData()) != chunk || first.GetFinish() != nil ||
				last.GetOffset() != chunk || string(last.GetData()) != "bcd" ||
				last.GetFinish().GetSizeBytes() != n || last.GetFinish().GetMode() != 0o600 ||
				first.GetWriteId() != last.GetWriteId() {
				t.Fatal("the upload did not preserve the acknowledged chunks and final request")
			}
			want := append(bytes.Repeat([]byte{'a'}, chunk), "bcd"...)
			if !bytes.Equal(must(cp.agent.file("/out")), want) {
				t.Fatal("file content differs")
			}
		})
	}
}

func TestWriteFileObservesCancellationInsideAChunkFill(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			t.Run("partial first read", func(t *testing.T) {
				cp := newFakeCP(t)
				s := cp.handle(t, cp.client(t, tr))
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				src := &scriptedReader{steps: []func([]byte) (int, error){
					func(p []byte) (int, error) { p[0] = 'x'; cancel(); return 1, nil },
				}}
				n, err := s.WriteFile(ctx, "/out", src, WriteOptions{})
				if !errors.Is(err, context.Canceled) || n != 0 {
					t.Fatalf("got %d, %v, want 0 and context.Canceled", n, err)
				}
				if src.reads != 1 {
					t.Fatalf("source read %d times, want 1", src.reads)
				}
				if got := len(cp.agent.writeRequests()); got != 0 {
					t.Fatalf("%d write requests reached the agent", got)
				}
			})
			t.Run("partial read after an acknowledged chunk", func(t *testing.T) {
				cp := newFakeCP(t)
				c := cp.client(t, tr)
				c.timing.writeAttemptDeadline = fullChunkWriteAttemptDeadline
				s := cp.handle(t, c)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				src := &scriptedReader{steps: []func([]byte) (int, error){
					fullChunk('a'),
					fullChunk('b'),
					func(p []byte) (int, error) { p[0] = 'c'; cancel(); return 1, nil },
				}}
				n, err := s.WriteFile(ctx, "/out", src, WriteOptions{})
				if !errors.Is(err, context.Canceled) || n != int64(datapath.MaxFileChunkSize) {
					t.Fatalf("got %d, %v, want %d and context.Canceled", n, err, datapath.MaxFileChunkSize)
				}
				if src.reads != 3 {
					t.Fatalf("source read %d times, want 3", src.reads)
				}
				reqs := cp.agent.writeRequests()
				if len(reqs) != 1 || reqs[0].GetFinish() != nil {
					t.Fatalf("got %d write requests, want one nonfinal chunk", len(reqs))
				}
			})
			t.Run("short reads without cancellation upload everything", func(t *testing.T) {
				cp := newFakeCP(t)
				s := cp.handle(t, cp.client(t, tr))
				want := randomBytes(t, 3*datapath.MaxFileChunkSize/2)
				// iotest.OneByteReader-style behavior at a larger step: every
				// Read returns at most 4096 bytes.
				src := &shortReader{r: bytes.NewReader(want), max: 4096}
				n, err := s.WriteFile(context.Background(), "/out", src, WriteOptions{})
				if err != nil || n != int64(len(want)) {
					t.Fatalf("got %d, %v, want %d and no error", n, err, len(want))
				}
				got, ok := cp.agent.file("/out")
				if !ok {
					t.Fatal("agent has no committed /out file")
				}
				if !bytes.Equal(got, want) {
					t.Fatalf("committed %d bytes differ from the %d source bytes", len(got), len(want))
				}
			})
		})
	}
}

// shortReader returns at most max bytes per Read.
type shortReader struct {
	r   io.Reader
	max int
}

func (s *shortReader) Read(p []byte) (int, error) {
	if len(p) > s.max {
		p = p[:s.max]
	}
	return s.r.Read(p)
}

func TestWriteFileRejectsOutOfRangeModeBeforeUpload(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, tr))
			for _, call := range []func() error{
				func() error {
					_, err := s.WriteFile(context.Background(), "/out", bytes.NewReader([]byte("x")), WriteOptions{Mode: 0o10000})
					return err
				},
				func() error {
					return s.WriteFileBytes(context.Background(), "/out", nil, WriteOptions{Mode: 0o10000})
				},
			} {
				err := call()
				if !validate.IsValidationError(err) || !strings.Contains(err.Error(), "finish.mode") {
					t.Fatalf("got %v, want a validation error for finish.mode", err)
				}
			}
			if n := len(cp.agent.writeRequests()); n != 0 {
				t.Fatalf("%d write requests reached the agent", n)
			}
			if n := cp.relayCount("WriteFile") + len(cp.authRequests()); n != 0 {
				t.Fatalf("%d relay calls or grants for a rejected write", n)
			}
		})
	}
}

func TestWriteFileModeLimit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		mode uint32
		want uint32
	}{{"default", 0, 0o644}, {"maximum", 0o7777, 0o7777}} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, TransportRelay))
			if err := s.WriteFileBytes(context.Background(), "/m", []byte("x"), WriteOptions{Mode: tc.mode}); err != nil {
				t.Fatal(err)
			}
			reqs := cp.agent.writeRequests()
			if got := reqs[len(reqs)-1].GetFinish().GetMode(); got != tc.want {
				t.Fatalf("finish mode %#o, want %#o", got, tc.want)
			}
		})
	}
}

// truncatedReader yields data and then err, in one Read call per piece.
type truncatedReader struct {
	data []byte
	err  error
}

func (r *truncatedReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, r.err
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

// dataWithEOFReader yields data in one Read call per piece and returns io.EOF
// together with the final piece, as io.Reader permits.
type dataWithEOFReader struct {
	data []byte
}

func (r *dataWithEOFReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		return n, io.EOF
	}
	return n, nil
}

func TestWriteFileSourceEnd(t *testing.T) {
	t.Parallel()
	chunk := datapath.MaxFileChunkSize
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		for _, size := range []int{10, chunk, chunk + 10, 2 * chunk} {
			t.Run(fmt.Sprintf("%s/%d", tr, size), func(t *testing.T) {
				cp := newFakeCP(t)
				s := cp.handle(t, cp.client(t, tr))
				data := randomBytes(t, size)
				n, err := s.WriteFile(context.Background(), "/trunc", &truncatedReader{data: data, err: io.ErrUnexpectedEOF}, WriteOptions{})
				if want := int64((size - 1) / chunk * chunk); err != io.ErrUnexpectedEOF || n != want {
					t.Fatalf("truncated WriteFile = (%d, %v), want (%d, io.ErrUnexpectedEOF)", n, err, want)
				}
				for _, r := range cp.agent.writeRequests() {
					if r.GetFinish() != nil {
						t.Fatalf("size %d: finish sent for a truncated source", size)
					}
				}
				if _, ok := cp.agent.file("/trunc"); ok {
					t.Fatalf("size %d: file written", size)
				}

				// A clean end of a short stream finishes with exactly those bytes,
				// whether io.EOF arrives on its own read or with the final data.
				for _, variant := range []struct {
					name   string
					path   string
					reader io.Reader
				}{
					{"EOF on its own read", "/clean", &truncatedReader{data: data, err: io.EOF}},
					{"EOF with the final data", "/clean-with-data", &dataWithEOFReader{data: bytes.Clone(data)}},
				} {
					before := len(cp.agent.writeRequests())
					n, err = s.WriteFile(context.Background(), variant.path, variant.reader, WriteOptions{})
					if err != nil || n != int64(size) || !bytes.Equal(must(cp.agent.file(variant.path)), data) {
						t.Fatalf("size %d, %s: clean EOF wrote %d bytes, err %v", size, variant.name, n, err)
					}
					// Judge only the requests of the clean write. A late request of the
					// truncated write or an idempotent retry of one chunk must not change
					// the count, so group by write ID and count distinct offsets.
					all := cp.agent.writeRequests()
					if before > len(all) {
						before = len(all)
					}
					var finishID string
					for _, r := range all[before:] {
						if r.GetFinish() != nil {
							finishID = r.GetWriteId()
						}
					}
					offsets := make(map[int64]*ownsandv1.WriteFileRequest)
					for _, r := range all[before:] {
						if r.GetWriteId() == finishID {
							offsets[r.GetOffset()] = r
						}
					}
					want := (size + chunk - 1) / chunk
					last := offsets[int64((want-1)*chunk)]
					if finishID == "" || len(offsets) != want || last == nil || last.GetFinish().GetSizeBytes() != n {
						var got []string
						for _, r := range all[before:] {
							got = append(got, fmt.Sprintf("{id=%s offset=%d len=%d finish=%t}", r.GetWriteId(), r.GetOffset(), len(r.GetData()), r.GetFinish() != nil))
						}
						t.Fatalf("expected %d distinct chunks with finish on the last data request, got %d requests: %s", want, len(got), strings.Join(got, " "))
					}
				}
			})
		}
	}
}

func TestWriteFileLookaheadCanReturnDataWithAnError(t *testing.T) {
	t.Parallel()
	const chunk = datapath.MaxFileChunkSize
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		for _, tc := range []struct {
			name string
			err  error
		}{
			{"clean EOF", io.EOF},
			{"unexpected EOF", io.ErrUnexpectedEOF},
		} {
			t.Run(tr.String()+"/"+tc.name, func(t *testing.T) {
				cp := newFakeCP(t)
				c := cp.client(t, tr)
				c.timing.writeAttemptDeadline = fullChunkWriteAttemptDeadline
				s := cp.handle(t, c)
				src := &scriptedReader{steps: []func([]byte) (int, error){
					fullChunk('a'),
					func(p []byte) (int, error) { return copy(p, "b"), tc.err },
				}}
				n, err := s.WriteFile(context.Background(), "/out", src, WriteOptions{})
				if tc.err == io.EOF {
					if n != chunk+1 || err != nil || src.reads != 2 {
						t.Fatalf("WriteFile = (%d, %v), %d reads, want (%d, nil) and 2 reads", n, err, src.reads, chunk+1)
					}
					reqs := checkWriteAttempts(t, cp, tr, 2)
					if reqs[0].GetFinish() != nil || string(reqs[1].GetData()) != "b" || reqs[1].GetFinish().GetSizeBytes() != n {
						t.Fatal("the lookahead byte did not finish the upload")
					}
					// The leading chunk must carry exactly the full 'a' chunk, so an
					// early carry of the lookahead byte cannot alter its first byte.
					if !bytes.Equal(reqs[0].GetData(), bytes.Repeat([]byte{'a'}, chunk)) {
						t.Fatalf("the leading chunk is not %d bytes of 'a' (len %d)", chunk, len(reqs[0].GetData()))
					}
				} else {
					if n != 0 || err != tc.err || src.reads != 2 {
						t.Fatalf("WriteFile = (%d, %v), %d reads, want (0, %v) and 2 reads", n, err, src.reads, tc.err)
					}
					if len(cp.agent.writeRequests()) != 0 || cp.openSessionCount() != 0 || len(cp.authRequests()) != 0 {
						t.Fatal("the upload started after a lookahead error")
					}
				}
			})
		}
	}
}

func TestWriteEmptyFile(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, tr))
			n, err := s.WriteFile(context.Background(), "/empty", bytes.NewReader(nil), WriteOptions{Mode: 0o600})
			if err != nil || n != 0 {
				t.Fatalf("WriteFile = (%d, %v), want (0, nil)", n, err)
			}
			if f, ok := cp.agent.file("/empty"); !ok || len(f) != 0 {
				t.Fatal("empty file not written")
			}
		})
	}
}

func TestFakeWriteCompletedFinishReplay(t *testing.T) {
	t.Parallel()
	agent := newFakeAgent()
	agent.writeSizeDelta = 1
	const path = "/w"
	first := &ownsandv1.WriteFileRequest{WriteId: mustID(t), Path: path, Data: []byte("a")}
	grantDigest := relaybinding.WriteFileDigest(first)
	if _, err := agent.write(first, grantDigest); err != nil {
		t.Fatal(err)
	}
	finish := &ownsandv1.WriteFileRequest{
		WriteId: first.GetWriteId(),
		Offset:  1,
		Data:    []byte("b"),
		Finish:  &ownsandv1.WriteFileFinish{SizeBytes: 2, Mode: 0o644},
	}
	initial, err := agent.write(finish, grantDigest)
	want := &ownsandv1.WriteFileResponse{
		WriteId: first.GetWriteId(), Offset: 1, Length: 1, Finished: true, SizeBytes: 3,
	}
	if err != nil || !proto.Equal(initial, want) {
		t.Fatalf("finish = (%v, %v), want (%v, nil)", initial, err, want)
	}

	for _, tc := range []struct {
		name   string
		change func(*ownsandv1.WriteFileRequest)
	}{
		{"size", func(req *ownsandv1.WriteFileRequest) { req.Finish.SizeBytes = 3 }},
		{"mode", func(req *ownsandv1.WriteFileRequest) { req.Finish.Mode = 0o600 }},
		{"offset", func(req *ownsandv1.WriteFileRequest) { req.Offset = 0 }},
		{"data", func(req *ownsandv1.WriteFileRequest) { req.Data[0] = 'c' }},
		{"missing finish", func(req *ownsandv1.WriteFileRequest) { req.Finish = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			retry := proto.CloneOf(finish)
			tc.change(retry)
			got, err := agent.write(retry, grantDigest)
			if got != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Fatalf("changed retry = (%v, %v), want (nil, failed_precondition)", got, err)
			}
			if data, _ := agent.file(path); string(data) != "ab" {
				t.Fatalf("file after changed retry = %q, want ab", data)
			}
		})
	}

	wrongGrant := bytes.Clone(grantDigest)
	wrongGrant[0] ^= 1
	noFinish := proto.CloneOf(finish)
	noFinish.Finish = nil
	if got, err := agent.write(noFinish, wrongGrant); got != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("retry with wrong grant = (%v, %v), want (nil, permission_denied)", got, err)
	}

	agent.setFile(path, []byte("replacement"))
	replayed, err := agent.write(proto.CloneOf(finish), grantDigest)
	if err != nil || !proto.Equal(replayed, want) {
		t.Fatalf("identical retry = (%v, %v), want (%v, nil)", replayed, err, want)
	}
	if data, _ := agent.file(path); string(data) != "replacement" {
		t.Fatalf("file after identical retry = %q, want replacement", data)
	}
}

func TestWriteFileRetriesAfterLostFinishReply(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.relayScript = func(method string, n int) relayAction {
		if method == "WriteFile" && n == 1 {
			return relayAction{abortAfter: 1}
		}
		return relayAction{}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	const path = "/w"
	if err := s.WriteFileBytes(context.Background(), path, []byte("ab"), WriteOptions{Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	reqs := cp.agent.writeRequests()
	if len(reqs) != 2 {
		t.Fatalf("got %d write requests, want 2", len(reqs))
	}
	first := reqs[0]
	if first.GetWriteId() == "" || first.GetOffset() != 0 || string(first.GetData()) != "ab" ||
		!proto.Equal(first.GetFinish(), &ownsandv1.WriteFileFinish{SizeBytes: 2, Mode: 0o644}) {
		t.Fatalf("first request = %v, want a single finishing chunk", first)
	}
	if !proto.Equal(reqs[1], first) {
		t.Fatalf("retry = %v, want %v", reqs[1], first)
	}
	if data, _ := cp.agent.file(path); string(data) != "ab" {
		t.Fatalf("written file = %q, want ab", data)
	}
}

func TestFakeWriteOverlap(t *testing.T) {
	t.Parallel()
	type chunk struct {
		offset   int64
		data     string
		finish   bool
		conflict bool
	}
	for _, tc := range []struct {
		name   string
		chunks []chunk
		want   string
	}{
		{
			name: "exact replay and conflicts",
			chunks: []chunk{
				{offset: 0, data: "abc"},
				{offset: 0, data: "abc"},
				{offset: 0, data: "aXc", conflict: true},
				{offset: 1, data: "XY", finish: true, conflict: true},
			},
			want: "abc",
		},
		{
			name: "matching partial overlap",
			chunks: []chunk{
				{offset: 0, data: "ab"},
				{offset: 1, data: "bc"},
			},
			want: "abc",
		},
		{
			name: "fill a gap",
			chunks: []chunk{
				{offset: 2, data: "c"},
				{offset: 0, data: "ab"},
			},
			want: "abc",
		},
		{
			name: "conflict in a later range",
			chunks: []chunk{
				{offset: 0, data: "ab"},
				{offset: 4, data: "e"},
				{offset: 1, data: "bcdXf", conflict: true},
				// The replacement differs from the rejected request's valid
				// prefix ("cd"), so it only succeeds when the rejected chunk
				// staged nothing.
				{offset: 2, data: "gh"},
			},
			want: "abghe",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := newFakeAgent()
			writeID := mustID(t)
			path := "/out"
			size := int64(len(tc.want))
			for i, c := range tc.chunks {
				req := &ownsandv1.WriteFileRequest{WriteId: writeID, Offset: c.offset, Data: []byte(c.data)}
				if i == 0 {
					req.Path = path
				}
				if c.finish {
					req.Finish = &ownsandv1.WriteFileFinish{SizeBytes: size}
				}
				res, err := agent.write(req, nil)
				if c.conflict {
					if connect.CodeOf(err) != connect.CodeFailedPrecondition || res != nil {
						t.Fatalf("chunk %d: got (%v, %v), want failed_precondition", i, res, err)
					}
					if _, ok := agent.file(path); ok {
						t.Fatalf("chunk %d published the destination", i)
					}
					continue
				}
				if err != nil || res == nil || res.GetOffset() != c.offset || res.GetLength() != int64(len(c.data)) || res.GetFinished() {
					t.Fatalf("chunk %d: unexpected acknowledgment (%v, %v)", i, res, err)
				}
			}
			req := &ownsandv1.WriteFileRequest{
				WriteId: writeID,
				Offset:  size,
				Finish:  &ownsandv1.WriteFileFinish{SizeBytes: size},
			}
			res, err := agent.write(req, nil)
			if err != nil || !res.GetFinished() || res.GetSizeBytes() != size {
				t.Fatalf("finish: unexpected acknowledgment (%v, %v)", res, err)
			}
			if data, ok := agent.file(path); !ok || string(data) != tc.want {
				t.Fatalf("destination = %q, want %q", data, tc.want)
			}
		})
	}
}

func TestWriteFileRetries(t *testing.T) {
	t.Parallel()
	cases := map[string]func(n int) relayAction{
		"deadline exceeded": func(n int) relayAction {
			if n == 2 {
				return relayAction{err: connect.NewError(connect.CodeDeadlineExceeded, errors.New("call limit"))}
			}
			return relayAction{}
		},
		"lost response": func(n int) relayAction {
			if n == 1 {
				return relayAction{abortAfter: 1}
			}
			return relayAction{}
		},
		"no response before the SDK deadline": func(n int) relayAction {
			if n == 1 {
				return relayAction{delay: 800 * time.Millisecond}
			}
			return relayAction{}
		},
		"agent capacity": func(n int) relayAction {
			if n <= 2 {
				return relayAction{err: connect.NewError(connect.CodeResourceExhausted, errors.New("capacity"))}
			}
			return relayAction{}
		},
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.relayScript = func(_ string, n int) relayAction { return script(n) }
			want := randomBytes(t, datapath.MaxFileChunkSize+10)
			s := cp.handle(t, cp.client(t, TransportRelay))
			if err := s.WriteFileBytes(context.Background(), "/w", want, WriteOptions{}); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(must(cp.agent.file("/w")), want) {
				t.Fatal("content differs")
			}
			ids := map[string]bool{}
			for _, r := range cp.agent.writeRequests() {
				ids[r.GetWriteId()] = true
			}
			if len(ids) != 1 {
				t.Fatal("retries must keep the write_id")
			}
		})
	}
}

// writeRetryFixture opens one FileWrite on a relay-only client and returns the
// pieces that a test needs to drive writeOp directly.
func writeRetryFixture(t *testing.T, cp *fakeCP, window time.Duration) (*FileWrite, *ownsandv1.WriteFileRequest) {
	t.Helper()
	c := recoveryDeadlineClient(t, cp, window)
	s := cp.handle(t, c)
	fw, err := s.OpenFileWrite(FileWriteParams{WriteID: mustID(t), Path: "/w"})
	if err != nil {
		t.Fatal(err)
	}
	req := &ownsandv1.WriteFileRequest{OrganizationId: s.org, SandboxId: s.id, WriteId: fw.op.id, Data: []byte("data"), Path: fw.path, BindingSalt: fw.salt, Finish: &ownsandv1.WriteFileFinish{SizeBytes: 4, Mode: 0o644}}
	return fw, req
}

func TestWriteFileRelayAttemptStartsNoRetryAfterRecoveryWindow(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	fw, req := writeRetryFixture(t, cp, testTiming().recoveryWindow)
	// A valid grant makes ensure succeed without a renewal, so the window
	// state alone decides whether the attempt starts.
	if err := fw.op.grant.authorize(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	const window = 50 * time.Millisecond
	last := connect.NewError(connect.CodeUnavailable, errors.New("agent unavailable"))
	rec := newRecovery(window)
	rec.fail(last)
	time.Sleep(2 * window)
	res, authErr, err := fw.op.relayAttempt(context.Background(), req, rec)
	if res != nil || !authErr || !errors.Is(err, errRecoveryDeadline) || !errors.Is(err, last) {
		t.Fatalf("want a terminal errRecoveryDeadline that wraps the last failure, got res=%v authErr=%v err=%v", res, authErr, err)
	}
	// send maps a terminal result through dpErr while the caller context is
	// active; the caller's own context error keeps precedence there.
	var dp *DataPathError
	if wrapped := fw.op.dpErr(err); !errors.As(wrapped, &dp) || !errors.Is(wrapped, errRecoveryDeadline) || !errors.Is(wrapped, last) {
		t.Fatalf("want a DataPathError that wraps errRecoveryDeadline and the last failure, got %v", wrapped)
	}
	if n := cp.relayCount("WriteFile"); n != 0 {
		t.Fatalf("%d WriteFile calls after the window ended, want 0", n)
	}
	if n := len(cp.authRequests()); n != 1 {
		t.Fatalf("%d AuthorizeRelay calls, want 1 initial authorization", n)
	}
}

func TestWriteFileRelayAttemptStartsInitialWriteWithInactiveWindow(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	fw, req := writeRetryFixture(t, cp, 300*time.Millisecond)
	// A window that never started is not part of a recovery, however much
	// time has passed since it was created.
	rec := newRecovery(10 * time.Millisecond)
	time.Sleep(30 * time.Millisecond)
	res, authErr, err := fw.op.relayAttempt(context.Background(), req, rec)
	if err != nil || authErr || res == nil {
		t.Fatalf("initial attempt: res=%v authErr=%v err=%v", res, authErr, err)
	}
	if n := cp.relayCount("WriteFile"); n != 1 {
		t.Fatalf("%d WriteFile calls, want 1", n)
	}
}

func TestWriteFileRetryStartedBeforeDeadlineMayFinishAfterIt(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.relayScript = func(_ string, n int) relayAction {
		switch n {
		case 1:
			return relayAction{err: connect.NewError(connect.CodeUnavailable, errors.New("agent unavailable"))}
		case 2:
			// The retry starts inside the window and answers after it.
			return relayAction{delay: 400 * time.Millisecond}
		}
		return relayAction{}
	}
	c := recoveryDeadlineClient(t, cp, 150*time.Millisecond)
	// Keep the per-attempt deadline well above the 400ms scripted delay so a
	// loaded host cannot push the answer past the attempt deadline; this test
	// covers only the recovery window.
	c.timing.writeAttemptDeadline = 2 * time.Second
	s := cp.handle(t, c)
	if err := s.WriteFileBytes(context.Background(), "/w", []byte("data"), WriteOptions{}); err != nil {
		t.Fatalf("a retry that started in time must finish: %v", err)
	}
	if n := cp.relayCount("WriteFile"); n != 2 {
		t.Fatalf("%d WriteFile calls, want 2", n)
	}
	// The first attempt fails at the relay before the agent sees it, so the
	// relay entry point is where both attempts' write IDs are visible.
	ids := cp.relayWriteIDsSeen()
	if len(ids) != 2 {
		t.Fatalf("relay saw %d WriteFile requests, want 2: %q", len(ids), ids)
	}
	if ids[0] == "" {
		t.Fatal("the first attempt must carry a write_id")
	}
	if ids[1] != ids[0] {
		t.Fatalf("the retry must keep the write_id: first %q, retry %q", ids[0], ids[1])
	}
	if string(must(cp.agent.file("/w"))) != "data" {
		t.Fatal("content differs")
	}
}

func TestWriteFilePeerRetryRecoveryWindow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		endSession      bool
		waitForExpiry   bool
		holdReplacement bool
		cancelCaller    bool
		wantSessions    int
		wantWrites      int
	}{
		{name: "session ends after expiry", endSession: true, waitForExpiry: true, wantSessions: 1, wantWrites: 2},
		{name: "replacement setup crosses expiry", endSession: true, holdReplacement: true, wantSessions: 2, wantWrites: 2},
		{name: "replacement sends in time", endSession: true, wantSessions: 2, wantWrites: 3},
		{name: "timely retry acknowledges after expiry", waitForExpiry: true, wantSessions: 1, wantWrites: 2},
		{name: "caller cancels after expiry", endSession: true, waitForExpiry: true, cancelCaller: true, wantSessions: 1, wantWrites: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const window = 750 * time.Millisecond
			cp := newFakeCP(t)
			c := cp.client(t, TransportPeerToPeer)
			c.timing.recoveryWindow = window
			c.timing.writeAttemptDeadline = 2 * time.Second
			c.timing.p2pOpenTimeout = 5 * time.Second
			s := cp.handle(t, c)
			waitCtx, stop := context.WithTimeout(t.Context(), 15*time.Second)
			defer stop()
			retryReply := make(chan struct{})
			lostReply := make(chan struct{})
			cp.p2pScript = func(n int) p2pAction {
				switch n {
				case 1:
					return p2pAction{writeReplyGate: lostReply}
				case 2:
					return p2pAction{
						writeReplyGate: retryReply,
						endNow:         tc.endSession,
						reason:         ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED,
					}
				default:
					return p2pAction{}
				}
			}
			initial, err := s.dp.route(waitCtx)
			if err != nil || initial == nil {
				t.Fatalf("initial peer setup: session=%v err=%v", initial, err)
			}

			if tc.holdReplacement {
				cp.mu.Lock()
				cp.openGate = make(chan struct{})
				cp.mu.Unlock()
			}

			ctx, cancel := context.WithCancel(waitCtx)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- s.WriteFileBytes(ctx, "/w", []byte("data"), WriteOptions{})
			}()
			worker := requireReady(t, waitCtx, "the retry reaching the peer", func() bool {
				return len(cp.agent.writeRequests()) >= 2
			}, done)
			// The first attempt timed out before the retry reached the peer.
			// Waiting a full window from receipt therefore passes the recovery
			// deadline while the retry can still accept a response.
			afterExpiry := time.Now().Add(window)
			if tc.waitForExpiry {
				time.Sleep(time.Until(afterExpiry))
			}
			if tc.cancelCaller {
				cancel()
			}
			close(retryReply)
			if tc.holdReplacement {
				worker = requireReady(t, waitCtx, "the replacement OpenSession reaching its gate", func() bool {
					return cp.openSessionCount() >= 2
				}, worker)
				time.Sleep(time.Until(afterExpiry))
				close(cp.openGate)
			}

			err = requireWorker(t, waitCtx, "after the peer reply or session end", worker)
			reqs := cp.agent.writeRequests()
			if n := cp.openSessionCount(); n != tc.wantSessions {
				t.Errorf("opened %d peer sessions, want %d", n, tc.wantSessions)
			}
			if len(reqs) != tc.wantWrites {
				t.Errorf("peer received %d writes, want %d", len(reqs), tc.wantWrites)
			}
			for _, req := range reqs[1:] {
				if !proto.Equal(req, reqs[0]) {
					t.Error("peer retry changed the write request")
				}
			}
			if tc.holdReplacement {
				if replacement := s.installedSession(); replacement == nil || replacement == initial || replacement.isDone() {
					t.Error("the replacement session did not finish setup")
				}
			}
			switch {
			case tc.cancelCaller:
				if err != context.Canceled {
					t.Fatalf("write returned %v, want caller cancellation", err)
				}
			case tc.holdReplacement || (tc.endSession && tc.waitForExpiry):
				var dp *DataPathError
				if ctx.Err() != nil || !errors.As(err, &dp) || dp.Operation != "write-file" ||
					dp.OperationID != reqs[0].GetWriteId() || !errors.Is(err, errRecoveryDeadline) || !errors.Is(err, errAttemptDeadline) {
					t.Fatalf("write returned %v with caller error %v, want a write DataPathError wrapping both deadlines", err, ctx.Err())
				}
			default:
				if err != nil {
					t.Fatalf("write did not accept the acknowledgement: %v", err)
				}
				if file, _ := cp.agent.file("/w"); string(file) != "data" {
					t.Errorf("destination = %q, want data", file)
				}
			}
			t.Logf("peer sessions=%d, write requests=%d, result=%v", cp.openSessionCount(), len(reqs), err)
		})
	}
}

func TestWriteFilePeerSessionEndsWithInactiveRecoveryWindow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		ends  int
		wants int
	}{
		{name: "continues after session end", ends: 1, wants: 2},
		{name: "stops after six session errors", ends: 6, wants: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			cp.p2pScript = func(n int) p2pAction {
				return p2pAction{endNow: n <= tc.ends, reason: ownsandv1.SessionEndReason_SESSION_END_REASON_EXPIRED}
			}
			c := cp.client(t, TransportPeerToPeer)
			c.timing.recoveryWindow = time.Nanosecond
			s := cp.handle(t, c)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			err := s.WriteFileBytes(ctx, "/w", []byte("data"), WriteOptions{})
			if tc.ends < tc.wants {
				if err != nil {
					t.Fatalf("write did not continue with an inactive window: %v", err)
				}
			} else {
				var ended *errSessionEnded
				if !errors.As(err, &ended) || errors.Is(err, errRecoveryDeadline) {
					t.Fatalf("write returned %v, want the sixth session error", err)
				}
			}
			if opens, writes := cp.openSessionCount(), len(cp.agent.writeRequests()); opens != tc.wants || writes != tc.wants {
				t.Fatalf("opened %d peer sessions and sent %d writes, want %d each", opens, writes, tc.wants)
			}
			t.Logf("peer sessions=%d, write requests=%d, result=%v", cp.openSessionCount(), len(cp.agent.writeRequests()), err)
		})
	}
}

func TestWriteFileRenewsGrantBeforeChunk(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	// The grant would expire during the next call (write call limit plus
	// 30 seconds, scaled), so each chunk renews it first.
	cp.expiresIn = 550 * time.Millisecond
	want := randomBytes(t, 2*datapath.MaxFileChunkSize+1)
	s := cp.handle(t, cp.client(t, TransportRelay))
	if err := s.WriteFileBytes(context.Background(), "/w", want, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	auths := cp.authRequests()
	if len(auths) != 3 {
		t.Fatalf("%d authorizations, want one per chunk", len(auths))
	}
	for _, a := range auths[1:] {
		if a.ReplacesGrantId == nil {
			t.Fatal("renewal without replaces_grant_id")
		}
	}
}

func TestWriteFileRenewsAfterIdleGrant(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	c := cp.client(t, TransportRelay)
	c.timing.grantIdle = 150 * time.Millisecond
	s := cp.handle(t, c)
	// A slow reader: the pause before the second chunk is longer than the
	// agent's idle release time.
	r := &slowReader{data: randomBytes(t, 2*datapath.MaxFileChunkSize+5), pauseAt: 2 * datapath.MaxFileChunkSize, pause: 300 * time.Millisecond}
	if _, err := s.WriteFile(context.Background(), "/w", r, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := len(cp.authRequests()); n < 2 {
		t.Fatalf("%d authorizations; an idle grant must be renewed", n)
	}
}

type slowReader struct {
	data    []byte
	off     int
	pauseAt int
	pause   time.Duration
	paused  bool
}

func (r *slowReader) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	if r.off >= r.pauseAt && !r.paused {
		r.paused = true
		time.Sleep(r.pause)
	}
	end := len(r.data)
	if r.off < r.pauseAt {
		end = r.pauseAt
	}
	n := copy(p, r.data[r.off:end])
	r.off += n
	return n, nil
}

func TestWriteFileContinuesOnRelayAfterChannelFailure(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.p2pScript = func(n int) p2pAction {
		if n == 2 {
			return p2pAction{failAfter: 1}
		}
		return p2pAction{}
	}
	want := randomBytes(t, 2*datapath.MaxFileChunkSize)
	c := cp.client(t, TransportAuto)
	c.timing.writeAttemptDeadline = fullChunkWriteAttemptDeadline
	s := cp.handle(t, c)
	if err := s.WriteFileBytes(context.Background(), "/w", want, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(must(cp.agent.file("/w")), want) {
		t.Fatal("content differs")
	}
	if cp.relayCount("WriteFile") != 1 {
		t.Fatalf("%d relay chunks, want the unacknowledged one", cp.relayCount("WriteFile"))
	}
}

func must(b []byte, _ bool) []byte { return b }

// lateEOFReader returns one full chunk at once and then waits before it
// reports the end of input, so the lookahead of WriteFile delays the first
// send by that long.
type lateEOFReader struct {
	data            []byte
	off             int
	delay           time.Duration
	readCompletedAt time.Time
}

func (r *lateEOFReader) Read(p []byte) (int, error) {
	if r.off >= len(r.data) {
		time.Sleep(r.delay)
		r.readCompletedAt = time.Now()
		return 0, io.EOF
	}
	n := copy(p, r.data[r.off:])
	r.off += n
	return n, nil
}

// firstByteDelayReader waits before it returns its first byte.
type firstByteDelayReader struct {
	data            []byte
	off             int
	delay           time.Duration
	readCompletedAt time.Time
}

func (r *firstByteDelayReader) Read(p []byte) (int, error) {
	if r.readCompletedAt.IsZero() {
		time.Sleep(r.delay)
		r.readCompletedAt = time.Now()
	}
	if r.off >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.off:])
	r.off += n
	return n, nil
}

// TestWriteFileGeneratesWriteIDWhenFirstRequestIsReady checks that the
// write_id is created after chunk 1 and its lookahead are read, so a slow
// source does not age the UUID v7 timestamp before the first send.
func TestWriteFileGeneratesWriteIDWhenFirstRequestIsReady(t *testing.T) {
	t.Parallel()
	const delay = 1500 * time.Millisecond
	cases := map[string]func() (io.Reader, *time.Time){
		"slow first byte": func() (io.Reader, *time.Time) {
			r := &firstByteDelayReader{data: []byte("hello"), delay: delay}
			return r, &r.readCompletedAt
		},
		"full chunk then late end of input": func() (io.Reader, *time.Time) {
			r := &lateEOFReader{data: make([]byte, datapath.MaxFileChunkSize), delay: delay}
			return r, &r.readCompletedAt
		},
	}
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		for name, newReader := range cases {
			t.Run(tr.String()+"/"+name, func(t *testing.T) {
				cp := newFakeCP(t)
				s := cp.handle(t, cp.client(t, tr))
				r, readCompletedAt := newReader()
				if _, err := s.WriteFile(context.Background(), "/slow", r, WriteOptions{}); err != nil {
					t.Fatal(err)
				}
				reqs := cp.agent.writeRequests()
				if len(reqs) == 0 {
					t.Fatal("no write request reached the agent")
				}
				id := reqs[0].GetWriteId()
				created, err := uuidv7.TimeOf(id)
				if err != nil {
					t.Fatal(err)
				}
				if readCompletedAt.IsZero() {
					t.Fatal("the delayed source read did not complete")
				}
				createdMillis := created.UnixMilli()
				readCompletedMillis := readCompletedAt.UnixMilli()
				if createdMillis < readCompletedMillis {
					t.Fatalf("write_id %s timestamp %d ms precedes delayed source read completion %d ms", id, createdMillis, readCompletedMillis)
				}
				for _, r := range reqs {
					if r.GetWriteId() != id {
						t.Fatal("later chunks must keep the write_id")
					}
				}
			})
		}
	}
}

// TestWriteFileRetryKeepsOperationIdentity checks that the write_id, the
// binding salt and the grant digest are fixed once the first request is ready
// and that a retry after a failure reuses them, also for a slow source.
func TestWriteFileRetryKeepsOperationIdentity(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	cp.relayScript = func(_ string, n int) relayAction {
		if n == 1 {
			return relayAction{abortAfter: 1}
		}
		if n == 2 {
			return relayAction{err: connect.NewError(connect.CodeDeadlineExceeded, errors.New("call limit"))}
		}
		return relayAction{}
	}
	want := randomBytes(t, datapath.MaxFileChunkSize+10)
	r := &firstByteDelayReader{data: want, delay: 300 * time.Millisecond}
	s := cp.handle(t, cp.client(t, TransportRelay))
	if _, err := s.WriteFile(context.Background(), "/w", r, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(must(cp.agent.file("/w")), want) {
		t.Fatal("content differs")
	}
	reqs := cp.agent.writeRequests()
	ids := map[string]bool{}
	for _, req := range reqs {
		ids[req.GetWriteId()] = true
	}
	if len(ids) != 1 {
		t.Fatalf("%d write_ids across retries, want 1", len(ids))
	}
	first := reqs[0]
	if first.GetPath() == "" || len(first.GetBindingSalt()) == 0 {
		t.Fatal("first request carries no path and salt")
	}
	// The relay drops the reply to the first write, so the second recorded
	// request replays that unacknowledged write. It must be a complete copy
	// of the first request: same write_id and offset, path, salt and mode.
	if len(reqs) < 2 {
		t.Fatalf("%d recorded write requests, want a replay of the first", len(reqs))
	}
	if replay := reqs[1]; !proto.Equal(replay, first) {
		t.Fatalf("replay of the first write differs from it: path %q/%q, salt equal %t, offset %d/%d, write_id %q/%q",
			replay.GetPath(), first.GetPath(), bytes.Equal(replay.GetBindingSalt(), first.GetBindingSalt()),
			replay.GetOffset(), first.GetOffset(), replay.GetWriteId(), first.GetWriteId())
	}
	wantDigest := relaybinding.WriteFileDigest(first)
	auths := cp.authRequests()
	if len(auths) == 0 {
		t.Fatal("no relay authorization")
	}
	for _, a := range auths {
		if a.GetOperationId() != first.GetWriteId() {
			t.Fatalf("authorization for %s, want %s", a.GetOperationId(), first.GetWriteId())
		}
		if !bytes.Equal(a.GetRequestDigest(), wantDigest) {
			t.Fatal("grant digest differs from the digest of the first request")
		}
	}
	for _, req := range reqs {
		if req.GetPath() != "" && !bytes.Equal(req.GetBindingSalt(), first.GetBindingSalt()) {
			t.Fatal("a resent first request must keep the salt")
		}
	}
}

func TestReadFileFromValidationErrorPreservesOffset(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	s := cp.handle(t, cp.client(t, TransportRelay))
	readID := mustID(t)
	salt := randomBytes(t, relaybinding.SaltSize)

	for _, tc := range []struct {
		name       string
		path       string
		salt       []byte
		offset     int64
		wantOffset int64
		wantError  validate.Error
	}{
		{"relative path", "relative/file", salt, 4096, 4096, validate.Error{Field: "path", Rule: "must be an absolute guest path"}},
		{"invalid salt", "/f", salt[:1], 4096, 4096, validate.Error{Field: "binding_salt", Rule: "must be 32 bytes"}},
		{"negative offset", "/f", salt, -1, 0, validate.Error{Field: "offset", Rule: "must not be negative"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes := 0
			w := writerFunc(func(p []byte) (int, error) {
				writes++
				return len(p), nil
			})
			p := FileReadParams{ReadID: readID, Path: tc.path, BindingSalt: tc.salt, Offset: tc.offset}
			offset, err := s.ReadFileFrom(t.Context(), p, w)
			var validationErr *validate.Error
			if offset != tc.wantOffset || !errors.As(err, &validationErr) || *validationErr != tc.wantError {
				t.Errorf("ReadFileFrom = (%d, %v), want (%d, %v)", offset, err, tc.wantOffset, &tc.wantError)
			}
			if reads, auths := len(cp.agent.readRequests()), len(cp.authRequests()); writes != 0 || reads != 0 || auths != 0 {
				t.Errorf("got %d writer calls, %d agent reads and %d relay authorizations, want zero", writes, reads, auths)
			}
		})
	}
}

// TestReadFileFromOffsetAcrossCalls checks that a read keeps its snapshot
// across calls with different spellings of the same read_id and across a
// relay disconnect.
func TestReadFileFromOffsetAcrossCalls(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			want := randomBytes(t, 2*datapath.MaxFileChunkSize+500)
			cp.agent.setFile("/f", want)
			s := cp.handle(t, cp.client(t, tr))
			readID := mustID(t)
			if tr == TransportRelay {
				cp.relayScript = func(_ string, n int) relayAction {
					if n == 2 {
						return relayAction{abortAfter: 1}
					}
					return relayAction{}
				}
			}
			salt := randomBytes(t, 32)
			ctx := context.Background()
			// The first call stops after the first chunk.
			var first bytes.Buffer
			stop := errors.New("client stream ended")
			firstOffset, err := s.ReadFileFrom(ctx, FileReadParams{ReadID: strings.ToUpper(readID), Path: "/f", BindingSalt: salt}, writerFunc(func(p []byte) (int, error) {
				n, _ := first.Write(p)
				return n, stop
			}))
			if !errors.Is(err, stop) || first.Len() == 0 {
				t.Fatalf("first call: %d bytes, %v", first.Len(), err)
			}
			// The returned offset is the resume point: it must equal the
			// bytes the writer retained.
			if firstOffset != int64(first.Len()) {
				t.Fatalf("first call returned offset %d, want %d", firstOffset, first.Len())
			}
			// The file changes; the second call still reads the snapshot.
			cp.agent.setFile("/f", []byte("changed"))
			var rest bytes.Buffer
			size, err := s.ReadFileFrom(ctx, FileReadParams{ReadID: readID, Path: "/f", BindingSalt: salt, Offset: firstOffset}, &rest)
			if err != nil {
				t.Fatal(err)
			}
			got := append(first.Bytes(), rest.Bytes()...)
			if size != int64(len(want)) || !bytes.Equal(got, want) {
				t.Fatalf("size %d, %d bytes", size, len(got))
			}
			if _, err := s.ReadFileFrom(ctx, FileReadParams{ReadID: readID, Path: "/f", BindingSalt: salt, Offset: -1}, &rest); !validate.IsValidationError(err) {
				t.Fatalf("negative offset: %v", err)
			}
			reads := cp.agent.readRequests()
			auths := cp.authRequests()
			if _, err := s.ReadFileFrom(ctx, FileReadParams{ReadID: "bad", Path: "/f", BindingSalt: salt}, &rest); !validate.IsValidationError(err) {
				t.Fatalf("bad read_id: %v", err)
			}
			if len(cp.agent.readRequests()) != len(reads) || len(cp.authRequests()) != len(auths) {
				t.Fatal("invalid read_id started an operation")
			}
			wantRequests := 2
			if tr == TransportRelay {
				wantRequests = 3
				if len(auths) < 2 {
					t.Fatalf("got %d read grants across two calls, want at least 2", len(auths))
				}
			}
			if len(reads) != wantRequests {
				t.Fatalf("%d read requests, want %d", len(reads), wantRequests)
			}
			for _, req := range reads {
				if got := req.GetReadId(); got != readID {
					t.Fatalf("read request ID %q, want %q", got, readID)
				}
			}
			if tr == TransportRelay && reads[2].GetOffset() != int64(first.Len()+datapath.MaxFileChunkSize) {
				t.Fatalf("retry offset = %d", reads[2].GetOffset())
			}
			for _, auth := range auths {
				if got := auth.GetOperationId(); got != readID {
					t.Fatalf("read grant ID %q, want %q", got, readID)
				}
				if !bytes.Equal(auth.GetRequestDigest(), relaybinding.ReadFileDigest(reads[0])) {
					t.Fatal("read grant digest differs from the forwarded request digest")
				}
			}
		})
	}
}

type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestOpenFileWriteBindingSalt(t *testing.T) {
	t.Parallel()
	s := &Sandbox{org: mustID(t), id: mustID(t)}
	params := FileWriteParams{WriteID: mustID(t), Path: "/out"}

	t.Run("provided", func(t *testing.T) {
		want := bytes.Repeat([]byte{0x5a}, relaybinding.SaltSize)
		params := params
		params.BindingSalt = bytes.Clone(want)
		fw, err := s.OpenFileWrite(params)
		if err != nil {
			t.Fatal(err)
		}
		clear(params.BindingSalt)
		if !bytes.Equal(fw.salt, want) {
			t.Fatal("reusing the caller's buffer changed the binding salt")
		}
		first := &ownsandv1.WriteFileRequest{
			OrganizationId: s.org,
			SandboxId:      s.id,
			WriteId:        fw.op.id,
			Path:           fw.path,
			BindingSalt:    fw.salt,
		}
		if !bytes.Equal(fw.op.grant.digest, relaybinding.WriteFileDigest(first)) {
			t.Fatal("grant digest differs from the first request digest")
		}
	})

	t.Run("empty", func(t *testing.T) {
		fw, err := s.OpenFileWrite(params)
		if err != nil {
			t.Fatal(err)
		}
		if got := len(fw.salt); got != relaybinding.SaltSize {
			t.Fatalf("binding salt length = %d, want %d", got, relaybinding.SaltSize)
		}
	})

	t.Run("invalid length", func(t *testing.T) {
		params := params
		params.BindingSalt = make([]byte, relaybinding.SaltSize-1)
		if _, err := s.OpenFileWrite(params); !validate.IsValidationError(err) {
			t.Fatalf("expected a validation error for an invalid binding salt length, got %v", err)
		}
	})
}

// TestFileWriteChunksAcrossCalls checks a write whose chunks arrive in
// separate calls and out of order, and that a second FileWrite with the same
// write_id and salt (another process) continues it.
func TestFileWriteChunksAcrossCalls(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			s := cp.handle(t, cp.client(t, tr))
			ctx := context.Background()
			writeID := mustID(t)
			if tr == TransportRelay {
				cp.relayScript = func(_ string, n int) relayAction {
					if n == 1 {
						return relayAction{abortAfter: 1}
					}
					return relayAction{}
				}
			}
			salt := randomBytes(t, relaybinding.SaltSize)
			originalSalt := bytes.Clone(salt)
			data := randomBytes(t, 3000)
			fw, err := s.OpenFileWrite(FileWriteParams{WriteID: strings.ToUpper(writeID), Path: "/out", BindingSalt: salt})
			if err != nil {
				t.Fatal(err)
			}
			clear(salt)
			if res, err := fw.WriteChunk(ctx, 1000, data[1000:2000]); err != nil || res.GetOffset() != 1000 || res.GetLength() != 1000 {
				t.Fatalf("middle chunk: %v %v", res, err)
			}
			if _, err := fw.WriteChunk(ctx, 0, data[:1000]); err != nil {
				t.Fatal(err)
			}
			// Another FileWrite of the same write (for example after a
			// process restart) finishes it.
			fw2, err := s.OpenFileWrite(FileWriteParams{WriteID: writeID, Path: "/out", BindingSalt: originalSalt})
			if err != nil {
				t.Fatal(err)
			}
			res, err := fw2.Finish(ctx, 2000, data[2000:], int64(len(data)), 0o755)
			if err != nil || !res.GetFinished() || res.GetSizeBytes() != int64(len(data)) {
				t.Fatalf("finish: %v %v", res, err)
			}
			if !bytes.Equal(must(cp.agent.file("/out")), data) {
				t.Fatal("file content")
			}
			reqs := cp.agent.writeRequests()
			auths := cp.authRequests()
			if _, err := s.OpenFileWrite(FileWriteParams{WriteID: "bad", Path: "/out"}); !validate.IsValidationError(err) {
				t.Fatalf("bad write_id: %v", err)
			}
			if len(cp.agent.writeRequests()) != len(reqs) || len(cp.authRequests()) != len(auths) {
				t.Fatal("invalid write_id started an operation")
			}
			firstRequests := 1
			if tr == TransportRelay {
				firstRequests = 2
				if len(auths) < 2 {
					t.Fatalf("got %d write grants across two handles, want at least 2", len(auths))
				}
			}
			if len(reqs) != firstRequests+2 {
				t.Fatalf("%d write requests, want %d", len(reqs), firstRequests+2)
			}
			for _, req := range reqs {
				if got := req.GetWriteId(); got != writeID {
					t.Fatalf("write request ID %q, want %q", got, writeID)
				}
			}
			for _, req := range reqs[:firstRequests] {
				if req.GetPath() != "/out" || req.GetOffset() != 1000 || !bytes.Equal(req.GetData(), data[1000:2000]) || !bytes.Equal(req.GetBindingSalt(), originalSalt) {
					t.Fatal("first write request did not keep its path, offset, data and salt")
				}
			}
			if chunk, finish := reqs[firstRequests], reqs[firstRequests+1]; chunk.GetPath() != "" || len(chunk.GetBindingSalt()) != 0 || finish.GetPath() != "/out" || !bytes.Equal(finish.GetBindingSalt(), originalSalt) || finish.GetFinish().GetMode() != 0o755 {
				t.Fatal("write continuation did not use the expected paths, salts and mode")
			}
			for _, auth := range auths {
				if got := auth.GetOperationId(); got != writeID {
					t.Fatalf("write grant ID %q, want %q", got, writeID)
				}
				if !bytes.Equal(auth.GetRequestDigest(), relaybinding.WriteFileDigest(reqs[0])) {
					t.Fatal("write grant digest differs from the forwarded request digest")
				}
			}
			big, _ := s.OpenFileWrite(FileWriteParams{WriteID: mustID(t), Path: "/big"})
			if _, err := big.WriteChunk(ctx, 0, make([]byte, datapath.MaxFileChunkSize+1)); !validate.IsValidationError(err) {
				t.Fatalf("chunk above 1 MiB: %v", err)
			}
		})
	}
}

func TestFileWritePreservesFirstRequestAfterWrongAckID(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			for _, method := range []string{"WriteChunk", "Finish"} {
				t.Run(method, func(t *testing.T) {
					cp := newFakeCP(t)
					replyID := mustID(t)
					if method == "Finish" {
						replyID = ""
					}
					cp.agent.mutateWriteReply = func(attempt int, res *ownsandv1.WriteFileResponse) {
						if attempt == 1 {
							res.WriteId = replyID
						}
					}
					s := cp.handle(t, cp.client(t, tr))
					params := FileWriteParams{WriteID: mustID(t), Path: "/out", BindingSalt: randomBytes(t, relaybinding.SaltSize)}
					fw, err := s.OpenFileWrite(params)
					if err != nil {
						t.Fatal(err)
					}
					ctx := context.Background()
					data := []byte("hello")
					send := func() (*ownsandv1.WriteFileResponse, error) {
						if method == "Finish" {
							return fw.Finish(ctx, 0, data, int64(len(data)), 0o644)
						}
						return fw.WriteChunk(ctx, 0, data)
					}
					res, err := send()
					if res != nil {
						t.Fatalf("%s returned a response with a rejected write ID: %v", method, res)
					}
					checkWriteAckError(t, err, params.WriteID)
					checkWriteAttempts(t, cp, tr, 1)

					res, err = send()
					if err != nil || res.GetWriteId() != params.WriteID {
						t.Fatalf("explicit %s with matching ID = (%v, %v)", method, res, err)
					}
					reqs := checkWriteAttempts(t, cp, tr, 2)
					for i, req := range reqs {
						if req.GetWriteId() != params.WriteID || req.GetPath() != params.Path || !bytes.Equal(req.GetBindingSalt(), params.BindingSalt) {
							t.Fatalf("request %d did not carry the original write ID, path and salt", i+1)
						}
					}
				})
			}
		})
	}
}

func TestFakeRejectsIncompleteWrite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		stagedData string
		offset     int64
		data       string
		size       int64
	}{
		{name: "leading gap", offset: 2, data: "C", size: 3},
		{name: "empty chunk adds no coverage", offset: 3, size: 3},
		{name: "staged bytes beyond size", stagedData: "ABC", offset: 2, size: 2},
		{name: "finish data beyond size", data: "ABC", size: 2},
		{name: "nonempty write with zero size", stagedData: "A"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newFakeAgent()
			id := mustID(t)
			const path = "/out"
			if tc.stagedData != "" {
				if _, err := a.write(&ownsandv1.WriteFileRequest{WriteId: id, Path: path, Data: []byte(tc.stagedData)}, nil); err != nil {
					t.Fatal(err)
				}
			}
			res, err := a.write(&ownsandv1.WriteFileRequest{
				WriteId: id,
				Path:    path,
				Offset:  tc.offset,
				Data:    []byte(tc.data),
				Finish:  &ownsandv1.WriteFileFinish{SizeBytes: tc.size, Mode: 0o600},
			}, nil)
			if res != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Fatalf("finish = (%v, %v), want (nil, failed_precondition)", res, err)
			}
			if _, ok := a.file(path); ok {
				t.Fatal("rejected write published a file")
			}
			if a.writes[id].done != nil {
				t.Fatal("rejected write cached a completed result")
			}
		})
	}
}

func TestFakeResumesIncompleteWrite(t *testing.T) {
	t.Parallel()
	a := newFakeAgent()
	id := mustID(t)
	const path = "/out"
	a.setFile(path, []byte("old"))
	if _, err := a.write(&ownsandv1.WriteFileRequest{WriteId: id, Path: path, Data: []byte("A")}, nil); err != nil {
		t.Fatal(err)
	}

	finish := &ownsandv1.WriteFileFinish{SizeBytes: 3, Mode: 0o600}
	res, err := a.write(&ownsandv1.WriteFileRequest{WriteId: id, Offset: 2, Data: []byte("C"), Finish: finish}, nil)
	if res != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("finish with gap = (%v, %v), want (nil, failed_precondition)", res, err)
	}
	if got, _ := a.file(path); string(got) != "old" || a.writes[id].done != nil {
		t.Fatalf("rejected finish left file %q and cached result %v, want old file and no result", got, a.writes[id].done)
	}

	if _, err := a.write(&ownsandv1.WriteFileRequest{WriteId: id, Offset: 1, Data: []byte{0}}, nil); err != nil {
		t.Fatal(err)
	}
	// Retry without resending the last byte to check that the failed finish staged it.
	res, err = a.write(&ownsandv1.WriteFileRequest{WriteId: id, Offset: 3, Finish: finish}, nil)
	if err != nil || !res.GetFinished() || res.GetSizeBytes() != 3 {
		t.Fatalf("finish after filling gap = (%v, %v)", res, err)
	}
	if got, _ := a.file(path); !bytes.Equal(got, []byte{'A', 0, 'C'}) {
		t.Fatalf("file = %q, want A\x00C", got)
	}
}

func TestFakeEmptyChunkWrite(t *testing.T) {
	t.Parallel()
	for _, data := range []string{"", "ABC"} {
		t.Run(fmt.Sprintf("size %d", len(data)), func(t *testing.T) {
			a := newFakeAgent()
			id := mustID(t)
			const path = "/out"
			if _, err := a.write(&ownsandv1.WriteFileRequest{WriteId: id, Path: path, Offset: 9}, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := a.write(&ownsandv1.WriteFileRequest{WriteId: id, Data: []byte(data)}, nil); err != nil {
				t.Fatal(err)
			}
			res, err := a.write(&ownsandv1.WriteFileRequest{
				WriteId: id,
				Offset:  7,
				Finish:  &ownsandv1.WriteFileFinish{SizeBytes: int64(len(data)), Mode: 0o600},
			}, nil)
			if err != nil || !res.GetFinished() || res.GetSizeBytes() != int64(len(data)) {
				t.Fatalf("finish = (%v, %v), want a completed write of %d bytes", res, err, len(data))
			}
			if got, ok := a.file(path); !ok || string(got) != data {
				t.Fatalf("file = (%q, %t), want (%q, true)", got, ok, data)
			}
		})
	}
}

func TestFileWriteFinishChecksDeclaredSize(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			for _, tc := range []struct {
				name  string
				delta int64
			}{
				{name: "declared total"},
				{name: "end of final chunk", delta: -3},
			} {
				t.Run(tc.name, func(t *testing.T) {
					cp := newFakeCP(t)
					cp.agent.writeSizeDelta = tc.delta
					s := cp.handle(t, cp.client(t, tr))
					ctx := context.Background()
					fw, err := s.OpenFileWrite(FileWriteParams{WriteID: mustID(t), Path: "/out"})
					if err != nil {
						t.Fatal(err)
					}
					// Write the tail first. The final chunk fills the gap and ends before the total.
					if _, err := fw.WriteChunk(ctx, 2, []byte("cde")); err != nil {
						t.Fatal(err)
					}
					res, err := fw.Finish(ctx, 0, []byte("ab"), 5, 0o644)
					if tc.delta == 0 {
						if err != nil || res.GetSizeBytes() != 5 {
							t.Fatalf("Finish = (%v, %v), want size 5", res, err)
						}
					} else {
						var dp *DataPathError
						if res != nil || !errors.As(err, &dp) || dp.Operation != "write-file" {
							t.Fatalf("Finish = (%v, %v), want no response and a write data path error", res, err)
						}
					}
					if got := len(cp.agent.writeRequests()); got != 2 {
						t.Fatalf("%d write requests, want 2 without retries", got)
					}
				})
			}
		})
	}
}

func TestFileWriteQueuedCalls(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		finish bool
		want   error
	}{
		{name: "canceled chunk", want: context.Canceled},
		{name: "canceled finish", finish: true, want: context.Canceled},
		{name: "chunk deadline", want: context.DeadlineExceeded},
		{name: "finish deadline", finish: true, want: context.DeadlineExceeded},
		{name: "live finish", finish: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := newFakeCP(t)
			firstEntered, release := make(chan struct{}), make(chan struct{})
			releaseFirst := sync.OnceFunc(func() { close(release) })
			defer releaseFirst()
			cp.relayScript = func(method string, n int) relayAction {
				if method == "WriteFile" && n == 1 {
					close(firstEntered)
					<-release
				}
				return relayAction{}
			}
			c := cp.client(t, TransportRelay)
			c.timing.writeAttemptDeadline = 20 * time.Second
			s := cp.handle(t, c)
			id := mustID(t)
			salt := bytes.Repeat([]byte{0x42}, relaybinding.SaltSize)
			fw, err := s.OpenFileWrite(FileWriteParams{WriteID: id, Path: "/out", BindingSalt: salt})
			if err != nil {
				t.Fatal(err)
			}
			checkCalls := func(writes, auths int) {
				t.Helper()
				if w, a, ice, peers := cp.relayCount("WriteFile"), len(cp.authRequests()), cp.iceCallCount(), cp.openSessionCount(); w != writes || a != auths || ice != 0 || peers != 0 {
					t.Fatalf("relay writes, authorizations, ICE calls, peer opens = %d, %d, %d, %d, want %d, %d, 0, 0", w, a, ice, peers, writes, auths)
				}
			}
			preCanceled, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := fw.WriteChunk(preCanceled, 0, []byte("a")); err != context.Canceled {
				t.Fatalf("pre-canceled chunk: got %v, want context.Canceled", err)
			}
			checkCalls(0, 0)

			firstDone := make(chan error, 1)
			go func() {
				_, err := fw.WriteChunk(t.Context(), 0, []byte("a"))
				firstDone <- err
			}()
			select {
			case <-firstEntered:
			case err := <-firstDone:
				t.Fatalf("first chunk returned before reaching the relay: %v", err)
			case <-time.After(5 * time.Second):
				t.Fatal("first chunk did not reach the relay")
			}

			finish := func(ctx context.Context) error {
				res, err := fw.Finish(ctx, 1, []byte("b"), 2, 0o644)
				if err == nil && (!res.GetFinished() || res.GetSizeBytes() != 2) {
					return fmt.Errorf("unexpected finish result: %v", res)
				}
				return err
			}
			// A real timeout could fire before the queued call reaches the
			// busy slot. The deadline cases expire a manual context after the
			// slot is observed, so the queued call always waits first.
			var ctx context.Context
			expire := func() {}
			if tc.want == context.DeadlineExceeded {
				manual := newManualDeadlineCtx(t.Context())
				ctx, expire = manual, manual.expire
				defer manual.cancel()
			} else {
				ctx, cancel = context.WithCancel(t.Context())
				defer cancel()
			}
			waiting := make(chan bool, 1)
			ctx = setupWaitContext{Context: ctx, observeSlot: sync.OnceFunc(func() { waiting <- len(fw.busy) == 1 })}
			queuedDone := make(chan error, 1)
			go func() {
				if tc.finish {
					queuedDone <- finish(ctx)
					return
				}
				_, err := fw.WriteChunk(ctx, 1, []byte("b"))
				queuedDone <- err
			}()
			waitForSetupWaiter(t, tc.name, waiting)
			if tc.want != nil {
				if tc.want == context.Canceled {
					cancel()
				} else {
					expire()
				}
				select {
				case err := <-queuedDone:
					if err != tc.want {
						t.Fatalf("queued call: got %v, want %v", err, tc.want)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("queued call did not return while the first response was held")
				}
			}
			checkCalls(1, 1)
			releaseFirst()
			if err := waitOpErr(t, firstDone); err != nil {
				t.Fatalf("first chunk: %v", err)
			}
			if tc.want == nil {
				err = waitOpErr(t, queuedDone)
			} else {
				err = finish(t.Context())
			}
			if err != nil {
				t.Fatalf("finish: %v", err)
			}
			checkCalls(2, 1)
			reqs := cp.agent.writeRequests()
			if len(reqs) != 2 || reqs[0].GetWriteId() != id || reqs[1].GetWriteId() != id ||
				reqs[0].GetPath() != "/out" || !bytes.Equal(reqs[0].GetBindingSalt(), salt) ||
				reqs[1].GetPath() != "" || len(reqs[1].GetBindingSalt()) != 0 {
				t.Fatalf("unexpected first and final write requests: %v", reqs)
			}
			if got, ok := cp.agent.file("/out"); !ok || string(got) != "ab" {
				t.Fatalf("file = %q, exists = %t", got, ok)
			}
		})
	}
}

func TestFileWriteKeepsFirstFieldsAfterRejectedAck(t *testing.T) {
	t.Parallel()
	for _, tr := range []Transport{TransportPeerToPeer, TransportRelay} {
		t.Run(tr.String(), func(t *testing.T) {
			cp := newFakeCP(t)
			// Only the first acknowledgement carries a wrong range.
			cp.agent.mutateWriteReply = func(attempt int, res *ownsandv1.WriteFileResponse) {
				if attempt == 1 {
					res.Length++
				}
			}
			s := cp.handle(t, cp.client(t, tr))
			fw, err := s.OpenFileWrite(FileWriteParams{WriteID: mustID(t), Path: "/retry"})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			if _, err := fw.WriteChunk(ctx, 0, []byte("ab")); err == nil || !strings.Contains(err.Error(), "write result for offset") {
				t.Fatalf("first WriteChunk error = %v, want a range error", err)
			}
			if _, err := fw.WriteChunk(ctx, 0, []byte("ab")); err != nil {
				t.Fatalf("retried WriteChunk: %v", err)
			}
			if _, err := fw.Finish(ctx, 2, []byte("cd"), 4, 0); err != nil {
				t.Fatalf("Finish: %v", err)
			}
			reqs := cp.agent.writeRequests()
			if len(reqs) != 3 {
				t.Fatalf("got %d write requests, want 3", len(reqs))
			}
			for i, r := range reqs {
				hasFields := r.GetPath() != "" && len(r.GetBindingSalt()) > 0
				onlyAbsent := r.GetPath() == "" && len(r.GetBindingSalt()) == 0
				if i < 2 && (!hasFields || r.GetPath() != "/retry") {
					t.Fatalf("request %d lacks the path and the salt", i)
				}
				if i == 2 && !onlyAbsent {
					t.Fatalf("request %d after a valid acknowledgement carries the first-write fields", i)
				}
			}
			if !bytes.Equal(reqs[0].GetBindingSalt(), reqs[1].GetBindingSalt()) {
				t.Fatal("the retry changed the binding salt")
			}
		})
	}
}

func TestFakeAgentRejectsNegativeOffsetBeforeReservingState(t *testing.T) {
	t.Parallel()
	salt := randomBytes(t, relaybinding.SaltSize)
	wantInvalidArgument := func(t *testing.T, err error) {
		t.Helper()
		var connectErr *connect.Error
		if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeInvalidArgument {
			t.Fatalf("got %v, want invalid_argument", err)
		}
	}

	t.Run("read", func(t *testing.T) {
		t.Parallel()
		a := newFakeAgent()
		a.setFile("/a", []byte("abcde"))
		read := func(offset int64) ([]*ownsandv1.FileReadEvent, error) {
			var events []*ownsandv1.FileReadEvent
			err := a.serveRead(&ownsandv1.ReadFileRequest{
				SandboxId: "sandbox", ReadId: "read", Path: "/a", Offset: offset, BindingSalt: salt,
			}, func(ev *ownsandv1.FileReadEvent) error {
				events = append(events, ev)
				return nil
			})
			return events, err
		}
		events, err := read(-1)
		wantInvalidArgument(t, err)
		if len(events) != 0 {
			t.Errorf("negative offset sent %d events, want none", len(events))
		}
		a.mu.Lock()
		reserved := len(a.reads)
		a.mu.Unlock()
		if reserved != 0 {
			t.Fatalf("negative offset reserved %d read snapshots, want none", reserved)
		}

		// The rejected ID is still free, and valid first-chunk and boundary offsets keep their results.
		for _, offset := range []int64{0, 5, 0} {
			events, err := read(offset)
			if err != nil {
				t.Fatalf("read at offset %d: %v", offset, err)
			}
			wantEvents := 2
			if offset == 5 {
				wantEvents = 1
			}
			if len(events) != wantEvents || events[len(events)-1].GetEnd().GetSizeBytes() != 5 {
				t.Fatalf("read at offset %d: got %v, want %d events ending with size 5", offset, events, wantEvents)
			}
		}
		// A negative offset on an existing snapshot is rejected the same way.
		_, err = read(-1)
		wantInvalidArgument(t, err)
	})

	t.Run("write", func(t *testing.T) {
		t.Parallel()
		a := newFakeAgent()
		id := mustID(t)
		const path = "/out"
		_, err := a.write(&ownsandv1.WriteFileRequest{WriteId: id, Path: path, Offset: -1, Data: []byte("abc")}, nil)
		wantInvalidArgument(t, err)
		a.mu.Lock()
		reserved := len(a.writes)
		a.mu.Unlock()
		if reserved != 0 {
			t.Fatalf("negative offset reserved %d write operations, want none", reserved)
		}

		// The rejected ID is still free, and the first-chunk offset 0 keeps its result and retry stability.
		chunk := &ownsandv1.WriteFileRequest{
			WriteId: id, Path: path, Offset: 0, Data: []byte("abc"),
			Finish: &ownsandv1.WriteFileFinish{SizeBytes: 3, Mode: 0o600},
		}
		first, err := a.write(chunk, nil)
		if err != nil || !first.GetFinished() || first.GetSizeBytes() != 3 {
			t.Fatalf("write at offset 0 = (%v, %v), want a completed write of 3 bytes", first, err)
		}
		replay, err := a.write(chunk, nil)
		if err != nil || !proto.Equal(first, replay) {
			t.Fatalf("replay = (%v, %v), want %v", replay, err, first)
		}
		if got, ok := a.file(path); !ok || string(got) != "abc" {
			t.Fatalf("file = (%q, %t), want (abc, true)", got, ok)
		}
		// A negative offset on an existing operation is rejected the same way.
		_, err = a.write(&ownsandv1.WriteFileRequest{WriteId: id, Offset: -1}, nil)
		wantInvalidArgument(t, err)
	})
}
