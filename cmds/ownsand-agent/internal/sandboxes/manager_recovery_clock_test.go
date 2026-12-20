// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// clockCall is one SetClock request that the fake guest helper received.
type clockCall struct {
	now         time.Time
	hasDeadline bool
	// managerLocked reports that the manager mutex was held while the guest
	// handled the request.
	managerLocked bool
}

// fakeClockGuest is a guest helper that records SetClock requests and serves
// them over HTTP/2 on in-memory connections.
type fakeClockGuest struct {
	ownsandv1connect.UnimplementedGuestServiceHandler
	m *Manager

	mu    sync.Mutex
	err   error
	calls []clockCall

	conns chan net.Conn
}

func newFakeClockGuest(t *testing.T) *fakeClockGuest {
	t.Helper()
	g := &fakeClockGuest{conns: make(chan net.Conn)}
	_, handler := ownsandv1connect.NewGuestServiceHandler(g)
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	server := &http.Server{Protocols: &protocols, Handler: handler}
	done := make(chan struct{})
	t.Cleanup(func() {
		close(done)
		_ = server.Close()
	})
	go func() { _ = server.Serve(&pipeListener{conns: g.conns, done: done}) }()
	return g
}

// dial connects the manager to the fake guest.
func (g *fakeClockGuest) dial(ctx context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case g.conns <- server:
		return client, nil
	case <-ctx.Done():
		_ = client.Close()
		_ = server.Close()
		return nil, ctx.Err()
	}
}

func (g *fakeClockGuest) SetClock(ctx context.Context, req *connect.Request[ownsandv1.SetClockRequest]) (*connect.Response[ownsandv1.SetClockResponse], error) {
	_, hasDeadline := ctx.Deadline()
	locked := false
	if g.m != nil {
		if g.m.mu.TryLock() {
			g.m.mu.Unlock()
		} else {
			locked = true
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, clockCall{now: req.Msg.GetNow().AsTime(), hasDeadline: hasDeadline, managerLocked: locked})
	if g.err != nil {
		return nil, g.err
	}
	return connect.NewResponse(&ownsandv1.SetClockResponse{}), nil
}

func (g *fakeClockGuest) setErr(err error) {
	g.mu.Lock()
	g.err = err
	g.mu.Unlock()
}

func (g *fakeClockGuest) received() []clockCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]clockCall(nil), g.calls...)
}

// pipeListener accepts the server ends of in-memory connections.
type pipeListener struct {
	conns chan net.Conn
	done  chan struct{}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *pipeListener) Close() error   { return nil }
func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "fake-guest" }

// newClockEnv returns an environment whose VMs reach a fake guest helper. The
// fake runtime advances the host clock by one minute at every pause or resume,
// so a clock value that was sampled before a resume differs from one that was
// sampled after it.
func newClockEnv(t *testing.T) (*env, *fakeClockGuest, *lockedBuffer) {
	t.Helper()
	logs := &lockedBuffer{}
	e := newEnvWithLogger(t, slog.New(slog.NewTextHandler(logs, nil)))
	guest := newFakeClockGuest(t)
	guest.m = e.m
	e.rt.guestDial = guest.dial
	e.rt.beforePauseResume = func() { e.clk.Advance(time.Minute) }
	return e, guest, logs
}

