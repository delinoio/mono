// SPDX-License-Identifier: FSL-1.1-ALv2

// Package guest implements the GuestService of the guest helper: the
// readiness check, the clock setting and the DataFrame exec and file
// requests of the device agent. The owning contracts are
// docs/cmds-ownsand-agent-foundation.md (guest helper) and
// docs/protos-ownsand-api-contract.md (exec, file transfer, guest channel).
//
// Exec commands, environment values, exec output, guest paths and file
// contents are sandbox content: the helper never logs them.
package guest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/ownsand-guest/execlog"
	"github.com/delinoio/mono/go/ownsand/datapath"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// ClockMode says whether SetClock changes the system clock.
type ClockMode int

const (
	ClockModeUnspecified ClockMode = iota
	// ClockModeSet sets the guest system clock (inside a sandbox guest).
	ClockModeSet
	// ClockModeIgnore accepts SetClock without changing any clock. The test
	// runtime of the device agent uses it, because its guest helper runs as
	// a host process and must never change the host clock.
	ClockModeIgnore
)

// DefaultKeepaliveInterval is how often a stream without other frames gets
// a keepalive. The contract requires at least one every 60 seconds.
const DefaultKeepaliveInterval = 30 * time.Second

// Config configures a Server.
type Config struct {
	// StateDir holds the read snapshots and the write records. It must be on
	// the guest disk, so that the records survive a restart of the helper.
	StateDir string
	// Version is the helper version that CheckReady reports.
	Version string
	Clock   ClockMode
	Logger  *slog.Logger
	// Now returns the current time; nil means time.Now.
	Now func() time.Time
	// setClock changes the system clock; nil means setSystemClock. Tests
	// replace it so that they never change the host clock.
	setClock func(time.Time) error
	// execKillGrace replaces KillGrace. Tests shorten it; zero means
	// KillGrace.
	execKillGrace time.Duration
	// KeepaliveInterval defaults to DefaultKeepaliveInterval.
	KeepaliveInterval time.Duration
	// SweepInterval is how often expired operations are removed; it
	// defaults to 30 seconds.
	SweepInterval time.Duration
	// serveDone, when set, runs after each Serve call has returned and its
	// response goroutines have ended. It exists only for tests, which use it
	// to wait for the server side of a stream to end; nil means no hook.
	serveDone func()
}

// Server serves the GuestService.
type Server struct {
	cfg    Config
	logger *slog.Logger
	now    func() time.Time
	execs  *execManager
	reads  *readManager
	writes *writeManager
	lock   *stateLock

	closeOnce sync.Once
	// writeMu guards admission and coordinates lock release between Close
	// and the last writer. File operations run without holding writeMu.
	writeMu      sync.Mutex
	writesClosed bool
	activeWrites int
	readsFenced  bool
}

var _ ownsandv1connect.GuestServiceHandler = (*Server)(nil)

