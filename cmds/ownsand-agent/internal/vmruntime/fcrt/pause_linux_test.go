// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// recorder keeps the order of guest execs and Firecracker API calls.
type recorder struct {
	mu     sync.Mutex
	events []string
	// handleAPI overrides the default API response in scripted tests.
	handleAPI func(http.ResponseWriter, *http.Request, string)
	// rejectResume makes the fake API answer a Resumed state with an error.
	rejectResume bool
	// omitExitStatus makes the fake guest end an exec without an exit status.
	omitExitStatus bool
	// endStreamEarly makes the fake guest end the stream of an exec without
	// any exit event.
	endStreamEarly bool
	// syncGate, when set, holds the result of every guest `sync` exec until
	// the test releases it.
	syncGate *syncGate
}

// syncGate holds the result of the guest flush so a test can observe the
// runtime while the flush is still in progress.
type syncGate struct {
	// received gets one value each time the fake guest has received a held
	// `sync` exec.
	received chan struct{}
	release  chan struct{}
	open     func()
}

// newSyncGate returns a closed gate. Release it with open; open is safe to
// call more than once, so a test can defer it to avoid a stuck fixture.
func newSyncGate() *syncGate {
	g := &syncGate{received: make(chan struct{}, 8), release: make(chan struct{})}
	g.open = sync.OnceFunc(func() { close(g.release) })
	return g
}

// hold reports that the guest received the flush, then waits until the gate
// opens or the request ends.
func (g *syncGate) hold(ctx context.Context) {
	select {
	case g.received <- struct{}{}:
	default:
	}
	select {
	case <-g.release:
	case <-ctx.Done():
	}
}

// awaitReceived waits until the fake guest holds a `sync` exec.
func (g *syncGate) awaitReceived(t *testing.T) {
	t.Helper()
	select {
	case <-g.received:
	case <-time.After(5 * time.Second):
		t.Fatal("the fake guest did not receive the guest flush")
	}
}

// heldObservation is how long a test watches the Firecracker API while the
// guest flush result is held. A runtime that sends a request despite the held
// flush does so within microseconds, so this window is a generous bound.
const heldObservation = 100 * time.Millisecond

// assertQuietWhileHeld fails the test when the operation returns, or when
// the fake API or guest records anything beyond the held `sync` exec, while
// the gate still holds the flush result.
func assertQuietWhileHeld(t *testing.T, rec *recorder, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("the operation returned %v while the guest flush result was held", err)
	case <-time.After(heldObservation):
	}
	if got, want := rec.list(), []string{"exec sync"}; !slices.Equal(got, want) {
		t.Fatalf("events while the guest flush result was held: %q, want %q", got, want)
	}
}

// awaitDone waits for the result of an operation that ran in a goroutine.
func awaitDone(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the operation did not return after the guest flush result was released")
		return nil
	}
}

func (r *recorder) add(e string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

// setRejectResume changes rejectResume while the fake API serves requests.
func (r *recorder) setRejectResume(reject bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rejectResume = reject
}

func (r *recorder) rejectsResume() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rejectResume
}

func (r *recorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

// fakeGuest answers every exec with a zero exit, or with no exit status when
// the recorder sets omitExitStatus.
type fakeGuest struct {
	ownsandv1connect.UnimplementedGuestServiceHandler
	rec *recorder
}

func (g *fakeGuest) Serve(ctx context.Context, s *connect.BidiStream[ownsandv1.ServeRequest, ownsandv1.ServeResponse]) error {
	for {
		req, err := s.Receive()
		if err != nil {
			return nil
		}
		exec := req.GetFrame().GetExecRequest()
		if exec == nil {
			continue
		}
		g.rec.add("exec " + strings.Join(exec.GetCommand(), " "))
		if g.rec.syncGate != nil && slices.Equal(exec.GetCommand(), []string{"sync"}) {
			g.rec.syncGate.hold(ctx)
		}
		if g.rec.endStreamEarly {
			return nil
		}
		exited := &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}
		if g.rec.omitExitStatus {
			exited = &ownsandv1.ExecExited{}
		}
		if err := s.Send(&ownsandv1.ServeResponse{Frame: datapath.MustNewFrame(req.GetFrame().GetStreamId(), exec.GetSandboxId(),
			&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: exited}})}); err != nil {
			return nil
		}
	}
}

// fixtureHandshakeTimeout bounds how long the fixture waits for the CONNECT
// line of one accepted socket.
const fixtureHandshakeTimeout = 5 * time.Second

// vsockListener does the host side of the Firecracker vsock handshake
// before it hands a connection to the guest server.
//
// http.Server tracks a connection only after Accept returns it, so
// Server.Close cannot close a socket whose handshake is still incomplete. The
// listener therefore tracks those pending sockets itself and closes them in
// Close.
type vsockListener struct {
	net.Listener
	timeout time.Duration

	mu      sync.Mutex
	closed  bool
	pending map[net.Conn]struct{}
}

func newVsockListener(l net.Listener) *vsockListener {
	return newVsockListenerWithTimeout(l, fixtureHandshakeTimeout)
}

func newVsockListenerWithTimeout(l net.Listener, timeout time.Duration) *vsockListener {
	return &vsockListener{Listener: l, timeout: timeout, pending: map[net.Conn]struct{}{}}
}

// track registers a socket whose handshake is in progress. It reports false
// when the listener is closed already; the caller then closes the socket.
func (l *vsockListener) track(c net.Conn) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	l.pending[c] = struct{}{}
	return true
}

