// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeUnixListener reports a unix address and blocks in Accept until Close.
type fakeUnixListener struct {
	addr   net.Addr
	closed chan struct{}
	once   sync.Once
}

func newFakeUnixListener(path string) *fakeUnixListener {
	return &fakeUnixListener{addr: &net.UnixAddr{Name: path, Net: "unix"}, closed: make(chan struct{})}
}

func (l *fakeUnixListener) Accept() (net.Conn, error) {
	<-l.closed
	return nil, net.ErrClosed
}

func (l *fakeUnixListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *fakeUnixListener) Addr() net.Addr { return l.addr }

// runServingEvent runs the server on l until the serving event is logged,
// stops it and returns the logged JSON lines.
func runServingEvent(t *testing.T, l net.Listener) []map[string]any {
	t.Helper()
	out := &syncBuffer{}
	srv, err := New(Config{
		StateDir:          t.TempDir(),
		Version:           "test",
		Clock:             ClockModeIgnore,
		KeepaliveInterval: time.Hour,
		SweepInterval:     time.Hour,
		Logger:            slog.New(slog.NewJSONHandler(out, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- srv.Run(ctx, l) }()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(out.String(), "guest helper serving") {
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("serving event was not logged")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after shutdown")
	}
	var events []map[string]any
	dec := json.NewDecoder(strings.NewReader(out.String()))
	for {
		var ev map[string]any
		if err := dec.Decode(&ev); err != nil {
			if err != io.EOF {
				t.Fatalf("decode log: %v", err)
			}
			break
		}
		events = append(events, ev)
	}
	return events
}

func servingEvent(t *testing.T, events []map[string]any) map[string]any {
	t.Helper()
	for _, ev := range events {
		if ev["msg"] == "guest helper serving" {
			return ev
		}
	}
	t.Fatalf("no serving event in %v", events)
	return nil
}

func TestServingEventOmitsUnixSocketPath(t *testing.T) {
	t.Parallel()
	l := newFakeUnixListener("/fixture/guest.sock")
	events := runServingEvent(t, l)
	ev := servingEvent(t, events)
	if ev["network"] != "unix" {
		t.Fatalf("network = %v, want unix", ev["network"])
	}
	if _, ok := ev["address"]; ok {
		t.Fatalf("serving event has an address field: %v", ev)
	}
	for _, e := range events {
		raw, _ := json.Marshal(e)
		if strings.Contains(string(raw), "/fixture") || strings.Contains(string(raw), "guest.sock") {
			t.Fatalf("log event leaks the socket path: %s", raw)
		}
	}
}

func TestServingEventReportsTCPNetwork(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	// Close the loopback socket even when runServingEvent fails during setup,
	// before the server owns the listener. A second close after the server
	// shut down returns an error that is ignored here.
	t.Cleanup(func() { _ = l.Close() })
	events := runServingEvent(t, l)
	ev := servingEvent(t, events)
	if ev["network"] != "tcp" {
		t.Fatalf("network = %v, want tcp", ev["network"])
	}
	if _, ok := ev["address"]; ok {
		t.Fatalf("serving event has an address field: %v", ev)
	}
}

// failingAcceptListener returns err from Accept at once.
type failingAcceptListener struct {
	fakeUnixListener
	err error
}

func (l *failingAcceptListener) Accept() (net.Conn, error) { return nil, l.err }

// TestServeFailureOmitsUnixSocketPath checks that the error of a failed
// accept names the operation and the cause but not the socket path.
func TestServeFailureOmitsUnixSocketPath(t *testing.T) {
	t.Parallel()
	const socketPath = "/fixture/guest-secret.sock"
	cause := errors.New("accept4: synthetic failure")
	l := &failingAcceptListener{
		fakeUnixListener: *newFakeUnixListener(socketPath),
		err: &net.OpError{
			Op:   "accept",
			Net:  "unix",
			Addr: &net.UnixAddr{Name: socketPath, Net: "unix"},
			Err:  cause,
		},
	}
	srv, err := New(Config{
		StateDir:          t.TempDir(),
		Version:           "test",
		Clock:             ClockModeIgnore,
		KeepaliveInterval: time.Hour,
		SweepInterval:     time.Hour,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	result := make(chan error, 1)
	go func() { result <- srv.Run(context.Background(), l) }()
	var runErr error
	select {
	case runErr = <-result:
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after the accept failure")
	}
	if runErr == nil {
		t.Fatal("Run returned nil after the accept failure")
	}
	msg := runErr.Error()
	if !strings.Contains(msg, "accept") || !strings.Contains(msg, cause.Error()) {
		t.Fatalf("error %q does not name the operation and the cause", msg)
	}
	if strings.Contains(msg, "/fixture") || strings.Contains(msg, "guest-secret") {
		t.Fatalf("error leaks the socket path: %q", msg)
	}
	if !errors.Is(runErr, cause) {
		t.Fatalf("error %v does not match the cause", runErr)
	}
}

// temporaryAcceptListener fails its first Accept with a temporary error and
// then blocks until Close, so that net/http logs the retry warning.
type temporaryAcceptListener struct {
	fakeUnixListener
	err      error
	accepted chan struct{}
	calls    int
	mu       sync.Mutex
}

func (l *temporaryAcceptListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	l.calls++
	n := l.calls
	l.mu.Unlock()
	if n == 1 {
		return nil, l.err
	}
	if n == 2 {
		close(l.accepted)
	}
	<-l.closed
	return nil, net.ErrClosed
}

// TestTemporaryAcceptWarningOmitsUnixSocketPath checks that the warning of a
// temporary accept failure names the operation and the cause but not the
// socket path, and that the server still retries the accept.
func TestTemporaryAcceptWarningOmitsUnixSocketPath(t *testing.T) {
	t.Parallel()
	const socketPath = "/fixture/guest-secret.sock"
	l := &temporaryAcceptListener{
		fakeUnixListener: *newFakeUnixListener(socketPath),
		accepted:         make(chan struct{}),
		err: &net.OpError{
			Op:   "accept",
			Net:  "unix",
			Addr: &net.UnixAddr{Name: socketPath, Net: "unix"},
			Err:  temporaryCause{},
		},
	}
	out := &syncBuffer{}
	srv, err := New(Config{
		StateDir:          t.TempDir(),
		Version:           "test",
		Clock:             ClockModeIgnore,
		KeepaliveInterval: time.Hour,
		SweepInterval:     time.Hour,
		Logger:            slog.New(slog.NewJSONHandler(out, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- srv.Run(ctx, l) }()
	select {
	case <-l.accepted:
	case <-time.After(30 * time.Second):
		cancel()
		t.Fatal("the server did not retry the accept after a temporary error")
	}
	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return after shutdown")
	}
	logged := out.String()
	if !strings.Contains(logged, "Accept error") || !strings.Contains(logged, "retrying in") || !strings.Contains(logged, temporaryCause{}.Error()) {
		t.Fatalf("log does not hold the retry warning with the cause: %s", logged)
	}
	if strings.Contains(logged, "/fixture") || strings.Contains(logged, "guest-secret") {
		t.Fatalf("log leaks the socket path: %s", logged)
	}
}

// temporaryCause is a cause that reports a temporary failure, like EMFILE.
type temporaryCause struct{}

func (temporaryCause) Error() string   { return "accept4: synthetic temporary failure" }
func (temporaryCause) Temporary() bool { return true }
func (temporaryCause) Timeout() bool   { return false }