// New returns a server. It first takes the exclusive lock of the state
// directory and fails with ErrStateDirInUse when another helper holds it, so
// that a second helper never deletes the snapshots of a running one. Then it
// clears read snapshots of an earlier process and registers the unfinished
// writes that an earlier process recorded, so that the sweep removes their
// staging files. On Linux it also resumes the timeouts of the commands that an
// earlier process left running. The caller must call Close to release the lock.
func New(cfg Config) (*Server, error) {
	if cfg.StateDir == "" {
		return nil, errors.New("guest: state directory is required")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.setClock == nil {
		cfg.setClock = setSystemClock
	}
	if cfg.KeepaliveInterval <= 0 {
		cfg.KeepaliveInterval = DefaultKeepaliveInterval
	}
	if cfg.SweepInterval <= 0 {
		cfg.SweepInterval = 30 * time.Second
	}
	if cfg.Clock == ClockModeUnspecified {
		cfg.Clock = ClockModeSet
	}
	lock, err := lockStateDir(cfg.StateDir)
	if err != nil {
		return nil, err
	}
	// Use the resolved directory from here on: a `..` after a symlink in the
	// configured path would otherwise name a different directory.
	cfg.StateDir = lock.dir
	reads, err := newReadManager(filepath.Join(cfg.StateDir, "reads"), cfg.Now, cfg.Logger)
	if err != nil {
		lock.release()
		return nil, err
	}
	writes, err := newWriteManager(cfg.StateDir, cfg.Now, cfg.Logger)
	if err != nil {
		lock.release()
		return nil, err
	}
	execs := newExecManager(cfg.Now, cfg.Logger)
	execs.records = openExecRecords(cfg.StateDir, cfg.Logger)
	execs.admissions = openExecAdmissions(cfg.StateDir, cfg.Logger)
	if cfg.execKillGrace > 0 {
		execs.killGrace = cfg.execKillGrace
	}
	// Enforce the timeouts of the commands that an earlier helper left.
	execs.recoverTimeouts()
	// Keep the execs of the earlier helper from starting again.
	execs.adoptAdmissions()
	return &Server{
		cfg:    cfg,
		logger: cfg.Logger,
		now:    cfg.Now,
		execs:  execs,
		reads:  reads,
		writes: writes,
		lock:   lock,
	}, nil
}

// Close stops admitting writes and fences read snapshot workers. Call it
// after Run returns. If all writes and write sweeps have finished, Close
// closes the staging handles and releases the state directory lock before
// returning. Otherwise the last operation does both when it finishes.
// Concurrent calls are safe.
func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.writeMu.Lock()
		s.writesClosed = true
		s.writeMu.Unlock()

		s.reads.close(readCloseGrace)

		s.writeMu.Lock()
		s.readsFenced = true
		drained := s.activeWrites == 0
		s.writeMu.Unlock()
		if drained {
			s.releaseStateDir()
		}
	})
	return nil
}

func (s *Server) beginWrite() bool {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.writesClosed {
		return false
	}
	s.activeWrites++
	return true
}

func (s *Server) endWrite() {
	s.writeMu.Lock()
	s.activeWrites--
	drained := s.readsFenced && s.activeWrites == 0
	s.writeMu.Unlock()
	if drained {
		s.releaseStateDir()
	}
}

// Close and endWrite use writeMu to select the single caller that observes
// both the read fence and the drained writes. The write fence prevents any
// new operation from opening a staging file after that point.
func (s *Server) releaseStateDir() {
	s.writes.closeStagingFiles()
	s.lock.release()
}

func (s *Server) applyWrite(ctx context.Context, req *ownsandv1.WriteFileRequest) (*ownsandv1.WriteFileResponse, error) {
	if !s.beginWrite() {
		return nil, errorf(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "write: the helper is shutting down")
	}
	type result struct {
		response *ownsandv1.WriteFileResponse
		err      error
	}
	// A file operation can outlive its stream. Keep the write admitted
	// through cleanup and let the worker finish after the handler leaves.
	done := make(chan result, 1)
	go func() {
		response, err := s.writes.apply(req)
		s.endWrite()
		done <- result{response: response, err: err}
	}()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-done:
		return r.response, r.err
	}
}

// GuestOS returns the GuestOs of the running operating system.
func GuestOS() ownsandv1.GuestOs {
	switch runtime.GOOS {
	case "linux":
		return ownsandv1.GuestOs_GUEST_OS_LINUX
	case "darwin":
		return ownsandv1.GuestOs_GUEST_OS_MACOS
	case "windows":
		return ownsandv1.GuestOs_GUEST_OS_WINDOWS
	}
	return ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED
}

// CheckReady reports the guest OS and the helper version.
func (s *Server) CheckReady(context.Context, *connect.Request[ownsandv1.CheckReadyRequest]) (*connect.Response[ownsandv1.CheckReadyResponse], error) {
	return connect.NewResponse(&ownsandv1.CheckReadyResponse{GuestOs: GuestOS(), HelperVersion: s.cfg.Version}), nil
}

