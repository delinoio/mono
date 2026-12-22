// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// execsCleanupWait bounds the cleanup wait for running execs. A stuck exec
// then fails the test instead of blocking until the test binary times out.
const execsCleanupWait = 30 * time.Second

// waitGroupDone reports whether wg finished within d. When it did not, the
// waiting goroutine stays until wg finishes.
func waitGroupDone(wg *sync.WaitGroup, d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// shutdownRig is a server whose Run the test ends itself.
type shutdownRig struct {
	srv            *Server
	client         ownsandv1connect.GuestServiceClient
	clock          *fakeClock
	stop           context.CancelFunc
	listenerClosed <-chan struct{}
	// addr is the address the server listens on.
	addr string
	// result receives the return value of Run.
	result chan error
}

type shutdownListener struct {
	net.Listener
	closed chan struct{}
}

func (l *shutdownListener) Close() error {
	err := l.Listener.Close()
	if err == nil {
		close(l.closed)
	}
	return err
}

func startShutdownRig(t *testing.T) *shutdownRig {
	t.Helper()
	return startShutdownRigWith(t, func(l net.Listener) net.Listener { return l })
}

// startShutdownRigWith starts the rig with the listener that wrap returns for
// the server's listener. The client still dials the server's own address.
func startShutdownRigWith(t *testing.T, wrap func(net.Listener) net.Listener) *shutdownRig {
	t.Helper()
	clock := &fakeClock{now: time.Now()}
	srv, l := newServerAndListener(t, Config{StateDir: t.TempDir(), Version: "test", Clock: ClockModeIgnore, Now: clock.Now, KeepaliveInterval: time.Hour, SweepInterval: time.Hour})
	listener := &shutdownListener{Listener: wrap(l), closed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		result <- srv.Run(ctx, listener)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-finished:
		case <-time.After(30 * time.Second):
			t.Error("Run did not return at cleanup")
		}
		if !waitGroupDone(&srv.execs.wg, execsCleanupWait) {
			t.Errorf("execs did not finish within %v at cleanup", execsCleanupWait)
		}
		// Release the state directory lock: Windows cannot delete the open
		// lock file when t.TempDir removes the state directory. This
		// cleanup runs after the one of t.TempDir was registered, so it
		// runs before it. Close is safe to call more than once.
		srv.Close()
	})
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	hc := &http.Client{Transport: &http.Transport{
		Protocols: &protocols,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", l.Addr().String())
		},
	}}
	return &shutdownRig{
		srv:            srv,
		client:         ownsandv1connect.NewGuestServiceClient(hc, "http://guest"),
		clock:          clock,
		stop:           cancel,
		listenerClosed: listener.closed,
		addr:           l.Addr().String(),
		result:         result,
	}
}

func (rig *shutdownRig) waitForShutdownWithOpenRequest(t *testing.T, observation time.Duration) {
	t.Helper()
	select {
	case <-rig.listenerClosed:
	case err := <-rig.result:
		t.Fatalf("Run returned %v before listener closure was observed", err)
	case <-time.After(5 * time.Second):
		t.Fatal("listener did not close after shutdown was requested")
	}

	select {
	case err := <-rig.result:
		t.Fatalf("Run returned %v while the request was blocked during shutdown", err)
	case <-time.After(observation):
	}
	// The timer and Run can both be ready when the test goroutine resumes.
	select {
	case err := <-rig.result:
		t.Fatalf("Run returned %v while the request was blocked during shutdown", err)
	default:
	}
}

// setShutdownGrace replaces the grace period for the test.
func setShutdownGrace(t *testing.T, d time.Duration) {
	t.Helper()
	orig := shutdownGrace
	shutdownGrace = d
	t.Cleanup(func() { shutdownGrace = orig })
}

func TestWaitGroupDoneIsBounded(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	wg.Add(1)
	if waitGroupDone(&wg, 50*time.Millisecond) {
		t.Fatal("waitGroupDone returned true for a pending group")
	}
	wg.Done()
	if !waitGroupDone(&wg, 5*time.Second) {
		t.Fatal("waitGroupDone returned false for a finished group")
	}
}

