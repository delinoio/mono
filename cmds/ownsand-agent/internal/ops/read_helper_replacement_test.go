// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package ops_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/ops"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-guest/guest"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// replaceableGuest is the sandbox manager with a guest helper that the test
// can replace, like a supervisor that restarts the helper in the guest.
type replaceableGuest struct {
	*sandboxes.Manager
	client *atomic.Pointer[guestclient.Client]
}

func (r replaceableGuest) Guest(string) (*guestclient.Client, bool) {
	return r.client.Load(), true
}

// cuttableListener can end its connections without a helper shutdown.
type cuttableListener struct {
	net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func (l *cuttableListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.mu.Lock()
		l.conns = append(l.conns, c)
		l.mu.Unlock()
	}
	return c, err
}

func (l *cuttableListener) cut() {
	l.Close()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.conns {
		c.Close()
	}
}

// startHelper starts a guest helper on stateDir. The returned function ends it
// abruptly: it can no longer update a read marker and its streams break.
func startHelper(t *testing.T, stateDir string, now func() time.Time) (*guestclient.Client, func()) {
	t.Helper()
	_, client, stop := startHelperServer(t, stateDir, now)
	return client, stop
}

// startHelperServer is startHelper with the server, so that a test can run a
// guest sweep at its controllable clock.
func startHelperServer(t *testing.T, stateDir string, now func() time.Time) (*guest.Server, *guestclient.Client, func()) {
	t.Helper()
	srv, err := guest.New(guest.Config{
		Version: "test", StateDir: stateDir, Clock: guest.ClockModeIgnore, Now: now,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		srv.Close()
		t.Fatal(err)
	}
	l := &cuttableListener{Listener: tcp}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		srv.Run(ctx, l)
	}()
	stop := sync.OnceFunc(func() {
		srv.Close()
		l.cut()
		cancel()
		<-done
	})
	t.Cleanup(stop)
	addr := tcp.Addr().String()
	return srv, guestclient.New(func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}), stop
}

// The device keeps the record of an open read for longer than its retention,
// and a prompt continuation reaches the replacement helper, which aborts it
// because the snapshot was lost.
func TestReadContinuationReachesReplacementHelperAndAborts(t *testing.T) {
	t.Parallel()
	var client atomic.Pointer[guestclient.Client]
	e := newEnvWith(t, envOptions{frozenClock: true, wrap: func(m *sandboxes.Manager) ops.Sandboxes {
		return replaceableGuest{Manager: m, client: &client}
	}})
	state := t.TempDir()
	first, stopFirst := startHelper(t, state, e.clk.Now)
	client.Store(first)

	path := filepath.Join(t.TempDir(), "data")
	const size = 32 << 20
	if err := os.WriteFile(path, bytes.Repeat([]byte("a"), size), 0o600); err != nil {
		t.Fatal(err)
	}
	req := e.readReq(path)
	s := &holdFileReadSink{started: make(chan struct{}), release: make(chan struct{})}
	ctx, cancel := context.WithTimeout(context.Background(), waitBound)
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.d.Handle(ctx, ops.Request{
			Frame: datapath.MustNewFrame(7, req.GetSandboxId(), req), SandboxID: req.GetSandboxId(),
		}, s)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	select {
	case <-s.started:
	case <-ctx.Done():
		t.Fatal("timed out waiting for the first read response")
	}

	// The read stays open past the retention of the device and of the helper.
	e.clk.Advance(time.Hour)
	e.d.Sweep()
	stopFirst()
	if err := os.WriteFile(path, bytes.Repeat([]byte("b"), size), 0o600); err != nil {
		t.Fatal(err)
	}
	second, _ := startHelper(t, state, e.clk.Now)
	client.Store(second)
	close(s.release)
	<-done

	// The release refreshed the record, so this sweep keeps it. Without the
	// record the hour-old read_id would be rejected by the agent itself.
	e.d.Sweep()
	req.Offset = 1 << 20
	out, frames, accepted := e.handle(req, nil)
	if !accepted || out.Error.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
		t.Fatalf("continuation after the replacement: outcome %+v, accepted %v, want aborted", out, accepted)
	}
	for _, f := range frames {
		if f.GetFileReadEvent().GetChunk() != nil {
			t.Fatal("the continuation sent bytes before it aborted")
		}
	}
}