// SetClock sets the guest clock from the host clock.
func (s *Server) SetClock(_ context.Context, req *connect.Request[ownsandv1.SetClockRequest]) (*connect.Response[ownsandv1.SetClockResponse], error) {
	if req.Msg.GetNow() == nil || req.Msg.GetNow().CheckValid() != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("now is required"))
	}
	t := req.Msg.GetNow().AsTime()
	if s.cfg.Clock == ClockModeIgnore {
		s.logger.Info("set clock ignored", "clock_mode", "ignore")
		return connect.NewResponse(&ownsandv1.SetClockResponse{}), nil
	}
	// Read the clock before the change: after it, the offset would be ~0.
	before := s.now()
	if err := s.cfg.setClock(t); err != nil {
		s.logger.Warn("set clock failed", "error", err)
		if errors.Is(err, errors.ErrUnsupported) {
			return nil, connect.NewError(connect.CodeUnimplemented, err)
		}
		return nil, connect.NewError(connect.CodeInternal, errors.New("set clock failed"))
	}
	// offset_ms is the applied correction: the requested time minus the
	// guest clock before the change. It is positive when the guest was behind.
	s.logger.Info("clock set", "offset_ms", t.Sub(before).Milliseconds())
	return connect.NewResponse(&ownsandv1.SetClockResponse{}), nil
}

// frameSender serializes sends on one Serve stream.
type frameSender struct {
	ctx    context.Context
	mu     sync.Mutex
	stream *connect.BidiStream[ownsandv1.ServeRequest, ownsandv1.ServeResponse]
}

func (fs *frameSender) send(f *ownsandv1.DataFrame) error {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	// Cancellation can race with a completed write or occur while a
	// response is waiting for the send lock.
	if err := fs.ctx.Err(); err != nil {
		return err
	}
	return fs.stream.Send(&ownsandv1.ServeResponse{Frame: f})
}

// Serve handles the DataFrame requests of one agent stream. Each request
// has its own response goroutine. Execs and admitted writes can outlive it.
func (s *Server) Serve(ctx context.Context, stream *connect.BidiStream[ownsandv1.ServeRequest, ownsandv1.ServeResponse]) error {
	ctx, cancel := context.WithCancel(ctx)
	out := &frameSender{ctx: ctx, stream: stream}
	var wg sync.WaitGroup
	// A client half-close lets the handlers finish their responses. A
	// terminal receive error cancels them before waiting for them to exit.
	defer func() {
		wg.Wait()
		cancel()
		if s.cfg.serveDone != nil {
			s.cfg.serveDone()
		}
	}()
	for {
		req, err := stream.Receive()
		if err != nil {
			if errors.Is(err, io.EOF) || ctx.Err() != nil {
				return nil
			}
			cancel()
			return err
		}
		f := req.GetFrame()
		if f == nil {
			continue
		}
		if err := datapath.ValidateFrame(f); err != nil {
			var unknown *datapath.UnknownKindError
			if f.GetStreamId() != 0 {
				code := ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT
				if errors.As(err, &unknown) {
					code = ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED
				}
				s.sendError(out, f, &opError{code: code, msg: "malformed or unknown frame"})
			}
			continue
		}
		wg.Add(1)
		go func(f *ownsandv1.DataFrame) {
			defer wg.Done()
			s.handle(ctx, out, f)
		}(f)
	}
}

func (s *Server) sendError(out *frameSender, req *ownsandv1.DataFrame, err error) {
	_ = out.send(datapath.MustNewFrame(req.GetStreamId(), req.GetSandboxId(), detailOf(err)))
}