func (l *vsockListener) untrack(c net.Conn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.pending, c)
}

func (l *vsockListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if !l.track(c) {
			c.Close()
			return nil, net.ErrClosed
		}
		err = l.handshake(c)
		l.untrack(c)
		if err != nil {
			c.Close()
			continue
		}
		return c, nil
	}
}

// handshake reads the CONNECT line and answers it. The deadline bounds both
// directions and is cleared before the socket goes to net/http.
func (l *vsockListener) handshake(c net.Conn) error {
	if err := c.SetDeadline(time.Now().Add(l.timeout)); err != nil {
		return err
	}
	// Read the CONNECT line byte by byte so no stream byte is lost.
	var b [1]byte
	for {
		if _, err := c.Read(b[:]); err != nil {
			return err
		}
		if b[0] == '\n' {
			break
		}
	}
	if _, err := c.Write([]byte("OK 1\n")); err != nil {
		return err
	}
	return c.SetDeadline(time.Time{})
}

// Close closes the listener and every socket with an incomplete handshake.
func (l *vsockListener) Close() error {
	l.mu.Lock()
	l.closed = true
	pending := l.pending
	l.pending = map[net.Conn]struct{}{}
	l.mu.Unlock()
	err := l.Listener.Close()
	for c := range pending {
		c.Close()
	}
	return err
}

// startFakeVM serves a fake guest helper on the vsock socket and a fake
// Firecracker API on the API socket of a registered VM.
func startFakeVM(t *testing.T, r *Runtime, id string, rec *recorder) *vm {
	t.Helper()
	dir := t.TempDir()
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	v := &vm{id: id, dir: dir, dirFile: f, exited: make(chan struct{})}

	gl, err := net.Listen("unix", v.path(vsockSocket))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle(ownsandv1connect.NewGuestServiceHandler(&fakeGuest{rec: rec}))
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	guest := &http.Server{Handler: mux, Protocols: &protocols}
	vl := newVsockListener(gl)
	go guest.Serve(vl)
	t.Cleanup(func() {
		guest.Close()
		// Close the listener even if Serve has yet to register it, and close
		// the sockets with an incomplete handshake, which the server does not
		// track. The socket must be unlinked before the directory descriptor
		// is reused.
		vl.Close()
	})

	al, err := net.Listen("unix", v.path(apiSocket))
	if err != nil {
		t.Fatal(err)
	}
	api := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		rec.add("api " + req.Method + " " + req.URL.Path + " " + string(body))
		if rec.handleAPI != nil {
			rec.handleAPI(w, req, string(body))
			return
		}
		if rec.rejectsResume() && strings.Contains(string(body), `"Resumed"`) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"fault_message":"resume rejected"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	go api.Serve(al)
	t.Cleanup(func() {
		api.Close()
		al.Close()
	})
	v.api = newAPIClient(v.path(apiSocket))

	r.mu.Lock()
	r.vms[id] = v
	r.mu.Unlock()
	return v
}

// Pause flushes the guest page cache before it freezes the vCPUs, so a
// disk-only snapshot of the paused sandbox holds the writes completed
// before the pause; Snapshot of the paused VM does not resume it. The fake
// guest holds the flush result, so Firecracker must not see the pause before
// the flush completes.
func TestPauseFlushesGuestBeforeFreezing(t *testing.T) {
	r := newFlushCheckedRuntime(t)
	gate := newSyncGate()
	defer gate.open()
	rec := &recorder{syncGate: gate}
	v := startFakeVM(t, r, "s1", rec)
	ctx := context.Background()
	done := make(chan error, 1)
	go func() { done <- r.Pause(ctx, v) }()
	gate.awaitReceived(t)
	assertQuietWhileHeld(t, rec, done)
	gate.open()
	if err := awaitDone(t, done); err != nil {
		t.Fatal(err)
	}
	want := []string{"exec sync", `api PATCH /vm {"state":"Paused"}`}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("pause events %q, want %q", got, want)
	}

	// A disk-only (OUTBOUND) snapshot of the paused VM copies the disk
	// without another flush, pause or resume.
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(t.TempDir(), "snap")
	if _, err := r.Snapshot(ctx, v, snap); err != nil {
		t.Fatal(err)
	}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("snapshot of a paused VM changed its state: %q, want %q", got, want)
	}
	if b, err := os.ReadFile(filepath.Join(snap, snapDisk)); err != nil || string(b) != "disk" {
		t.Fatalf("snapshot disk %q %v", b, err)
	}
}

