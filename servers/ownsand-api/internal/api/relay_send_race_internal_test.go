// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

// sendRaceHarness forwards one request frame over a real relay connection
// whose transport send for that frame the test pauses. The caller context
// ends while the confirmation wait is paused, and then the connection closes
// or the transport send fails, so the waiter resumes with both conditions
// ready. Nothing here depends on timing.
type sendRaceHarness struct {
	t       *testing.T
	plane   *DataPlane
	conn    *relay.Conn
	call    *relayCall
	request *ownsandv1.DataFrame
	logs    *bytes.Buffer

	entered chan struct{}
	gate    chan struct{}
	release func(err error)
	sendErr error
}

func newSendRaceHarness(t *testing.T, procedure string, request *ownsandv1.DataFrame) *sendRaceHarness {
	t.Helper()
	limits := relay.Limits{StreamBuffer: datapath.MinWindowSize, MaxStreamsPerConn: 4, MaxStreamsPerGrant: 4, Keepalive: time.Minute, IdleTimeout: time.Hour}
	h := &sendRaceHarness{
		t: t, request: request, logs: &bytes.Buffer{},
		entered: make(chan struct{}), gate: make(chan struct{}),
	}
	var once sync.Once
	h.release = func(err error) { once.Do(func() { h.sendErr = err; close(h.gate) }) }
	h.conn = relay.NewConn(context.Background(), "device", 1, limits)
	done := make(chan struct{})
	credit := make(chan *ownsandv1.DataFrame, 1)
	recv := func() (*ownsandv1.DataFrame, error) {
		select {
		case f := <-credit:
			return f, nil
		case <-done:
			return nil, errors.New("test finished")
		}
	}
	send := func(f *ownsandv1.DataFrame) error {
		if f != request {
			return nil
		}
		close(h.entered)
		<-h.gate
		return h.sendErr
	}
	runEnd := make(chan error, 1)
	go func() { runEnd <- h.conn.Run(recv, send) }()
	t.Cleanup(func() {
		h.release(nil)
		close(done)
		h.conn.Close(errors.New("test finished"))
		<-runEnd
	})
	stream, err := h.conn.Open(context.Background(), "grant-1", "sandbox")
	if err != nil {
		t.Fatal(err)
	}
	// The agent grants credit for the opened stream so that the request frame
	// passes admission and reaches the writer. The grant must follow the open:
	// the connection drops a window update for an unknown stream.
	credit <- datapath.MustNewFrame(stream.ID, "sandbox", &ownsandv1.RelayWindowUpdate{IncrementBytes: datapath.MinWindowSize})
	h.plane = &DataPlane{
		S:      &Service{Logger: slog.New(slog.NewJSONHandler(h.logs, nil)), Now: time.Now},
		Timing: RelayTiming{Rotation: time.Hour, Keepalive: 20 * time.Millisecond, Acceptance: time.Minute, RequestDeadline: time.Minute},
	}
	h.call = &relayCall{procedure: procedure, grant: &grants.Grant{ID: "grant-1"}, stream: stream, start: time.Now()}
	return h
}

// raceFailure ends the paused transport send.
type raceFailure struct {
	name string
	fail func(h *sendRaceHarness)
}

var raceFailures = []raceFailure{
	{"connection closed", func(h *sendRaceHarness) { h.conn.Close(relay.ErrConnClosed) }},
	{"transport failure", func(h *sendRaceHarness) { h.release(errors.New("transport send failed")) }},
}

// callerEnd is a caller context whose Err reports the end before its Done
// channel closes, like a caller that ended while the waiter was still
// asleep: the waiter wakes only for the connection failure, so it sees the
// failure and the ended caller together.
type callerEnd struct {
	name string
	want connect.Code
	code string
	err  error
}

var callerEnds = []callerEnd{
	{"canceled", connect.CodeCanceled, "canceled", context.Canceled},
	{"deadline", connect.CodeDeadlineExceeded, "deadline_exceeded", context.DeadlineExceeded},
}

type endingContext struct {
	context.Context
	mu  sync.Mutex
	err error
}

func (c *endingContext) end(err error) {
	c.mu.Lock()
	c.err = err
	c.mu.Unlock()
}