func (s *Server) handle(ctx context.Context, out *frameSender, f *ownsandv1.DataFrame) {
	switch p := f.GetPayload().(type) {
	case *ownsandv1.DataFrame_ExecRequest:
		req := p.ExecRequest
		if req.GetExecId() == "" || len(req.GetCommand()) == 0 || req.GetCommand()[0] == "" {
			s.sendError(out, f, errorf(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "exec request needs an exec_id and a program"))
			return
		}
		l, _ := s.execs.start(req)
		if l == nil {
			// An earlier helper admitted the exec and may have started the
			// command, so it never starts again. This is the answer of an
			// attach to an exec that the helper does not know.
			s.sendError(out, f, errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "exec is unknown or its result is no longer kept"))
			return
		}
		s.streamExec(ctx, out, f, l.Cursor(0, 0))
	case *ownsandv1.DataFrame_ExecAttachRequest:
		req := p.ExecAttachRequest
		l, ok := s.execs.lookup(req.GetExecId())
		if !ok {
			s.sendError(out, f, errorf(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "exec is unknown or its result is no longer kept"))
			return
		}
		s.streamExec(ctx, out, f, l.Cursor(req.GetStdoutOffset(), req.GetStderrOffset()))
	case *ownsandv1.DataFrame_FileReadRequest:
		s.serveRead(ctx, out, f, p.FileReadRequest)
	case *ownsandv1.DataFrame_FileWriteChunk:
		resp, err := s.applyWrite(ctx, p.FileWriteChunk)
		if err != nil {
			s.sendError(out, f, err)
			return
		}
		_ = out.send(datapath.MustNewFrame(f.GetStreamId(), f.GetSandboxId(), resp))
	default:
		s.sendError(out, f, errorf(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "frame kind %s is not a guest request", f.GetKind()))
	}
}

func (s *Server) streamExec(ctx context.Context, out *frameSender, req *ownsandv1.DataFrame, c *execlog.Cursor) {
	for {
		ev, err := c.Next(ctx, s.cfg.KeepaliveInterval)
		if err != nil {
			return
		}
		if err := out.send(datapath.MustNewFrame(req.GetStreamId(), req.GetSandboxId(), ev)); err != nil {
			return
		}
	}
}

func readEvent(ev any) *ownsandv1.FileReadEvent {
	switch e := ev.(type) {
	case *ownsandv1.FileChunk:
		return &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{Chunk: e}}
	case *ownsandv1.FileReadEnd:
		return &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_End{End: e}}
	}
	return &ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Keepalive{Keepalive: &ownsandv1.Keepalive{}}}
}

func (s *Server) serveRead(ctx context.Context, out *frameSender, f *ownsandv1.DataFrame, req *ownsandv1.ReadFileRequest) {
	if req.GetOffset() < 0 {
		s.sendError(out, f, errorf(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "offset must not be negative"))
		return
	}
	e, err := s.reads.begin(req.GetReadId(), req.GetPath())
	if err != nil {
		s.sendError(out, f, err)
		return
	}
	defer s.reads.end(req.GetReadId(), e)
	send := func(ev any) error {
		return out.send(datapath.MustNewFrame(f.GetStreamId(), f.GetSandboxId(), readEvent(ev)))
	}
	ticker := time.NewTicker(s.cfg.KeepaliveInterval)
	defer ticker.Stop()
wait:
	for {
		select {
		case <-e.ready:
			break wait
		case <-ctx.Done():
			return
		case <-ticker.C:
			if send(nil) != nil {
				return
			}
		}
	}
	if e.err != nil {
		s.sendError(out, f, e.err)
		return
	}
	if req.GetOffset() > e.size {
		s.sendError(out, f, errorf(ownsandv1.ErrorCode_ERROR_CODE_OUT_OF_RANGE, "offset is beyond the end of the file"))
		return
	}
	// The snapshot is opened and read on a worker goroutine, so a stalled
	// disk never blocks the keepalive ticker or the cancellation of this
	// handler. The worker only reads; every frame is sent from this
	// goroutine, so nothing is sent after the end or an error frame.
	chunks := make(chan readChunk)
	stop := make(chan struct{})
	defer close(stop)
	go s.readChunks(e, req.GetOffset(), chunks, stop)
	for {
		select {
		case c, ok := <-chunks:
			if !ok {
				_ = send(&ownsandv1.FileReadEnd{SizeBytes: e.size})
				return
			}
			if c.err != nil {
				s.sendError(out, f, c.err)
				return
			}
			if send(c.chunk) != nil {
				return
			}
		case <-ctx.Done():
			return
		case <-ticker.C:
			if send(nil) != nil {
				return
			}
		}
	}
}