// A snapshot of a running VM flushes, pauses, copies and resumes it. The
// fake guest holds the flush result, so Firecracker must not see the pause
// before the flush completes. The fake API also observes the destination disk
// when it handles the pause and the resume: the copy must not exist before
// the pause is acknowledged and must be complete before the resume is
// acknowledged, so a copy that moves after the resume fails this test.
func TestSnapshotOfRunningVMFlushesOnce(t *testing.T) {
	r := newFlushCheckedRuntime(t)
	gate := newSyncGate()
	defer gate.open()
	rec := &recorder{syncGate: gate}
	const fixtureDisk = "disk"
	snap := filepath.Join(t.TempDir(), "snap")
	dst := filepath.Join(snap, snapDisk)
	// destinationAt records what the fake API saw of the destination disk
	// while it handled each state change. The API handler runs on another
	// goroutine than the test, so a mutex guards the map.
	var mu sync.Mutex
	destinationAt := map[string]string{}
	rec.handleAPI = func(w http.ResponseWriter, _ *http.Request, body string) {
		observed := "absent"
		if data, err := os.ReadFile(dst); err == nil {
			observed = "present:" + string(data)
		} else if !errors.Is(err, os.ErrNotExist) {
			observed = "error:" + err.Error()
		}
		mu.Lock()
		destinationAt[body] = observed
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}
	v := startFakeVM(t, r, "s2", rec)
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte(fixtureDisk), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := r.Snapshot(context.Background(), v, snap)
		done <- err
	}()
	gate.awaitReceived(t)
	assertQuietWhileHeld(t, rec, done)
	gate.open()
	if err := awaitDone(t, done); err != nil {
		t.Fatal(err)
	}
	want := []string{"exec sync", `api PATCH /vm {"state":"Paused"}`, `api PATCH /vm {"state":"Resumed"}`}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("snapshot events %q, want %q", got, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if got, want := destinationAt[`{"state":"Paused"}`], "absent"; got != want {
		t.Fatalf("destination disk when the pause was acknowledged = %q, want %q", got, want)
	}
	if got, want := destinationAt[`{"state":"Resumed"}`], "present:"+fixtureDisk; got != want {
		t.Fatalf("destination disk when the resume was acknowledged = %q, want %q", got, want)
	}
}

type pauseRoundTripper func(*http.Request) (*http.Response, error)

func (f pauseRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDirectTransitionReconcilesLostReply(t *testing.T) {
	t.Parallel()
	for _, startingState := range []vmAPIState{vmStateRunning, vmStatePaused} {
		for _, tc := range []struct {
			name    string
			applied bool
			reply   int
			stall   bool
		}{
			{name: "applied", applied: true},
			{name: "unapplied"},
			{name: "rejected", reply: http.StatusBadRequest},
			{name: "readback timed out", applied: true, stall: true},
		} {
			t.Run(string(startingState)+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				r := newFlushCheckedRuntime(t)
				rec := &recorder{}
				v := startFakeVM(t, r, "s1", rec)
				v.setPaused(startingState == vmStatePaused)
				move, requested, target := r.Pause, vmStatePaused, vmStatePaused
				if startingState == vmStatePaused {
					move, requested, target = r.Resume, vmStateResumed, vmStateRunning
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				live := startingState
				var requests []string
				v.api.hc.Transport = pauseRoundTripper(func(req *http.Request) (*http.Response, error) {
					requests = append(requests, req.Method+" "+req.URL.Path)
					if req.Method == http.MethodPatch {
						var patch vmState
						if err := json.NewDecoder(req.Body).Decode(&patch); err != nil || patch.State != requested {
							t.Errorf("PATCH body = %+v, %v, want %s", patch, err, requested)
						}
						req.Body.Close()
						if tc.reply != 0 {
							return &http.Response{StatusCode: tc.reply, Body: http.NoBody}, nil
						}
						if tc.applied {
							live = target
						}
						cancel()
						return nil, io.ErrUnexpectedEOF
					}
					if deadline, ok := req.Context().Deadline(); !ok || time.Until(deadline) > stateRecoveryRequestTimeout {
						// Return at once: with a bad deadline, waiting on the
						// context would hold the test until a longer timeout.
						err := errors.New("fixture: readback lacks its own bounded deadline")
						t.Error(err)
						return nil, err
					}
					if tc.stall {
						// The timer bounds the stall even when the request
						// context does not end.
						select {
						case <-req.Context().Done():
							return nil, req.Context().Err()
						case <-time.After(2 * stateRecoveryRequestTimeout):
							return nil, errors.New("fixture: stalled readback context did not end")
						}
					}
					body := `{"state":"` + string(live) + `"}`
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
				})
				err := move(ctx, v)
				wantPaused := startingState == vmStatePaused
				switch {
				case tc.stall:
					if !errors.Is(err, vmruntime.ErrStateUncertain) || !errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("transition error = %v, want uncertain state after readback timeout", err)
					}
				case tc.applied:
					if err != nil {
						t.Fatalf("confirmed transition = %v", err)
					}
					wantPaused = target == vmStatePaused
				default:
					if err == nil || errors.Is(err, vmruntime.ErrStateUncertain) {
						t.Fatalf("transition error = %v, want a failure with known state", err)
					}
				}
				if v.paused != wantPaused {
					t.Fatalf("pause flag = %v, want %v", v.paused, wantPaused)
				}
				wantRequests := []string{"PATCH /vm"}
				if tc.reply == 0 {
					wantRequests = append(wantRequests, "GET /")
				}
				if !slices.Equal(requests, wantRequests) {
					t.Fatalf("API calls = %v, want %v", requests, wantRequests)
				}
			})
		}
	}
}