func (c *endingContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

func (h *sendRaceHarness) awaitEntered() {
	h.t.Helper()
	select {
	case <-h.entered:
	case <-time.After(10 * time.Second):
		h.t.Fatal("the writer never started the transport send of the request frame")
	}
}

func (h *sendRaceHarness) logCode() string {
	h.t.Helper()
	for _, line := range strings.Split(h.logs.String(), "\n") {
		var rec struct {
			Msg  string `json:"msg"`
			Code string `json:"code"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Msg == "relay_rpc" {
			return rec.Code
		}
	}
	h.t.Fatalf("no relay_rpc log record in %q", h.logs.String())
	return ""
}

// raceRequests returns a constructor per procedure. Each subtest builds its
// own frame because the relay assigns the stream ID to the frame it sends.
func raceRequests() map[string]func() *ownsandv1.DataFrame {
	return map[string]func() *ownsandv1.DataFrame{
		"Exec":       func() *ownsandv1.DataFrame { return datapath.MustNewFrame(0, "", &ownsandv1.ExecRequest{}) },
		"AttachExec": func() *ownsandv1.DataFrame { return datapath.MustNewFrame(0, "", &ownsandv1.AttachExecRequest{}) },
		"ReadFile":   func() *ownsandv1.DataFrame { return datapath.MustNewFrame(0, "", &ownsandv1.ReadFileRequest{}) },
	}
}

func waitRaceResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the forwarding call did not return")
		return nil
	}
}

// TestSendRequestCallerEndBeatsConnectionFailure checks that a caller that
// was canceled or past its deadline while the confirmation wait was paused is
// reported as such when the connection then fails: the wait resumes with
// ErrConnClosed, and sendRequest must not turn that into unavailable.
func TestSendRequestCallerEndBeatsConnectionFailure(t *testing.T) {
	t.Parallel()
	for name, newRequest := range raceRequests() {
		for _, failure := range raceFailures {
			for _, end := range callerEnds {
				t.Run(name+"/"+failure.name+"/"+end.name, func(t *testing.T) {
					t.Parallel()
					request := newRequest()
					h := newSendRaceHarness(t, "/delino.ownsand.v1.RelayService/"+name, request)
					ctx := &endingContext{Context: context.Background()}
					done := make(chan error, 1)
					go func() {
						done <- h.plane.sendRequest(ctx, h.call, request, time.Now().Add(time.Minute), nil, h.plane.Timing.Acceptance)
					}()
					h.awaitEntered()
					ctx.end(end.err)
					failure.fail(h)
					err := waitRaceResult(t, done)
					if !errors.Is(err, end.err) {
						t.Fatalf("sendRequest = %v, want %v", err, end.err)
					}
				})
			}
		}
	}
}

// TestSendRequestConnectionFailureWithLiveCaller is the control: a live
// caller still gets unavailable for a connection failure.
func TestSendRequestConnectionFailureWithLiveCaller(t *testing.T) {
	t.Parallel()
	for name, newRequest := range raceRequests() {
		for _, failure := range raceFailures {
			t.Run(name+"/"+failure.name, func(t *testing.T) {
				t.Parallel()
				request := newRequest()
				h := newSendRaceHarness(t, "/delino.ownsand.v1.RelayService/"+name, request)
				done := make(chan error, 1)
				go func() {
					done <- h.plane.sendRequest(context.Background(), h.call, request, time.Now().Add(time.Minute), nil, h.plane.Timing.Acceptance)
				}()
				h.awaitEntered()
				failure.fail(h)
				err := waitRaceResult(t, done)
				if connect.CodeOf(err) != connect.CodeUnavailable {
					t.Fatalf("sendRequest = %v, want unavailable", err)
				}
			})
		}
	}
}

// TestServeStreamCallerEndBeatsConnectionFailure checks the result and the
// relay_rpc log of the whole streaming handler for the same race.
func TestServeStreamCallerEndBeatsConnectionFailure(t *testing.T) {
	t.Parallel()
	for name, newRequest := range raceRequests() {
		for _, failure := range raceFailures {
			for _, end := range callerEnds {
				t.Run(name+"/"+failure.name+"/"+end.name, func(t *testing.T) {
					t.Parallel()
					request := newRequest()
					h := newSendRaceHarness(t, "/delino.ownsand.v1.RelayService/"+name, request)
					ctx := &endingContext{Context: context.Background()}
					done := make(chan error, 1)
					go func() {
						done <- h.plane.serveStream(ctx, h.call, time.Now().Add(time.Minute), request, execEvents(func(*ownsandv1.ExecEvent) error { return nil }))
					}()
					h.awaitEntered()
					ctx.end(end.err)
					failure.fail(h)
					err := waitRaceResult(t, done)
					if !errors.Is(err, end.err) {
						t.Fatalf("serveStream = %v, want %v", err, end.err)
					}
					if got := h.logCode(); got != end.code {
						t.Errorf("logged code = %q, want %q", got, end.code)
					}
				})
			}
		}
	}
}

// TestServeStreamConnectionFailureWithLiveCaller is the control for the
// streaming handler: a live caller still gets unavailable, also in the log.
func TestServeStreamConnectionFailureWithLiveCaller(t *testing.T) {
	t.Parallel()
	for name, newRequest := range raceRequests() {
		for _, failure := range raceFailures {
			t.Run(name+"/"+failure.name, func(t *testing.T) {
				t.Parallel()
				request := newRequest()
				h := newSendRaceHarness(t, "/delino.ownsand.v1.RelayService/"+name, request)
				done := make(chan error, 1)
				go func() {
					done <- h.plane.serveStream(context.Background(), h.call, time.Now().Add(time.Minute), request, execEvents(func(*ownsandv1.ExecEvent) error { return nil }))
				}()
				h.awaitEntered()
				failure.fail(h)
				err := waitRaceResult(t, done)
				if connect.CodeOf(err) != connect.CodeUnavailable {
					t.Fatalf("serveStream = %v, want unavailable", err)
				}
				if got := h.logCode(); got != "unavailable" {
					t.Errorf("logged code = %q, want unavailable", got)
				}
			})
		}
	}
}