// readChunk is one result of the chunk worker: a chunk or the error that
// ends the read.
type readChunk struct {
	chunk *ownsandv1.FileChunk
	err   error
}

// readChunks opens the snapshot of e and publishes its chunks from offset to
// the end of the snapshot in order, then closes out. It publishes at most
// one error, as its last result. It stops when stop is closed and always
// closes the file it opened, also when it finishes a read that the handler
// no longer waits for.
func (s *Server) readChunks(e *readEntry, offset int64, out chan<- readChunk, stop <-chan struct{}) {
	defer close(out)
	publish := func(c readChunk) bool {
		select {
		case out <- c:
			return true
		case <-stop:
			return false
		}
	}
	file, err := s.reads.open(e.snapshot)
	if err != nil {
		publish(readChunk{err: fsError("read snapshot", err)})
		return
	}
	defer file.Close()
	buf := make([]byte, datapath.MaxFileChunkSize)
	for off := offset; off < e.size; {
		select {
		case <-stop:
			return
		default:
		}
		n, err := file.ReadAt(buf[:min(int64(len(buf)), e.size-off)], off)
		if n == 0 && err != nil {
			publish(readChunk{err: fsError("read snapshot", err)})
			return
		}
		if !publish(readChunk{chunk: &ownsandv1.FileChunk{Offset: off, Data: append([]byte(nil), buf[:n]...)}}) {
			return
		}
		off += int64(n)
	}
}

// Handler returns the HTTP handler of the GuestService. Compression is off:
// file chunks and exec output gain little from gzip on a local socket.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	path, h := ownsandv1connect.NewGuestServiceHandler(s,
		connect.WithCompression("gzip", nil, nil),
		connect.WithReadMaxBytes(datapath.MaxFrameSize+(64<<10)),
	)
	mux.Handle(path, h)
	return mux
}

// shutdownGrace is how long Run lets open requests finish after ctx ends
// before it closes their connections. Tests shorten it.
var shutdownGrace = 5 * time.Second

// newConnections tracks the connections that were accepted but have not
// started a request. net/http treats such a StateNew connection as busy for
// five seconds during Shutdown, so a client that connected and sent nothing
// would delay shutdown by that long. Once draining starts, the tracker closes
// the connections without a request and closes every later new connection at
// once. A connection that already started a request is never touched here.
type newConnections struct {
	mu       sync.Mutex
	pending  map[net.Conn]struct{}
	draining bool
}

// track is the http.Server ConnState hook. Any state after StateNew means the
// connection started a request or ended, so it leaves the set.
func (n *newConnections) track(c net.Conn, state http.ConnState) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if state != http.StateNew {
		delete(n.pending, c)
		return
	}
	if n.draining {
		c.Close()
		return
	}
	if n.pending == nil {
		n.pending = make(map[net.Conn]struct{})
	}
	n.pending[c] = struct{}{}
}

// drain closes the connections that have no request yet and closes every
// connection that arrives afterwards.
func (n *newConnections) drain() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.draining = true
	for c := range n.pending {
		c.Close()
	}
	n.pending = nil
}