func TestSnapshotCanceledBeforePauseSendsNoPatch(t *testing.T) {
	r, _ := newCapturingRuntime(t)
	v := startFakeVM(t, r, "s1", &recorder{})
	v.api.hc.Transport = pauseRoundTripper(func(req *http.Request) (*http.Response, error) {
		t.Errorf("API request after cancellation: %s %s", req.Method, req.URL.Path)
		return nil, req.Context().Err()
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.Snapshot(ctx, v, filepath.Join(t.TempDir(), "snap")); !errors.Is(err, context.Canceled) {
		t.Fatalf("snapshot error %v, want context.Canceled", err)
	}
}

// Cancellation while the guest flush result is held ends the snapshot before
// any pause request or capture. A runtime that detaches the flush from the
// caller context would wait for the held result and fail this test.
func TestSnapshotCanceledWhileGuestFlushWaits(t *testing.T) {
	// The flush fails when the cancellation ends it, so the runtime logs a
	// sync warning here and the flush-checked runtime does not apply.
	r, logs := newCapturingRuntime(t)
	gate := newSyncGate()
	defer gate.open()
	rec := &recorder{syncGate: gate}
	v := startFakeVM(t, r, "s1", rec)
	// A NONE sandbox would capture its memory state through the API.
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_NONE
	snapDir := filepath.Join(t.TempDir(), "snap")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := r.Snapshot(ctx, v, snapDir)
		done <- err
	}()
	gate.awaitReceived(t)
	cancel()
	// The flush result is still held: only the cancellation can end the
	// snapshot.
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("snapshot error %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("snapshot did not return after cancellation while the guest flush result was held")
	}
	if got, want := rec.list(), []string{"exec sync"}; !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q: no pause request or capture after cancellation", got, want)
	}
	if _, err := os.Stat(filepath.Join(snapDir, snapDisk)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot disk after cancellation: %v, want not exist", err)
	}
	v.mu.Lock()
	paused := v.paused
	v.mu.Unlock()
	if paused {
		t.Fatal("runtime reports the VM paused after the snapshot was canceled before the pause")
	}
	if n := logs.count(slog.LevelWarn, guestSyncFailedMessage); n != 1 {
		t.Fatalf("%d %q warnings, want 1 for the canceled flush", n, guestSyncFailedMessage)
	}
}

func TestSnapshotCanceledWhileAwaitingPauseReply(t *testing.T) {
	for _, tc := range []struct {
		name         string
		rejectResume bool
		sourceState  ownsandv1.SandboxState
	}{
		{"resume succeeds", false, ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED},
		{"resume rejected", true, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newFlushCheckedRuntime(t)
			rec := &recorder{rejectResume: tc.rejectResume}
			v := startFakeVM(t, r, "s1", rec)
			v.network = ownsandv1.NetworkMode_NETWORK_MODE_NONE
			snapDir := filepath.Join(t.TempDir(), "snap")
			applied := make(chan context.Context, 1)
			release := make(chan struct{})
			finish := sync.OnceFunc(func() { close(release) })
			defer finish()
			transport := v.api.hc.Transport
			firstPatch := true
			apiPaused := false
			v.api.hc.Transport = pauseRoundTripper(func(req *http.Request) (*http.Response, error) {
				resp, err := transport.RoundTrip(req)
				if err != nil || req.Method != http.MethodPatch || resp.StatusCode != http.StatusNoContent {
					return resp, err
				}
				if firstPatch {
					firstPatch = false
					apiPaused = true
					applied <- req.Context()
					<-release
					if err := req.Context().Err(); err != nil {
						resp.Body.Close()
						return nil, err
					}
				} else {
					apiPaused = false
				}
				return resp, err
			})

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			type result struct {
				state ownsandv1.SandboxState
				err   error
			}
			done := make(chan result, 1)
			go func() {
				info, err := r.Snapshot(ctx, v, snapDir)
				done <- result{info.SourceState, err}
			}()
			select {
			case reqCtx := <-applied:
				cancel()
				if err := reqCtx.Err(); err != nil {
					t.Errorf("pause request ended before its reply: %v", err)
				}
			case got := <-done:
				t.Fatalf("snapshot returned before the pause reply: state %v, error %v", got.state, got.err)
			case <-time.After(5 * time.Second):
				t.Fatal("Firecracker fixture did not acknowledge the pause")
			}
			finish()
			select {
			case got := <-done:
				if !errors.Is(got.err, context.Canceled) || got.state != tc.sourceState {
					t.Fatalf("snapshot returned state %v and error %v, want state %v and context.Canceled", got.state, got.err, tc.sourceState)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("snapshot did not return after the pause reply")
			}
			want := []string{"exec sync", `api PATCH /vm {"state":"Paused"}`, `api PATCH /vm {"state":"Resumed"}`}
			if got := rec.list(); !slices.Equal(got, want) {
				t.Fatalf("snapshot events %q, want %q", got, want)
			}
			v.mu.Lock()
			paused := v.paused
			v.mu.Unlock()
			if paused != tc.rejectResume {
				t.Fatalf("runtime paused = %v, want %v", paused, tc.rejectResume)
			}
			if apiPaused != tc.rejectResume {
				t.Fatalf("fake Firecracker paused = %v, want %v", apiPaused, tc.rejectResume)
			}
		})
	}
}