func TestRunReturnsPromptlyWhenIdle(t *testing.T) {
	t.Parallel()
	rig := startShutdownRig(t)
	start := time.Now()
	rig.stop()
	select {
	case err := <-rig.result:
		if err != nil {
			t.Fatalf("Run returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return for an idle server")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("idle Run took %v to return", d)
	}
	rig.srv.Close()
	openReplacement(t, Config{StateDir: rig.srv.cfg.StateDir}, 0)
}

// TestRunReturnsPromptlyWithConnectionWithoutRequest requires that a client
// that connected and sent nothing does not delay shutdown: net/http counts a
// new connection as busy for five seconds, and the grace is five seconds.
func TestRunReturnsPromptlyWithConnectionWithoutRequest(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		// prelude is what the client writes after it connected.
		prelude string
	}{
		{name: "no_bytes"},
		// A prior-knowledge HTTP/2 client that sent its preface but no stream.
		{name: "http2_preface_only", prelude: "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rig := startShutdownRig(t)
			conn, err := net.Dial("tcp", rig.addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if tc.prelude != "" {
				if _, err := io.WriteString(conn, tc.prelude); err != nil {
					t.Fatal(err)
				}
			}
			// Let the server accept the connection before shutdown starts.
			time.Sleep(200 * time.Millisecond)
			start := time.Now()
			rig.stop()
			select {
			case err := <-rig.result:
				if err != nil {
					t.Fatalf("Run returned %v, want nil", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("Run did not return with a connection that sent no request")
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("Run took %v to return with a connection that sent no request", d)
			}
		})
	}
}

// failingListener ends its Accept loop with errAccept on demand, like a
// listener that fails for a reason other than a shutdown.
type failingListener struct {
	net.Listener
	failed chan struct{}
	once   sync.Once
	// onClose, when set, runs when the server closes the listener.
	onClose func()
}

// Close is what the server calls. Serve closes its listener after it decided
// to return the accept error and before it returns.
func (l *failingListener) Close() error {
	if l.onClose != nil {
		l.onClose()
	}
	return l.Listener.Close()
}

var errAccept = errors.New("accept failed")

func (l *failingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	select {
	case <-l.failed:
		if c != nil {
			c.Close()
		}
		return nil, errAccept
	default:
		return c, err
	}
}

func (l *failingListener) fail() {
	l.once.Do(func() {
		close(l.failed)
		l.Listener.Close()
	})
}

// TestRunClosesConnectionsOnAcceptError requires that a terminal accept error
// closes the established connections and that Run returns that error: a
// request must not outlive Run and keep using state the caller releases.
func TestRunClosesConnectionsOnAcceptError(t *testing.T) {
	t.Parallel()
	var listener *failingListener
	rig := startShutdownRigWith(t, func(l net.Listener) net.Listener {
		listener = &failingListener{Listener: l, failed: make(chan struct{})}
		return listener
	})
	target := filepath.Join(t.TempDir(), "target")
	gate := holdWriteRename(t, rig)
	s, ctx := openWriteStream(t, rig)
	req := sendHeldWrite(t, s, target, gate)

	listener.fail()
	select {
	case err := <-rig.result:
		if !errors.Is(err, errAccept) {
			t.Fatalf("Run returned %v, want an error that wraps the accept error", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after the accept error")
	}
	// The request is still held in the handler. Its connection must be closed
	// anyway, so the client sees the end of the stream and not a timeout.
	if resp, err := s.s.Receive(); err == nil || ctx.Err() != nil {
		t.Fatalf("receive after the accept error: %v, %v, context: %v", resp, err, ctx.Err())
	}
	gate.release()
	waitForHeldWrite(t, rig.srv.writes, req.GetWriteId())
}

// TestRunDrainsOnAcceptErrorWithCanceledContext requires that a shutdown
// signal that overlaps a terminal accept error keeps the grace for the open
// requests, and that Run still returns the accept error.
func TestRunDrainsOnAcceptErrorWithCanceledContext(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the forced case replaces the package-level variable
	// shutdownGrace that other tests read.
	for _, forced := range []bool{false, true} {
		name := "within_grace"
		if forced {
			name = "after_forced_close"
		}
		t.Run(name, func(t *testing.T) {
			if forced {
				setShutdownGrace(t, 250*time.Millisecond)
			}
			var listener *failingListener
			rig := startShutdownRigWith(t, func(l net.Listener) net.Listener {
				listener = &failingListener{Listener: l, failed: make(chan struct{})}
				return listener
			})
			// Cancel the Run context after Serve chose the accept error and
			// before Run handles it.
			listener.onClose = rig.stop
			target := filepath.Join(t.TempDir(), "target")
			gate := holdWriteRename(t, rig)
			s, ctx := openWriteStream(t, rig)
			req := sendHeldWrite(t, s, target, gate)
			listener.fail()

			waitForAcceptError := func() {
				t.Helper()
				select {
				case err := <-rig.result:
					if !errors.Is(err, errAccept) {
						t.Fatalf("Run returned %v, want an error that wraps the accept error", err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("Run did not return")
				}
			}
			if forced {
				waitForAcceptError()
				if resp, err := s.s.Receive(); err == nil || ctx.Err() != nil {
					t.Fatalf("receive after forced close: %v, %v, context: %v", resp, err, ctx.Err())
				}
				gate.release()
				waitForHeldWrite(t, rig.srv.writes, req.GetWriteId())
				return
			}
			select {
			case err := <-rig.result:
				t.Fatalf("Run returned %v while the request was blocked during the grace", err)
			case <-time.After(200 * time.Millisecond):
			}
			gate.release()
			requireFinalWriteResult(t, s, req)
			waitForAcceptError()
		})
	}
}

// waitForHeldWrite waits until the handler of a write that the test held at
// its rename returned. Run does not wait for such a handler after an accept
// error, and the handler keeps saving its publication record in the state
// directory after the rename. Without this wait the test can end while the
// handler still writes there, and the removal of the temporary state
// directory then fails with "directory not empty". The handler holds the
// lock of the write entry until it returns, so the lock marks its end.
func waitForHeldWrite(t *testing.T, m *writeManager, id string) {
	t.Helper()
	e := requireWriteEntry(t, m, id)
	returned := make(chan struct{})
	go func() {
		e.mu.Lock()
		e.mu.Unlock() //nolint:staticcheck // Taking the lock is the wait.
		close(returned)
	}()
	waitClosed(t, returned)
	e.mu.Lock()
	finished := e.finished
	e.mu.Unlock()
	if !finished {
		t.Fatal("the held write did not finish after the gate was released")
	}
}

func waitForRun(t *testing.T, rig *shutdownRig) {
	t.Helper()
	select {
	case err := <-rig.result:
		if err != nil {
			t.Fatalf("Run returned %v, want nil", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return")
	}
}

// requireFinalWriteResult receives the result of the write req and then
// closes the request side of the stream.
func requireFinalWriteResult(t *testing.T, s *stream, req *ownsandv1.WriteFileRequest) {
	t.Helper()
	f := s.recv()
	if resp := f.GetFileWriteResult(); resp.GetWriteId() != req.GetWriteId() || !resp.GetFinished() || resp.GetSizeBytes() != 1 {
		t.Fatalf("final write response: %v", f)
	}
	if err := s.s.CloseRequest(); err != nil {
		t.Fatal(err)
	}
}

func requireStateDirBusy(t *testing.T, dir string) {
	t.Helper()
	replacement, err := New(Config{StateDir: dir})
	if err == nil {
		replacement.Close()
	}
	if !errors.Is(err, ErrStateDirInUse) {
		t.Fatalf("replacement start: %v, want ErrStateDirInUse", err)
	}
}

func openReplacement(t *testing.T, cfg Config, wait time.Duration) *Server {
	t.Helper()
	deadline := time.Now().Add(wait)
	for {
		replacement, err := New(cfg)
		if err == nil {
			t.Cleanup(func() { replacement.Close() })
			return replacement
		}
		if !errors.Is(err, ErrStateDirInUse) || time.Now().After(deadline) {
			t.Fatalf("replacement start: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func requireWriteArtifacts(t *testing.T, srv *Server, req *ownsandv1.WriteFileRequest, present bool) {
	t.Helper()
	for _, path := range []string{tempPath(req.GetPath(), req.GetWriteId()), srv.writes.recordPath(req.GetWriteId())} {
		_, err := os.Stat(path)
		if present && err != nil {
			t.Fatalf("expected staging file or recovery record %s: %v", path, err)
		}
		if !present && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected staging file or recovery record %s to be absent: %v", path, err)
		}
	}
}

func requireStagingHandleClosed(t *testing.T, staging *os.File) {
	t.Helper()
	_, err := staging.Stat()
	// On Windows, File.Stat calls Win32 with the file handle and can
	// report ERROR_INVALID_HANDLE directly.
	const windowsInvalidHandle = syscall.Errno(6)
	if errors.Is(err, os.ErrClosed) || (runtime.GOOS == "windows" && errors.Is(err, windowsInvalidHandle)) {
		return
	}
	t.Fatalf("staging handle at handoff: %v, want a closed handle", err)
}

func TestRunWriteShutdownLockHandoff(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the forced case replaces the package-level variable
	// shutdownGrace that other tests read.
	for _, forced := range []bool{false, true} {
		name := "within_grace"
		if forced {
			name = "after_forced_close"
		}
		t.Run(name, func(t *testing.T) {
			if forced {
				setShutdownGrace(t, 250*time.Millisecond)
			}
			target := filepath.Join(t.TempDir(), "target")
			rig := startShutdownRig(t)
			dir := rig.srv.cfg.StateDir
			h := &harness{t: t, srv: rig.srv, client: rig.client, clock: rig.clock}
			idle := writePartialTo(t, h, filepath.Join(filepath.Dir(target), "idle"))
			staging := requireWriteEntry(t, rig.srv.writes, idle.GetWriteId()).file
			req := &ownsandv1.WriteFileRequest{
				SandboxId: testSandbox, WriteId: newID(t), Path: target,
				BindingSalt: make([]byte, 32), Data: []byte("x"),
				Finish: &ownsandv1.WriteFileFinish{SizeBytes: 1},
			}
			gate := holdWriteRename(t, rig)
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			s := &stream{t: t, s: rig.client.Serve(ctx)}
			s.send(1, req)
			waitStarted(t, gate.entered)
			rig.stop()
			if forced {
				waitForRun(t, rig)
				if _, err := s.s.Receive(); err == nil || ctx.Err() != nil {
					t.Fatalf("receive after forced close: %v, context: %v", err, ctx.Err())
				}
				rig.srv.Close()
				requireStateDirBusy(t, dir)
				if _, err := staging.Stat(); err != nil {
					t.Fatalf("idle staging handle before the held write drains: %v", err)
				}
				gate.release()
			} else {
				rig.waitForShutdownWithOpenRequest(t, 50*time.Millisecond)
				gate.release()
				f := s.recv()
				if resp := f.GetFileWriteResult(); !resp.GetFinished() || resp.GetSizeBytes() != 1 {
					t.Fatalf("final write response: %v", f)
				}
				if err := s.s.CloseRequest(); err != nil {
					t.Fatal(err)
				}
				waitForRun(t, rig)
				// Let the replacement contend for the lock during Close so
				// the check can observe a premature handoff.
				closed := make(chan struct{})
				go func() {
					defer close(closed)
					rig.srv.Close()
				}()
				t.Cleanup(func() { waitClosed(t, closed) })
			}

			replacement := openReplacement(t, Config{StateDir: dir, Now: rig.clock.Now}, 10*time.Second)
			requireStagingHandleClosed(t, staging)
			requireWriteArtifacts(t, rig.srv, idle, true)
			rig.clock.Advance(OperationRetention + time.Second)
			replacement.Sweep()
			requireWriteArtifacts(t, rig.srv, idle, false)
			if contents, err := os.ReadFile(target); err != nil || string(contents) != "x" {
				t.Fatalf("published target: %q, %v", contents, err)
			}
			records, err := os.ReadDir(replacement.writes.dir)
			if err != nil || len(records) != 0 {
				t.Fatalf("recovery records after handoff: %v, %v", records, err)
			}
		})
	}
}

func (s *stream) sendOversizeFrame() {
	s.t.Helper()
	// 3 MiB exceeds the handler's read limit. The server can end the
	// stream before Send returns, so check the error from Receive.
	f := datapath.MustNewFrame(2, testSandbox, &ownsandv1.ReadFileRequest{
		SandboxId: testSandbox, ReadId: newID(s.t), Path: strings.Repeat("a", 3<<20),
	})
	_ = s.s.Send(&ownsandv1.ServeRequest{Frame: f})
}

type writeRenameGate struct {
	entered <-chan struct{}
	release func()
	calls   atomic.Int32
}

// holdWriteRename holds the first publication of a write on rig's own server
// at its rename, until the test calls release or the test ends. It sets the
// callback on rig's write manager and not on the package-level publishStaging,
// so cleanup has no global to restore, and a finish that is still admitted
// after cleanup starts keeps using the callback of its own rig and never one of
// another test. Call it before the rig admits the write to hold.
func holdWriteRename(t *testing.T, rig *shutdownRig) *writeRenameGate {
	t.Helper()
	gate, hook := newWriteRenameGate(t, publishStaging)
	rig.srv.writes.publishHook = hook
	return gate
}

// newWriteRenameGate returns a gate and the publication callback that holds
// its first call before it calls next. The cleanup of t releases the gate and
// waits for a held call that entered to finish.
func newWriteRenameGate(t *testing.T, next func(*writeEntry, fileIdentity) error) (*writeRenameGate, func(*writeEntry, fileIdentity) error) {
	t.Helper()
	entered := make(chan struct{})
	resume := make(chan struct{})
	renamed := make(chan struct{})
	gate := &writeRenameGate{entered: entered, release: sync.OnceFunc(func() { close(resume) })}
	hook := func(e *writeEntry, identity fileIdentity) error {
		if gate.calls.Add(1) == 1 {
			close(entered)
			<-resume
			defer close(renamed)
		}
		return next(e, identity)
	}
	t.Cleanup(func() {
		// Release the gate first: a callback that waits for it must not
		// outlive the test, and one that enters after this point finds the
		// gate open and finishes.
		gate.release()
		select {
		case <-entered:
			waitClosed(t, renamed)
		default:
		}
	})
	return gate, hook
}

func openWriteStream(t *testing.T, rig *shutdownRig) (*stream, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return &stream{t: t, s: rig.client.Serve(ctx)}, ctx
}

func sendHeldWrite(t *testing.T, s *stream, target string, gate *writeRenameGate) *ownsandv1.WriteFileRequest {
	t.Helper()
	req := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: newID(t), Path: target,
		BindingSalt: make([]byte, 32), Data: []byte("x"),
		Finish: &ownsandv1.WriteFileFinish{SizeBytes: 1},
	}
	s.send(1, req)
	waitStarted(t, gate.entered)
	return req
}

func requireWriteReceiveError(t *testing.T, s *stream, ctx context.Context) {
	t.Helper()
	resp, err := s.s.Receive()
	if resp != nil || errorCode(err) != connect.CodeResourceExhausted || ctx.Err() != nil {
		t.Fatalf("receive with write blocked: %v, %v, context: %v", resp, err, ctx.Err())
	}
}

func requireWriteResultAndEOF(t *testing.T, s *stream, f *ownsandv1.DataFrame, id uint64, req *ownsandv1.WriteFileRequest) {
	t.Helper()
	resp := f.GetFileWriteResult()
	if f.GetStreamId() != id || resp.GetWriteId() != req.GetWriteId() ||
		!resp.GetFinished() || resp.GetSizeBytes() != 1 || resp.GetLength() != 1 {
		t.Fatalf("final write response: %v", f)
	}
	if resp, err := s.s.Receive(); resp != nil || !errors.Is(err, io.EOF) {
		t.Fatalf("receive after write result: %v, %v, want EOF", resp, err)
	}
}

func TestServeWriteHalfCloseDrainsAdmittedResponse(t *testing.T) {
	t.Parallel()
	rig := startShutdownRig(t)
	target := filepath.Join(t.TempDir(), "target")
	gate := holdWriteRename(t, rig)
	s, _ := openWriteStream(t, rig)
	req := sendHeldWrite(t, s, target, gate)
	if err := s.s.CloseRequest(); err != nil {
		t.Fatal(err)
	}

	type receiveResult struct {
		resp *ownsandv1.ServeResponse
		err  error
	}
	received := make(chan receiveResult, 1)
	go func() {
		resp, err := s.s.Receive()
		received <- receiveResult{resp: resp, err: err}
	}()
	select {
	case r := <-received:
		t.Fatalf("receive before the held write completed: %v, %v", r.resp, r.err)
	case <-time.After(50 * time.Millisecond):
	}

	gate.release()
	r := <-received
	if r.err != nil {
		t.Fatal(r.err)
	}
	requireWriteResultAndEOF(t, s, r.resp.GetFrame(), 1, req)
}

func TestServeWriteReceiveErrorAllowsSameIDRetry(t *testing.T) {
	t.Parallel()
	rig := startShutdownRig(t)
	target := filepath.Join(t.TempDir(), "target")
	gate := holdWriteRename(t, rig)
	s, ctx := openWriteStream(t, rig)
	req := sendHeldWrite(t, s, target, gate)
	s.sendOversizeFrame()
	requireWriteReceiveError(t, s, ctx)

	retry, retryCtx := openWriteStream(t, rig)
	retry.send(3, req)
	if err := retry.s.CloseRequest(); err != nil {
		t.Fatal(err)
	}
	// Wait for admission while the first worker still holds the entry.
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		rig.srv.writeMu.Lock()
		active := rig.srv.activeWrites
		rig.srv.writeMu.Unlock()
		if active == 2 {
			break
		}
		select {
		case <-ticker.C:
		case <-retryCtx.Done():
			t.Fatal("retry did not remain active alongside the held write")
		}
	}

	gate.release()
	requireWriteResultAndEOF(t, retry, retry.recv(), 3, req)
	requireWriteReceiveError(t, s, ctx)
	if n := gate.calls.Load(); n != 1 {
		t.Fatalf("rename calls: %d, want 1", n)
	}
	if contents, err := os.ReadFile(req.GetPath()); err != nil || string(contents) != "x" {
		t.Fatalf("published target: %q, %v", contents, err)
	}
	requireWriteArtifacts(t, rig.srv, req, false)
}

func TestServeWriteReceiveErrorRetainsStateLock(t *testing.T) {
	t.Parallel()
	rig := startShutdownRig(t)
	h := &harness{t: t, srv: rig.srv, client: rig.client, clock: rig.clock}
	idle := writePartialTo(t, h, filepath.Join(t.TempDir(), "idle"))
	staging := requireWriteEntry(t, rig.srv.writes, idle.GetWriteId()).file
	target := filepath.Join(t.TempDir(), "target")
	gate := holdWriteRename(t, rig)
	s, ctx := openWriteStream(t, rig)
	req := sendHeldWrite(t, s, target, gate)
	s.sendOversizeFrame()
	requireWriteReceiveError(t, s, ctx)

	rig.stop()
	waitForRun(t, rig)
	rig.srv.Close()
	requireStateDirBusy(t, rig.srv.cfg.StateDir)
	if _, err := staging.Stat(); err != nil {
		t.Fatalf("idle staging handle before the held write drains: %v", err)
	}
	gate.release()
	openReplacement(t, Config{StateDir: rig.srv.cfg.StateDir}, 10*time.Second)
	requireStagingHandleClosed(t, staging)
	requireWriteArtifacts(t, rig.srv, req, false)
}

func TestPeriodicWriteSweepRetainsStateDirDuringConcurrentClose(t *testing.T) {
	t.Parallel()
	target := filepath.Join(t.TempDir(), "f")
	h := newHarness(t, func(cfg *Config) { cfg.SweepInterval = 10 * time.Millisecond })
	dir := h.srv.cfg.StateDir
	req := writePartialTo(t, h, target)
	staging := tempPath(target, req.GetWriteId())
	record := h.srv.writes.recordPath(req.GetWriteId())

	// Two checkpoints hold the sweep in turn: first at the staging deletion,
	// then at the record removal that ends the cleanup. Cleanup releases both
	// when the test fails before it does.
	stagingEntered := make(chan struct{})
	stagingResume := make(chan struct{})
	releaseStaging := sync.OnceFunc(func() { close(stagingResume) })
	defer releaseStaging()
	h.srv.writes.removeFile = func(path string) error {
		close(stagingEntered)
		<-stagingResume
		return os.Remove(path)
	}
	recordEntered := make(chan struct{})
	recordResume := make(chan struct{})
	markRecordEntered := sync.OnceFunc(func() { close(recordEntered) })
	releaseRecord := sync.OnceFunc(func() { close(recordResume) })
	defer releaseRecord()
	h.srv.writes.removeRecord = func(path string) error {
		if path == record {
			markRecordEntered()
			<-recordResume
		}
		return removeWriteRecord(path)
	}
	h.clock.Advance(time.Hour)
	waitStarted(t, stagingEntered)

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		var callers sync.WaitGroup
		for range 3 {
			callers.Go(func() { h.srv.Close() })
		}
		callers.Wait()
	}()
	waitClosed(t, closed)
	requireStateDirBusy(t, dir)

	// The staging file is gone, but the sweep still has to remove the record.
	// The state lock must stay held until it does.
	releaseStaging()
	waitStarted(t, recordEntered)
	requireStateDirLocked(t, dir)
	releaseRecord()

	// Take the lock without starting a server: the sweep must have removed the
	// staging file and the record before it released the directory.
	lock := acquireStateLock(t, dir, 10*time.Second)
	for _, path := range []string{staging, record} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			lock.release()
			t.Fatalf("expired staging file or recovery record %s survived the lock release: %v", path, err)
		}
	}
	lock.release()

	replacement := openReplacement(t, Config{StateDir: dir}, 10*time.Second)
	h.srv.Close()
	requireStateDirBusy(t, replacement.cfg.StateDir)
	t.Log("shutdown kept the state directory locked until the periodic write sweep finished")
}

// requireStateDirLocked fails unless another holder owns the state lock. It
// probes the lock directly and does not start a server.
func requireStateDirLocked(t *testing.T, dir string) {
	t.Helper()
	lock, err := lockStateDir(dir)
	if err == nil {
		lock.release()
	}
	if !errors.Is(err, ErrStateDirInUse) {
		t.Fatalf("state lock probe: %v, want ErrStateDirInUse", err)
	}
}

// acquireStateLock takes the state lock directly once the holder released it.
// It waits at most wait and does not start a server.
func acquireStateLock(t *testing.T, dir string, wait time.Duration) *stateLock {
	t.Helper()
	deadline := time.Now().Add(wait)
	for {
		lock, err := lockStateDir(dir)
		if err == nil {
			return lock
		}
		if !errors.Is(err, ErrStateDirInUse) || time.Now().After(deadline) {
			t.Fatalf("state lock after the sweep: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestWriteCloseRejectsNewWork(t *testing.T) {
	t.Parallel()
	target := filepath.Join(t.TempDir(), "target")
	h := newHarness(t, nil)
	dir := h.srv.cfg.StateDir
	req := writePartialTo(t, h, target)
	entry := requireWriteEntry(t, h.srv.writes, req.GetWriteId())
	staging := entry.file
	h.srv.Close()
	requireStagingHandleClosed(t, staging)
	if entry.file != nil {
		t.Fatal("primary staging handle still registered after Close")
	}
	late := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: newID(t), Path: filepath.Join(filepath.Dir(target), "late"),
		BindingSalt: make([]byte, 32), Data: []byte("y"),
		Finish: &ownsandv1.WriteFileFinish{SizeBytes: 1},
	}
	if _, detail := h.write(late); detail.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("write after Close: %v, want unavailable", detail)
	}
	replacement := newHarness(t, func(cfg *Config) {
		cfg.StateDir = dir
		cfg.Now = h.clock.Now
	})
	requireWriteArtifacts(t, h.srv, req, true)
	assertWriteLostAfterRestart(t, replacement, req)
	h.clock.Advance(OperationRetention + time.Second)
	h.srv.Sweep()
	requireWriteArtifacts(t, h.srv, req, true)
	replacement.srv.Sweep()
	requireWriteArtifacts(t, h.srv, req, false)
	if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
		t.Fatalf("original target after expiry: %q, %v", got, err)
	}
}

// TestListenerFailureReleasesStateDirLock fails the listen after New succeeded
// and requires that the state directory can be opened again once the test that
// owned the server has finished.
func TestListenerFailureReleasesStateDirLock(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	listenErr := errors.New("listen refused")
	t.Run("listen fails", func(t *testing.T) {
		_, _, err := openServerAndListener(t, Config{StateDir: dir, Version: "test"}, func(string, string) (net.Listener, error) {
			return nil, listenErr
		})
		if !errors.Is(err, listenErr) {
			t.Fatalf("error = %v, want %v", err, listenErr)
		}
	})
	// The subtest cleanup has run: the lock must be free.
	reopened, err := New(Config{StateDir: dir})
	if err != nil {
		t.Fatalf("state directory still locked after a listener failure: %v", err)
	}
	reopened.Close()
}

// TestWriteRenameGateCleanup requires that the cleanup of a gate releases a
// callback that waits at the gate, and that a callback which enters after the
// cleanup finds the gate open and finishes.
func TestWriteRenameGateCleanup(t *testing.T) {
	t.Parallel()
	callHook := func(hook func(*writeEntry, fileIdentity) error) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = hook(nil, fileIdentity{})
		}()
		return done
	}
	t.Run("waiting_callback_is_released", func(t *testing.T) {
		t.Parallel()
		var next atomic.Int32
		var done <-chan struct{}
		t.Run("scope", func(t *testing.T) {
			gate, hook := newWriteRenameGate(t, func(*writeEntry, fileIdentity) error { next.Add(1); return nil })
			done = callHook(hook)
			waitStarted(t, gate.entered)
			if next.Load() != 0 {
				t.Fatal("the callback ran before the gate was released")
			}
		})
		// The cleanup of the scope released the gate and waited for the call.
		waitClosed(t, done)
		if next.Load() != 1 {
			t.Fatalf("callback ran next %d times, want 1", next.Load())
		}
	})
	t.Run("cleanup_before_entry_releases_the_gate", func(t *testing.T) {
		t.Parallel()
		var next atomic.Int32
		var gate *writeRenameGate
		var hook func(*writeEntry, fileIdentity) error
		t.Run("scope", func(t *testing.T) {
			gate, hook = newWriteRenameGate(t, func(*writeEntry, fileIdentity) error { next.Add(1); return nil })
		})
		waitClosed(t, callHook(hook))
		waitStarted(t, gate.entered)
		if next.Load() != 1 || gate.calls.Load() != 1 {
			t.Fatalf("late callback: next %d, calls %d, want 1 and 1", next.Load(), gate.calls.Load())
		}
	})
}

// TestHoldWriteRenameIsPerRig requires that each rig holds a write at its own
// gate, and that the cleanup of a gate keeps the callback of its rig: a write
// that a rig admits after that cleanup still reaches the gate of the rig, and
// never the real rename of a restored package-level variable or the gate of
// another rig.
func TestHoldWriteRenameIsPerRig(t *testing.T) {
	t.Parallel()
	rigA, rigB := startShutdownRig(t), startShutdownRig(t)
	gateB := holdWriteRename(t, rigB)
	targetA := filepath.Join(t.TempDir(), "target")
	var gateA *writeRenameGate
	t.Run("cleanup_of_the_gate_of_rig_a", func(t *testing.T) {
		gateA = holdWriteRename(t, rigA)
	})
	// The cleanup of the gate has run. The write enters the gate late and
	// finishes at once, because the gate is open.
	sA, _ := openWriteStream(t, rigA)
	reqA := sendHeldWrite(t, sA, targetA, gateA)
	waitForHeldWrite(t, rigA.srv.writes, reqA.GetWriteId())
	if got := gateA.calls.Load(); got != 1 {
		t.Fatalf("gate of rig A saw %d calls, want 1", got)
	}
	if got := gateB.calls.Load(); got != 0 {
		t.Fatalf("gate of rig B saw %d calls from rig A, want 0", got)
	}
	if contents, err := os.ReadFile(targetA); err != nil || string(contents) != "x" {
		t.Fatalf("target of rig A: %q, %v", contents, err)
	}

	// Rig B holds its write until the test releases the gate of rig B.
	sB, _ := openWriteStream(t, rigB)
	reqB := sendHeldWrite(t, sB, filepath.Join(t.TempDir(), "target"), gateB)
	if got := gateA.calls.Load(); got != 1 {
		t.Fatalf("gate of rig A saw %d calls after the write of rig B, want 1", got)
	}
	gateB.release()
	waitForHeldWrite(t, rigB.srv.writes, reqB.GetWriteId())
}