// Run serves the GuestService on l with HTTP/2 without TLS (prior
// knowledge) until ctx ends, and removes expired operations meanwhile. After
// ctx ends it stops accepting requests, closes the connections that sent no
// request yet, waits for the open requests for at most shutdownGrace (an open
// stream still sends its final message), closes the remaining connections
// and then returns nil. When the listener fails with an error other than a
// shutdown, Run returns that error. It closes all connections at once, unless
// ctx has also ended: then it first gives the open requests the same
// shutdownGrace.
func (s *Server) Run(ctx context.Context, l net.Listener) error {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	srv := &http.Server{
		Handler:           s.Handler(),
		Protocols:         &protocols,
		ReadHeaderTimeout: 30 * time.Second,
		ErrorLog:          slog.NewLogLogger(s.logger.Handler(), slog.LevelWarn),
	}
	var fresh newConnections
	srv.ConnState = fresh.track
	done := make(chan struct{})
	go s.sweepPeriodically(done, s.execs.sweep)
	go s.sweepPeriodically(done, s.reads.sweep)
	go s.sweepPeriodically(done, s.sweepWrites)
	// shutdownDone closes after Shutdown or Close returned. Serve returns
	// http.ErrServerClosed as soon as Shutdown starts, not when the open
	// requests ended, so Run waits for this channel before it returns.
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		select {
		case <-ctx.Done():
		case <-done:
		}
		// done alone means that the listener failed. Check ctx again: both
		// channels can be ready, and then the drain still applies.
		if ctx.Err() == nil {
			// Serve does not close the established connections when the
			// listener fails. Close them so that no connection outlives Run.
			srv.Close()
			return
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		fresh.drain()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			srv.Close()
		}
	}()
	// The listener address is not logged: for a unix listener it is the
	// socket path, and the helper never logs paths.
	s.logger.Info("guest helper serving", "network", l.Addr().Network())
	err := srv.Serve(pathFreeListener{Listener: l})
	close(done)
	<-shutdownDone
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return fmt.Errorf("guest: serve: %w", withoutNetworkAddress(err))
}

// withoutNetworkAddress returns err without the addresses of a *net.OpError.
// The text of a failed accept contains the local address, which for a unix
// listener is the socket path, and the helper never logs paths. The result
// keeps the operation (for example accept) and the cause, and still matches
// the cause with errors.Is and errors.As. Other errors are returned as is.
func withoutNetworkAddress(err error) error {
	var opErr *net.OpError
	if !errors.As(err, &opErr) {
		return err
	}
	if opErr.Err == nil {
		return errors.New(opErr.Op)
	}
	return fmt.Errorf("%s: %w", opErr.Op, opErr.Err)
}

// pathFreeListener wraps a listener so that the errors of Accept carry no
// network address. net/http logs a temporary accept error (for example
// "too many open files") through http.Server.ErrorLog and then retries, and
// the text of that error contains the local address, which for a unix
// listener is the socket path. The wrapper keeps the net.Error behavior that
// net/http uses to decide whether to retry.
type pathFreeListener struct {
	net.Listener
}

func (l pathFreeListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		return c, nil
	}
	return nil, pathFreeAcceptError(err)
}

// pathFreeAcceptError returns err without the addresses of a *net.OpError. A
// net.Error keeps its Timeout and Temporary results, so net/http still
// retries a temporary failure. The result unwraps to the cause.
func pathFreeAcceptError(err error) error {
	redacted := withoutNetworkAddress(err)
	var netErr net.Error
	if !errors.As(err, &netErr) {
		return redacted
	}
	return pathFreeNetError{error: redacted, timeout: netErr.Timeout(), temporary: netErr.Temporary()} //nolint:staticcheck // net/http retries an accept error by its Temporary result.
}

// pathFreeNetError is a net.Error with a fixed text.
type pathFreeNetError struct {
	error
	timeout   bool
	temporary bool
}

func (e pathFreeNetError) Unwrap() error   { return e.error }
func (e pathFreeNetError) Timeout() bool   { return e.timeout }
func (e pathFreeNetError) Temporary() bool { return e.temporary }

// Each periodic worker sweeps one resource group. A busy worker handles
// another tick only after its current sweep returns.
func (s *Server) sweepPeriodically(done <-chan struct{}, sweep func(time.Time)) {
	ticker := time.NewTicker(s.cfg.SweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			sweep(s.now())
		}
	}
}

// Sweep removes expired execs, read snapshots and writes.
func (s *Server) Sweep() {
	now := s.now()
	s.execs.sweep(now)
	s.reads.sweep(now)
	s.sweepWrites(now)
}

func (s *Server) sweepWrites(now time.Time) {
	if !s.beginWrite() {
		return
	}
	defer s.endWrite()
	s.writes.sweep(now)
}