func TestSnapshotRecoversFromLostPauseReply(t *testing.T) {
	t.Parallel()
	const (
		pause  = `PATCH /vm {"state":"Paused"}`
		read   = "GET / "
		resume = `PATCH /vm {"state":"Resumed"}`
	)
	type step struct {
		request string
		apply   vmAPIState
		drop    bool
		stall   bool
		reject  bool
		exit    bool
	}
	appliedPause := step{request: pause, apply: vmStatePaused, drop: true}
	checkState := step{request: read}
	applyResume := step{request: resume, apply: vmStateRunning}
	rejectResume := step{request: resume, reject: true}
	for _, tc := range []struct {
		name           string
		steps          []step
		apiState       vmAPIState
		pauseErr       error
		cancelCapture  bool
		wantPaused     bool
		wantUncertain  bool
		wantFailureLog bool
	}{
		{
			name: "pause applied and reply lost", steps: []step{appliedPause, checkState, applyResume},
			apiState: vmStateRunning, pauseErr: io.EOF,
		},
		{
			name:     "pause timed out awaiting headers",
			steps:    []step{{request: pause, apply: vmStatePaused, stall: true}, checkState, applyResume},
			apiState: vmStateRunning, pauseErr: context.DeadlineExceeded,
		},
		{
			name: "pause never applied", steps: []step{{request: pause, drop: true}, checkState},
			apiState: vmStateRunning, pauseErr: io.EOF,
		},
		{
			name: "pause explicitly rejected", steps: []step{{request: pause, reject: true}},
			apiState: vmStateRunning,
		},
		{
			name: "capture canceled before lost reply", steps: []step{appliedPause, checkState, applyResume},
			apiState: vmStateRunning, pauseErr: io.EOF, cancelCapture: true,
		},
		{
			name:     "resume rejected and source confirmed paused",
			steps:    []step{appliedPause, checkState, rejectResume, checkState, applyResume},
			apiState: vmStatePaused, pauseErr: io.EOF, wantPaused: true, wantFailureLog: true,
		},
		{
			name:     "resume applied and reply lost",
			steps:    []step{appliedPause, checkState, {request: resume, apply: vmStateRunning, drop: true}, checkState},
			apiState: vmStateRunning, pauseErr: io.EOF,
		},
		{
			name:     "first state check stalled",
			steps:    []step{appliedPause, {request: read, stall: true}, applyResume},
			apiState: vmStateRunning, pauseErr: io.EOF,
		},
		{
			name:     "recovery requests all stalled",
			steps:    []step{appliedPause, {request: read, stall: true}, {request: resume, stall: true}, {request: read, stall: true}, applyResume},
			apiState: vmStatePaused, pauseErr: io.EOF, wantUncertain: true, wantFailureLog: true,
		},
		{
			name: "source exited during pause", steps: []step{{request: pause, drop: true, exit: true}},
			apiState: vmStateRunning, pauseErr: io.EOF,
		},
		{
			name:     "source exited during final state read",
			steps:    []step{appliedPause, checkState, rejectResume, {request: read, exit: true}},
			apiState: vmStatePaused, pauseErr: io.EOF,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, log := newCapturingRuntime(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var next atomic.Int32
			var paused atomic.Bool
			exited := make(chan struct{})
			rec := &recorder{handleAPI: func(w http.ResponseWriter, req *http.Request, body string) {
				i := int(next.Add(1)) - 1
				request := req.Method + " " + req.URL.Path + " " + body
				if i >= len(tc.steps) || request != tc.steps[i].request {
					t.Errorf("unexpected request %d: %s", i, request)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				step := tc.steps[i]
				if step.apply != "" {
					paused.Store(step.apply == vmStatePaused)
				}
				if step.exit {
					close(exited)
				}
				if i == 0 && tc.cancelCapture {
					cancel()
				}
				switch {
				case step.drop:
					dropAPIReply(t, w)
				case step.stall:
					<-req.Context().Done()
				case step.reject:
					w.WriteHeader(http.StatusBadRequest)
				case req.Method == http.MethodGet:
					state := vmStateRunning
					if paused.Load() {
						state = vmStatePaused
					}
					_ = json.NewEncoder(w).Encode(vmState{State: state})
				default:
					w.WriteHeader(http.StatusNoContent)
				}
			}}
			v := startFakeVM(t, r, "s1", rec)
			v.exited = exited
			v.network = ownsandv1.NetworkMode_NETWORK_MODE_NONE
			if errors.Is(tc.pauseErr, context.DeadlineExceeded) {
				v.api.hc.Timeout = 250 * time.Millisecond
			}
			if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("live disk"), 0o600); err != nil {
				t.Fatal(err)
			}

			dir := filepath.Join(t.TempDir(), "snapshot")
			start := time.Now()
			info, err := r.Snapshot(ctx, v, dir)
			if elapsed := time.Since(start); elapsed > snapshotPauseRecoveryTimeout+2*time.Second {
				t.Errorf("snapshot recovery took %v", elapsed)
			}
			if tc.pauseErr != nil {
				if !errors.Is(err, tc.pauseErr) || !strings.Contains(err.Error(), "PATCH /vm") {
					t.Fatalf("snapshot error = %v, want original pause error wrapping %v", err, tc.pauseErr)
				}
			} else if err == nil || !strings.Contains(err.Error(), "PATCH /vm: HTTP 400") {
				t.Fatalf("snapshot error = %v, want the HTTP rejection", err)
			}
			wantState := ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED
			if tc.wantPaused {
				wantState = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
			}
			if info.SourceState != wantState || info.SourceStateUncertain != tc.wantUncertain || v.paused != tc.wantPaused || info.SizeBytes != 0 || info.HasMemoryState {
				t.Fatalf("snapshot info = %+v, runtime paused = %v, want state %v, uncertainty %v, paused %v and no capture",
					info, v.paused, wantState, tc.wantUncertain, tc.wantPaused)
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatalf("snapshot directory has %d entries, error %v", len(files), err)
			}
			if paused.Load() != (tc.apiState == vmStatePaused) {
				t.Errorf("API paused = %v, want state %s", paused.Load(), tc.apiState)
			}
			if logged := log.count(slog.LevelError, "recovery after lost snapshot pause reply failed") > 0; logged != tc.wantFailureLog {
				t.Errorf("recovery failure logged = %v, want %v", logged, tc.wantFailureLog)
			}
			if tc.wantPaused || tc.wantUncertain {
				if err := r.Resume(ctx, v); err != nil || v.paused || paused.Load() {
					t.Fatalf("explicit resume: error %v, runtime paused %v, API paused %v", err, v.paused, paused.Load())
				}
			}
			if got := int(next.Load()); got != len(tc.steps) {
				t.Errorf("API received %d requests, want %d", got, len(tc.steps))
			}
		})
	}
}