// TestRecoveryResumeSetsTheGuestClock checks that a resume that undoes a failed
// pause, immediately or on a later housekeeping tick, sets the guest clock
// once from the host time after the resume, and that a clock failure changes
// neither the returned revision error nor the recovered state.
func TestRecoveryResumeSetsTheGuestClock(t *testing.T) {
	t.Parallel()
	for _, clockFails := range []bool{false, true} {
		name := "clock succeeds"
		if clockFails {
			name = "clock fails"
		}
		t.Run("rollback/"+name, func(t *testing.T) {
			t.Parallel()
			e, guest, logs := newClockEnv(t)
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			if calls := guest.received(); len(calls) != 0 {
				t.Fatalf("create made %d clock calls; want none", len(calls))
			}
			if clockFails {
				guest.setErr(connect.NewError(connect.CodeUnavailable, errors.New("clock denied")))
			}
			before := e.m.StateEntry(id)
			restore := failRevisions(t, e.st)
			_, err := e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: id})
			restore()
			if err == nil || !strings.Contains(err.Error(), "sandboxes: persist revision:") || strings.Contains(err.Error(), "clock denied") {
				t.Fatalf("pause error = %v; want only the revision error", err)
			}
			calls := guest.received()
			if len(calls) != 1 {
				t.Fatalf("rollback made %d clock calls; want 1", len(calls))
			}
			assertRecoveryClockCall(t, calls[0], e.clk.Now())
			if paused, _, resumes := e.rt.vmState(id); paused || resumes != 1 {
				t.Fatalf("VM paused=%v after %d resumes; want a resumed VM", paused, resumes)
			}
			if after := e.m.StateEntry(id); !proto.Equal(after, before) {
				t.Fatalf("record after rollback = %v; want unchanged %v", after, before)
			}
			assertClockWarning(t, logs, clockFails)
		})

		t.Run("housekeeping/"+name, func(t *testing.T) {
			t.Parallel()
			e, guest, logs := newClockEnv(t)
			id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
			before := e.m.StateEntry(id)
			restore := failRevisions(t, e.st)
			e.rt.resumeErr = errors.New("injected undo failure")
			_, err := e.m.Pause(t.Context(), &ownsandv1.PauseSandboxCommand{SandboxId: id})
			restore()
			if err == nil || !strings.Contains(err.Error(), "sandboxes: persist revision:") {
				t.Fatalf("pause error = %v; want the revision error", err)
			}
			// A failed runtime resume makes no clock call, also on a later tick.
			e.tickAndWait()
			if calls := guest.received(); len(calls) != 0 {
				t.Fatalf("failed resumes made %d clock calls; want none", len(calls))
			}
			if clockFails {
				guest.setErr(connect.NewError(connect.CodeUnavailable, errors.New("clock denied")))
			}
			e.rt.resumeErr = nil
			e.clk.Advance(30 * time.Second)
			e.tickAndWait()
			calls := guest.received()
			if len(calls) != 1 {
				t.Fatalf("recovery made %d clock calls; want 1", len(calls))
			}
			assertRecoveryClockCall(t, calls[0], e.clk.Now())
			if paused, _, _ := e.rt.vmState(id); paused {
				t.Fatal("VM is still paused after the recovery tick")
			}
			if after := e.m.StateEntry(id); !proto.Equal(after, before) {
				t.Fatalf("record after recovery = %v; want unchanged %v", after, before)
			}
			if entry, known := e.m.PauseResumeFenceEntry(id); !known || !proto.Equal(entry, before) {
				t.Fatalf("fence after recovery = %v, known=%v; want %v", entry, known, before)
			}
			assertClockWarning(t, logs, clockFails)
			// The settled sandbox makes no further clock call.
			e.tickAndWait()
			if calls := guest.received(); len(calls) != 1 {
				t.Fatalf("a settled tick made %d clock calls in total; want 1", len(calls))
			}
		})
	}
}

// TestRecoveryPauseDoesNotSetTheGuestClock checks that a pause that undoes a
// failed resume, immediately or on a later tick, makes no clock call beyond
// the single one of the explicit resume.
func TestRecoveryPauseDoesNotSetTheGuestClock(t *testing.T) {
	t.Parallel()
	e, guest, _ := newClockEnv(t)
	ctx := t.Context()
	id := e.create(10*time.Minute, 2*time.Hour).GetSandboxId()
	if _, err := e.m.Pause(ctx, &ownsandv1.PauseSandboxCommand{SandboxId: id}); err != nil {
		t.Fatal(err)
	}
	before := e.m.StateEntry(id)
	restore := breakFile(t, e.st.Path(store.AgentFile))
	e.rt.pauseErr = errors.New("injected undo failure")
	_, err := e.m.Resume(ctx, &ownsandv1.ResumeSandboxCommand{SandboxId: id})
	restore()
	if err == nil || !errors.Is(err, e.rt.pauseErr) {
		t.Fatalf("resume error = %v; want the revision and undo errors", err)
	}
	// The explicit resume sets the clock once, as its contract requires.
	if calls := guest.received(); len(calls) != 1 {
		t.Fatalf("explicit resume made %d clock calls; want 1", len(calls))
	}
	e.rt.pauseErr = nil
	e.tickAndWait()
	if paused, _, _ := e.rt.vmState(id); !paused {
		t.Fatal("recovery tick did not pause the VM")
	}
	if after := e.m.StateEntry(id); !proto.Equal(after, before) {
		t.Fatalf("record after recovery = %v; want unchanged %v", after, before)
	}
	if calls := guest.received(); len(calls) != 1 {
		t.Fatalf("recovery pause made %d clock calls in total; want 1", len(calls))
	}
}

// assertRecoveryClockCall checks the guest clock call of a recovery resume:
// the time is the host time after the resume, the call has its own deadline
// and the manager mutex is free.
func assertRecoveryClockCall(t *testing.T, call clockCall, want time.Time) {
	t.Helper()
	if !call.now.Equal(want) {
		t.Fatalf("guest clock set to %v; want the host time after the resume, %v", call.now, want)
	}
	if !call.hasDeadline {
		t.Fatal("clock call has no deadline")
	}
	if call.managerLocked {
		t.Fatal("clock call ran while the manager mutex was held")
	}
}

func assertClockWarning(t *testing.T, logs *lockedBuffer, want bool) {
	t.Helper()
	if got := strings.Contains(logs.String(), "set guest clock after resume failed"); got != want {
		t.Fatalf("clock warning logged = %v; want %v\n%s", got, want, logs.String())
	}
}