func dropAPIReply(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	conn.Close()
}

func TestSnapshotReconcilesLostResumeReply(t *testing.T) {
	t.Parallel()
	const (
		pausedSource    = ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
		unchangedSource = ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED
	)
	for _, tc := range []struct {
		name        string
		applyResume bool
		memory      bool
		stallRead   bool
		exitOnRead  bool
		failCopy    bool
		wantSource  ownsandv1.SandboxState
		wantErr     error
	}{
		{name: "running disk source", applyResume: true, wantSource: unchangedSource},
		{name: "running memory source", applyResume: true, memory: true, wantSource: unchangedSource},
		{name: "resume unapplied", wantSource: pausedSource, wantErr: io.EOF},
		{name: "readback deadline", applyResume: true, stallRead: true, wantSource: pausedSource, wantErr: context.DeadlineExceeded},
		{name: "copy failure and readback deadline", applyResume: true, stallRead: true, failCopy: true, wantSource: pausedSource, wantErr: os.ErrNotExist},
		{name: "source exits during readback", applyResume: true, exitOnRead: true, wantSource: unchangedSource, wantErr: io.EOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newFlushCheckedRuntime(t)
			exited := make(chan struct{})
			var paused atomic.Bool
			var resumes atomic.Int32
			rec := &recorder{handleAPI: func(w http.ResponseWriter, req *http.Request, body string) {
				switch {
				case req.Method == http.MethodGet:
					if tc.stallRead {
						<-req.Context().Done()
						return
					}
					if tc.exitOnRead {
						close(exited)
					}
					state := vmStateRunning
					if paused.Load() {
						state = vmStatePaused
					}
					_ = json.NewEncoder(w).Encode(vmState{State: state})
					return
				case req.URL.Path == "/snapshot/create":
					var capture snapshotCreate
					if err := json.Unmarshal([]byte(body), &capture); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					for _, path := range []string{capture.SnapshotPath, capture.MemFilePath} {
						if err := os.WriteFile(path, []byte("state"), 0o600); err != nil {
							t.Error(err)
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
					}
				case strings.Contains(body, `"Paused"`):
					paused.Store(true)
				case strings.Contains(body, `"Resumed"`):
					if resumes.Add(1) == 1 {
						paused.Store(!tc.applyResume)
						dropAPIReply(t, w)
						return
					}
					paused.Store(false)
				default:
					t.Errorf("unexpected request %s %s: %s", req.Method, req.URL.Path, body)
				}
				w.WriteHeader(http.StatusNoContent)
			}}
			v := startFakeVM(t, r, "resume", rec)
			v.exited = exited
			v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
			if tc.memory {
				v.network = ownsandv1.NetworkMode_NETWORK_MODE_NONE
			}
			if !tc.failCopy {
				if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			dir := filepath.Join(t.TempDir(), "snapshot")
			info, err := r.Snapshot(t.Context(), v, dir)
			if !errors.Is(err, tc.wantErr) || info.SourceState != tc.wantSource || info.SourceStateUncertain != tc.stallRead {
				t.Fatalf("snapshot = %+v, %v, want state %v, uncertainty %v and error %v", info, err, tc.wantSource, tc.stallRead, tc.wantErr)
			}
			if got, want := errors.Is(err, vmruntime.ErrStateUncertain), tc.stallRead && !tc.failCopy; got != want {
				t.Errorf("snapshot error %v wraps state uncertainty = %v, want %v", err, got, want)
			}
			if tc.applyResume && !tc.stallRead && !tc.exitOnRead && v.paused {
				t.Error("runtime cached Paused after Firecracker confirmed Running")
			}
			if tc.wantSource == pausedSource && !v.paused {
				t.Error("runtime lost the conservative paused state")
			}
			if tc.wantErr != nil {
				if info.HasMemoryState || info.SizeBytes != 0 {
					t.Errorf("failed snapshot retained capture metadata: %+v", info)
				}
				return
			}
			wantSize := int64(4)
			if tc.memory {
				wantSize += 10
			}
			if info.SizeBytes != wantSize || info.HasMemoryState != tc.memory {
				t.Errorf("snapshot metadata = %+v, want size %d and memory %v", info, wantSize, tc.memory)
			}
			if !tc.memory {
				before := len(rec.list())
				if _, err := r.Snapshot(t.Context(), v, filepath.Join(t.TempDir(), "next")); err != nil {
					t.Fatal(err)
				}
				want := []string{"exec sync", `api PATCH /vm {"state":"Paused"}`, `api PATCH /vm {"state":"Resumed"}`}
				if got := rec.list()[before:]; !slices.Equal(got, want) {
					t.Errorf("follow-up capture = %q, want %q", got, want)
				}
			}
		})
	}
}

func TestPauseAndExplicitResumeReconcileLostReplies(t *testing.T) {
	t.Parallel()
	r := newFlushCheckedRuntime(t)
	var paused atomic.Bool
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	rec := &recorder{handleAPI: func(w http.ResponseWriter, req *http.Request, body string) {
		if req.Method == http.MethodGet {
			state := vmStateRunning
			if paused.Load() {
				state = vmStatePaused
			}
			_ = json.NewEncoder(w).Encode(vmState{State: state})
			return
		}
		if strings.Contains(body, `"Paused"`) {
			paused.Store(true)
			cancel() // The caller's canceled context must not cancel readback.
		} else {
			paused.Store(false)
		}
		dropAPIReply(t, w)
	}}
	v := startFakeVM(t, r, "transition", rec)
	if err := r.Pause(ctx, v); err != nil || !v.paused || !paused.Load() {
		t.Fatalf("pause = %v, cached paused = %v, live paused = %v", err, v.paused, paused.Load())
	}
	if err := r.Resume(t.Context(), v); err != nil || v.paused || paused.Load() {
		t.Fatalf("resume = %v, cached paused = %v, live paused = %v", err, v.paused, paused.Load())
	}
	want := []string{"exec sync", `api PATCH /vm {"state":"Paused"}`, "api GET / ", `api PATCH /vm {"state":"Resumed"}`, "api GET / "}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Errorf("transition events = %q, want %q", got, want)
	}
}

// A resume that Firecracker rejects after a completed capture fails the
// snapshot, so no READY record is saved for a VM that stays paused.
func TestSnapshotReportsResumeFailure(t *testing.T) {
	r := newFlushCheckedRuntime(t)
	rec := &recorder{rejectResume: true}
	v := startFakeVM(t, r, "s3", rec)
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := r.Snapshot(context.Background(), v, filepath.Join(t.TempDir(), "snap"))
	if err == nil || !strings.Contains(err.Error(), "resume after snapshot") {
		t.Fatalf("snapshot error %v, want a resume error", err)
	}
	if info.SizeBytes != 0 || info.HasMemoryState {
		t.Fatalf("snapshot info %+v, want no capture", info)
	}
	if info.SourceState != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("source state %v, want PAUSED", info.SourceState)
	}
}

// A capture error stays the result when the resume that follows fails too,
// and the runtime still attempts the resume.
func TestSnapshotCaptureErrorWinsOverResumeFailure(t *testing.T) {
	r := newFlushCheckedRuntime(t)
	rec := &recorder{rejectResume: true}
	v := startFakeVM(t, r, "s4", rec)
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	// The source disk is missing, so the copy fails.
	info, err := r.Snapshot(context.Background(), v, filepath.Join(t.TempDir(), "snap"))
	if !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "resume after snapshot") {
		t.Fatalf("snapshot error %v, want the missing disk error", err)
	}
	if info.SourceState != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("source state %v, want PAUSED with the capture error", info.SourceState)
	}
	if got := strings.Join(rec.list(), "\n"); !strings.Contains(got, `"state":"Resumed"`) {
		t.Fatalf("no resume attempted: %q", got)
	}
}

func TestSnapshotCaptureErrorAfterConfirmedResume(t *testing.T) {
	t.Parallel()
	r := newFlushCheckedRuntime(t)
	rec := &recorder{handleAPI: func(w http.ResponseWriter, req *http.Request, body string) {
		switch {
		case req.Method == http.MethodGet:
			_, _ = io.WriteString(w, `{"state":"Running"}`)
		case strings.Contains(body, `"Resumed"`):
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			conn.Close()
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}}
	v := startFakeVM(t, r, "capture", rec)
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	info, err := r.Snapshot(t.Context(), v, filepath.Join(t.TempDir(), "snap"))
	if !errors.Is(err, os.ErrNotExist) || info.SourceState != ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED || v.paused {
		t.Fatalf("snapshot = %+v, %v, paused=%v, want the missing disk error and running VM", info, err, v.paused)
	}
}

// After a rejected resume of a snapshot, the VM is paused for good until
// Firecracker accepts a resume: the runtime still tracks it as paused, so the
// explicit resume that follows reaches the Firecracker API and continues it.
func TestExplicitResumeAfterSnapshotResumeFailure(t *testing.T) {
	r := newFlushCheckedRuntime(t)
	rec := &recorder{rejectResume: true}
	v := startFakeVM(t, r, "s5", rec)
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := r.Snapshot(context.Background(), v, filepath.Join(t.TempDir(), "snap"))
	if err == nil || info.SourceState != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("snapshot info %+v error %v, want a PAUSED outcome with an error", info, err)
	}
	v.mu.Lock()
	paused := v.paused
	v.mu.Unlock()
	if !paused {
		t.Fatal("the runtime tracks the VM as running after the rejected resume")
	}
	resumes := func() int {
		n := 0
		for _, e := range rec.list() {
			if strings.Contains(e, `"state":"Resumed"`) {
				n++
			}
		}
		return n
	}
	before := resumes()
	rec.setRejectResume(false)
	if err := r.Resume(context.Background(), v); err != nil {
		t.Fatalf("explicit resume: %v", err)
	}
	if got := resumes(); got != before+1 {
		t.Fatalf("%d resume API calls, want %d", got, before+1)
	}
	v.mu.Lock()
	paused = v.paused
	v.mu.Unlock()
	if paused {
		t.Fatal("the runtime tracks the VM as paused after the explicit resume")
	}
}

// handshakeListenerCount makes the fixture listener names of one test
// process distinct.
var handshakeListenerCount atomic.Uint64

// newHandshakeListener serves a vsockListener on a unix socket and returns
// the listener with the socket address. The address is an abstract name (a
// leading @), because a path under t.TempDir() can exceed the 108-byte limit
// of unix socket paths. The process ID and the counter keep the names of
// parallel tests and test processes distinct.
func newHandshakeListener(t *testing.T, timeout time.Duration) (*vsockListener, string) {
	t.Helper()
	path := fmt.Sprintf("@ownsand-fcrt-hs-%d-%d", os.Getpid(), handshakeListenerCount.Add(1))
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	vl := newVsockListenerWithTimeout(l, timeout)
	t.Cleanup(func() { vl.Close() })
	return vl, path
}

// readUntilClosed reports whether the peer closes c within wait. A close that
// finds unread bytes in the peer's receive queue (a CONNECT line that the
// handshake goroutine has not read yet) resets the unix socket, so the read
// ends with ECONNRESET instead of EOF. Both mean the peer closed the socket.
func readUntilClosed(t *testing.T, c net.Conn, wait time.Duration) bool {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(wait)); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	_, err := c.Read(b[:])
	return errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET)
}

// Close of the fixture listener closes an accepted socket whose CONNECT line
// is incomplete, and does not wait for the handshake deadline.
func TestVsockListenerCloseClosesIncompleteHandshake(t *testing.T) {
	t.Parallel()
	vl, path := newHandshakeListener(t, time.Minute)
	accepted := make(chan error, 1)
	go func() {
		_, err := vl.Accept()
		accepted <- err
	}()

	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Send part of the CONNECT line and hold the socket open.
	if _, err := c.Write([]byte("CONNECT 1")); err != nil {
		t.Fatal(err)
	}
	// Wait until Accept has tracked the socket.
	deadline := time.Now().Add(5 * time.Second)
	for {
		vl.mu.Lock()
		n := len(vl.pending)
		vl.mu.Unlock()
		if n == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the listener did not track the pending socket")
		}
		time.Sleep(time.Millisecond)
	}

	closed := make(chan struct{})
	go func() {
		vl.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not complete with an incomplete handshake held open")
	}
	if !readUntilClosed(t, c, 5*time.Second) {
		t.Fatal("Close left the incomplete handshake socket open")
	}
	select {
	case err := <-accepted:
		if err == nil {
			t.Fatal("Accept returned a connection after the handshake failed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Accept did not return after Close")
	}
}

// A handshake that does not complete before the deadline fails, and the
// listener closes the socket instead of leaving it open.
func TestVsockListenerClosesSocketOnHandshakeTimeout(t *testing.T) {
	t.Parallel()
	vl, path := newHandshakeListener(t, 50*time.Millisecond)
	go vl.Accept() // Returns when the test cleanup closes the listener.

	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("CONNECT 1")); err != nil {
		t.Fatal(err)
	}
	if !readUntilClosed(t, c, 5*time.Second) {
		t.Fatal("the listener kept a socket open after the handshake deadline")
	}
	vl.mu.Lock()
	defer vl.mu.Unlock()
	if len(vl.pending) != 0 {
		t.Fatalf("the listener still tracks %d socket(s) after the handshake failed", len(vl.pending))
	}
}

// Control: a complete handshake reaches the caller of Accept, and the
// handshake deadline does not apply to the connection afterwards.
func TestVsockListenerCompleteHandshakeReachesHandler(t *testing.T) {
	t.Parallel()
	const timeout = 100 * time.Millisecond
	vl, path := newHandshakeListener(t, timeout)
	got := make(chan string, 1)
	done := make(chan struct{})
	// The client socket closes before this cleanup runs. Together with the
	// listener close, that releases the handler from Accept or from its read.
	t.Cleanup(func() {
		vl.Close()
		select {
		case <-done:
		case <-time.After(fixtureHandshakeTimeout):
			t.Error("the handler goroutine did not exit")
		}
	})
	go func() {
		defer close(done)
		c, err := vl.Accept()
		if err != nil {
			got <- "accept: " + err.Error()
			return
		}
		defer c.Close()
		// Read after the handshake deadline has passed. A deadline left on
		// the connection would fail this read.
		time.Sleep(2 * timeout)
		buf := make([]byte, 4)
		if _, err := io.ReadFull(c, buf); err != nil {
			got <- "read: " + err.Error()
			return
		}
		got <- string(buf)
	}()

	c, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Bound the handshake exchange on the client side only. A new deadline on
	// the accepted connection would hide a leftover handshake deadline.
	if err := c.SetDeadline(time.Now().Add(fixtureHandshakeTimeout)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("CONNECT 1\n")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, len("OK 1\n"))
	if _, err := io.ReadFull(c, reply); err != nil {
		t.Fatalf("read handshake reply: %v", err)
	}
	if string(reply) != "OK 1\n" {
		t.Fatalf("handshake reply = %q", reply)
	}
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-got:
		if v != "ping" {
			t.Fatalf("handler read %q, want ping", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not receive the connection")
	}
}
