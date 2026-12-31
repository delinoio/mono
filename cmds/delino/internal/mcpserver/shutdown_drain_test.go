// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// shutdownMode is the way a test ends the MCP connection.
type shutdownMode string

const (
	// shutdownStdinEOF closes the client, as the end of standard input does.
	shutdownStdinEOF shutdownMode = "stdin EOF"
	// shutdownInterrupt cancels the Run context, as the first interrupt does.
	shutdownInterrupt shutdownMode = "interrupt"
)

// syncLockSuffix is the guest sync lock directory next to the workspace path.
const syncLockSuffix = ".sandrun-sync.lock"

// shutdownFixture serves one Server through Run on an in-memory transport,
// as delino mcp does on standard input and output, against the loopback
// fake of the SandRun service. The SDK request to gateProcedure blocks until
// the request context ends or release is called, so a transfer stays active
// at a known point.
//
// holdCleanup adds a second checkpoint: after the gated request ended because
// its context was canceled, the next guest exec (the cleanup of the canceled
// transfer) blocks until releaseCleanup is called, so that a test can observe
// that Run still waits for the cleanup.
type shutdownFixture struct {
	t         *testing.T
	srv       *sandruntest.Server
	org       string
	ws        string
	server    *Server
	client    *mcp.ClientSession
	cancelRun context.CancelFunc
	runDone   chan error
	arrived   chan struct{}
	release   func()
	newClient func() *sandrun.Client

	// holdingCleanup turns the cleanup checkpoint on.
	holdingCleanup *atomic.Bool
	// cleanupArrived receives once when a cleanup exec waits at the checkpoint.
	cleanupArrived chan struct{}
	// releaseCleanup opens the checkpoint. It is idempotent and the fixture
	// also calls it at teardown, so no worker stays blocked after a fatal
	// assertion.
	releaseCleanup func()
}

// shutdownOptions are the optional settings of newShutdownFixture.
type shutdownOptions struct {
	// workspaceParent is the directory that holds the guest workspace and its
	// guest siblings (sync lock, download archive). Empty means a new
	// temporary directory.
	workspaceParent string
}

type shutdownOption func(*shutdownOptions)

// withWorkspaceParent places the guest workspace in dir.
func withWorkspaceParent(dir string) shutdownOption {
	return func(o *shutdownOptions) { o.workspaceParent = dir }
}

func newShutdownFixture(t *testing.T, cfg Config, gateProcedure string, opts ...shutdownOption) *shutdownFixture {
	t.Helper()
	needPOSIX(t)
	var options shutdownOptions
	for _, opt := range opts {
		opt(&options)
	}
	srv := sandruntest.New()
	t.Cleanup(srv.Close)
	org := srv.AddOrganization("test").GetOrganizationId()
	if options.workspaceParent == "" {
		options.workspaceParent = t.TempDir()
	}
	ws := filepath.Join(options.workspaceParent, "work")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	srv.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, ws)

	paused, release := context.WithCancel(t.Context())
	arrived := make(chan struct{}, 1)
	var gating atomic.Bool
	gating.Store(true)
	var holdingCleanup, gateCanceled atomic.Bool
	cleanupArrived := make(chan struct{}, 1)
	cleanupHeld, releaseCleanupHeld := context.WithCancel(t.Context())
	releaseCleanup := sync.OnceFunc(releaseCleanupHeld)
	gated := toolDeadlineTransport(func(req *http.Request) (*http.Response, error) {
		if gating.Load() && req.URL.Path == gateProcedure {
			select {
			case arrived <- struct{}{}:
			default:
			}
			select {
			case <-paused.Done():
			case <-req.Context().Done():
				gateCanceled.Store(true)
				return nil, req.Context().Err()
			}
		}
		// The cleanup of a canceled transfer runs guest commands on a context
		// that outlives the cancellation (cleanupTimeout), so a held exec ends
		// only at releaseCleanup or at that deadline.
		if holdingCleanup.Load() && gateCanceled.Load() && req.URL.Path == sandrunv1connect.DevSessionServiceExecDevSessionProcedure {
			select {
			case cleanupArrived <- struct{}{}:
			default:
			}
			select {
			case <-cleanupHeld.Done():
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return http.DefaultTransport.RoundTrip(req)
	})
	newSDK := func(transport http.RoundTripper) func() *sandrun.Client {
		return func() *sandrun.Client {
			c, err := sandrun.New(sandrun.Options{BaseURL: srv.URL, APIKey: srv.APIKey, HTTPClient: &http.Client{Transport: transport}})
			if err != nil {
				t.Fatal(err)
			}
			return c
		}
	}
	gatedClient := newSDK(gated)
	cfg.Client = func(context.Context) (*sandrun.Client, error) { return gatedClient(), nil }
	cfg.OrganizationID = org
	if cfg.LookupEnv == nil {
		cfg.LookupEnv = func(string) (string, bool) { return "", false }
	}
	if cfg.WorkDir == "" {
		cfg.WorkDir = t.TempDir()
	}
	s := New(cfg)
	t.Cleanup(s.Close)
	// Registered after Server.Close so that it runs before it: a held cleanup
	// would otherwise block the close after an early fatal assertion.
	t.Cleanup(releaseCleanup)

	runCtx, cancelRun := context.WithCancel(t.Context())
	t.Cleanup(cancelRun)
	st, ct := mcp.NewInMemoryTransports()
	runDone := make(chan error, 1)
	go func() { runDone <- s.Run(runCtx, st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })

	return &shutdownFixture{
		t: t, srv: srv, org: org, ws: ws, server: s, client: cs, cancelRun: cancelRun, runDone: runDone, arrived: arrived,
		release: func() { gating.Store(false); release() },
		// An SDK client that is not gated: the later session of the same user.
		newClient:      newSDK(http.DefaultTransport),
		holdingCleanup: &holdingCleanup,
		cleanupArrived: cleanupArrived,
		releaseCleanup: releaseCleanup,
	}
}

// startTransfer calls a transfer tool without waiting and returns its ID
// when the SDK request to the gate procedure has arrived.
func (f *shutdownFixture) startTransfer(tool string, args map[string]any) string {
	f.t.Helper()
	args["wait_seconds"] = 0
	res, err := f.client.CallTool(f.t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil || res.IsError {
		f.t.Fatalf("%s = %v, %+v", tool, err, res)
	}
	select {
	case <-f.arrived:
	case <-time.After(5 * time.Second):
		f.t.Fatalf("%s did not reach the gated request", tool)
	}
	sc, _ := res.StructuredContent.(map[string]any)
	id, _ := sc["transfer_id"].(string)
	if id == "" || sc["running"] != true {
		f.t.Fatalf("%s result = %+v, want a running transfer", tool, sc)
	}
	return id
}

func (f *shutdownFixture) session() string {
	f.t.Helper()
	return f.sessionForProfile("linux")
}

func (f *shutdownFixture) sessionForProfile(profile string) string {
	f.t.Helper()
	res, err := f.client.CallTool(f.t.Context(), &mcp.CallToolParams{Name: "create_session", Arguments: map[string]any{"profile": profile}})
	if err != nil || res.IsError {
		f.t.Fatalf("create_session = %v, %+v", err, res)
	}
	sc, _ := res.StructuredContent.(map[string]any)
	session, _ := sc["session"].(map[string]any)
	id, _ := session["session_id"].(string)
	if id == "" {
		f.t.Fatalf("create_session result = %+v", sc)
	}
	return id
}

// shutdown ends the MCP connection the way the process does: stdin EOF (the
// client closes) or the first interrupt (the Run context ends).
func (f *shutdownFixture) shutdown(mode shutdownMode) {
	f.t.Helper()
	switch mode {
	case shutdownStdinEOF:
		f.client.Close()
	case shutdownInterrupt:
		f.cancelRun()
	default:
		f.t.Fatalf("unknown shutdown mode %q", mode)
	}
}

// holdCleanup makes the cleanup of the canceled transfer wait at the cleanup
// checkpoint until releaseCleanup is called.
func (f *shutdownFixture) holdCleanup() {
	f.t.Helper()
	f.holdingCleanup.Store(true)
}

// assertDrainHeld checks that the cleanup of the canceled transfer reached the
// checkpoint and that Run does not return while the checkpoint holds it.
func (f *shutdownFixture) assertDrainHeld() {
	f.t.Helper()
	select {
	case <-f.cleanupArrived:
	case <-f.runDone:
		f.t.Fatal("Run returned before the transfer cleanup started")
	case <-time.After(5 * time.Second):
		f.t.Fatal("the transfer cleanup did not reach the cleanup checkpoint")
	}
	select {
	case <-f.runDone:
		f.t.Fatal("Run returned while the transfer cleanup was still held")
	case <-time.After(pendingRunWindow):
	}
}

// pendingRunWindow is how long assertDrainHeld watches Run for an early return.
// A Run that does not wait for the cleanup returns within milliseconds.
const pendingRunWindow = 200 * time.Millisecond

// listPrefixed returns the names of the entries of dir that start with prefix.
// It lists the literal directory, so glob syntax in dir (for example brackets
// in a temporary directory name) does not change which entries match, and it
// fails the test on a lookup error instead of reporting an empty result.
func listPrefixed(t *testing.T, dir, prefix string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("list %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			names = append(names, e.Name())
		}
	}
	return names
}

// waitRun waits for Run to return and checks its result against the permitted
// results of the shutdown mode.
func (f *shutdownFixture) waitRun(mode shutdownMode, limit time.Duration) {
	f.t.Helper()
	select {
	case err := <-f.runDone:
		if !runResultAllowed(mode, err) {
			f.t.Errorf("Run after %s = %v, want %s", mode, err, mode.allowedRunResult())
		}
	case <-time.After(limit):
		f.t.Fatalf("Run did not return within %v", limit)
	}
}

// allowedRunResult describes the Run results that mode permits.
func (m shutdownMode) allowedRunResult() string {
	switch m {
	case shutdownStdinEOF:
		return "nil or io.EOF"
	case shutdownInterrupt:
		return "nil or a context cancellation error"
	default:
		return "no result for an unknown shutdown mode"
	}
}

// runResultAllowed reports whether err is a result that Run may return after
// the shutdown of the given mode. It mirrors the result handling of the sandrun
// mcp command in cmds/delino/internal/sandruncmd/mcp.go, which treats nil and io.EOF
// as a normal end and returns every other error while the caller context is
// live: an end of standard input must therefore return nil or io.EOF only.
func runResultAllowed(mode shutdownMode, err error) bool {
	if err == nil {
		return true
	}
	switch mode {
	case shutdownStdinEOF:
		return errors.Is(err, io.EOF)
	case shutdownInterrupt:
		// The SDK reports the canceled Run context as a new error value whose
		// text is the context error, so errors.Is does not match it.
		return errors.Is(err, context.Canceled) || err.Error() == context.Canceled.Error()
	default:
		return false
	}
}

// TestRunDrainsSyncBeforeReturning checks that Run returns only after a
// canceled sync released its guest lock, so a later unforced sync of the same
// session succeeds instead of failing with ErrSyncLocked. The lock release is
// held at the cleanup checkpoint to show that Run waits for it.
func TestRunDrainsSyncBeforeReturning(t *testing.T) { //nolint:paralleltest // Not parallel: newTransferRepo changes the process environment.
	for _, mode := range []shutdownMode{shutdownStdinEOF, shutdownInterrupt} {
		t.Run(string(mode), func(t *testing.T) {
			repo := newTransferRepo(t)
			if err := os.WriteFile(filepath.Join(repo, "main.c"), []byte("int main(){}"), 0o644); err != nil {
				t.Fatal(err)
			}
			f := newShutdownFixture(t, Config{WorkDir: repo}, sandrunv1connect.DevSessionServiceWriteDevSessionFileProcedure)
			f.holdCleanup()
			id := f.session()
			f.startTransfer("sync", map[string]any{"session_id": id})
			if _, err := os.Stat(f.ws + syncLockSuffix); err != nil {
				t.Fatalf("the active sync does not hold the guest lock: %v", err)
			}

			f.shutdown(mode)
			f.assertDrainHeld()
			if _, err := os.Stat(f.ws + syncLockSuffix); err != nil {
				t.Fatalf("the guest sync lock is gone while its release is held: %v", err)
			}
			f.releaseCleanup()
			f.waitRun(mode, 10*time.Second)

			if _, err := os.Stat(f.ws + syncLockSuffix); !os.IsNotExist(err) {
				t.Fatalf("Run returned with the guest sync lock still held: %v", err)
			}
			res, err := f.newClient().Sync(t.Context(), sandrun.SyncParams{OrganizationID: f.org, DevSessionID: id, LocalDir: repo})
			if err != nil || res == nil || res.Uploaded != 1 {
				t.Fatalf("unforced sync after shutdown = %+v, %v, want one uploaded file", res, err)
			}
		})
	}
}

// TestRunDrainsDownloadStagingCleanup checks that Run returns only after a
// canceled download removed its local staging directory and its guest archive.
// The archive removal is held at the cleanup checkpoint to show that Run waits
// for it. The second case puts the destination and the workspace under a
// directory whose name has glob syntax: the fixture lists literal directories,
// so the entries are still found.
func TestRunDrainsDownloadStagingCleanup(t *testing.T) {
	t.Parallel()
	// A directory name with glob characters is not valid on Windows, so skip
	// before the parent directories are created (newShutdownFixture skips too
	// late for them).
	needPOSIX(t)
	// The local staging directory and the guest archive (a sibling of the
	// workspace) share this marker.
	const marker = ".sandrun-download-"
	for _, parent := range []struct {
		name string
		dir  func(t *testing.T) string
	}{
		{"plain parent", func(t *testing.T) string { return t.TempDir() }},
		{"glob syntax parent", func(t *testing.T) string {
			dir := filepath.Join(t.TempDir(), "parent[1]*?")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			return dir
		}},
	} {
		for _, mode := range []shutdownMode{shutdownStdinEOF, shutdownInterrupt} {
			t.Run(parent.name+"/"+string(mode), func(t *testing.T) {
				base := parent.dir(t)
				dest := filepath.Join(base, "dest")
				wsParent := filepath.Join(base, "guest")
				for _, dir := range []string{dest, wsParent} {
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				f := newShutdownFixture(t, Config{WorkDir: dest}, sandrunv1connect.DevSessionServiceReadDevSessionFileProcedure, withWorkspaceParent(wsParent))
				f.holdCleanup()
				id := f.session()
				if err := os.MkdirAll(filepath.Join(f.ws, "out"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(f.ws, "out", "a.txt"), []byte("built"), 0o644); err != nil {
					t.Fatal(err)
				}
				f.startTransfer("download", map[string]any{"session_id": id, "guest_path": "out", "local_path": "result"})
				if stages := listPrefixed(t, dest, marker); len(stages) != 1 {
					t.Fatalf("the active download left staging directories %v, want one", stages)
				}
				archivePrefix := filepath.Base(f.ws) + marker
				if archives := listPrefixed(t, wsParent, archivePrefix); len(archives) != 1 {
					t.Fatalf("the active download left guest archives %v, want one", archives)
				}

				f.shutdown(mode)
				f.assertDrainHeld()
				if archives := listPrefixed(t, wsParent, archivePrefix); len(archives) != 1 {
					t.Fatalf("the guest archives %v changed while their removal is held, want one", archives)
				}
				f.releaseCleanup()
				f.waitRun(mode, 10*time.Second)

				if left := listPrefixed(t, dest, marker); len(left) != 0 {
					t.Errorf("Run returned with local staging left: %v", left)
				}
				if left := listPrefixed(t, wsParent, archivePrefix); len(left) != 0 {
					t.Errorf("Run returned with the guest archive left: %v", left)
				}
				if _, err := os.Stat(filepath.Join(dest, "result")); !os.IsNotExist(err) {
					t.Errorf("the canceled download published its destination: %v", err)
				}
			})
		}
	}
}

// TestRunDrainDeadlineBoundsShutdown checks that a worker that cannot finish
// delays Run by the drain timeout only, and that Run does not force it.
func TestRunDrainDeadlineBoundsShutdown(t *testing.T) {
	t.Parallel()
	const drainTimeout = 200 * time.Millisecond
	var logs syncBuffer
	f := newShutdownFixture(t, Config{
		drainTimeout: drainTimeout,
		Logger:       slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}, sandrunv1connect.DevSessionServiceGetDevSessionProcedure)

	started, stuck := make(chan struct{}), make(chan struct{})
	// Registered after the fixture so that it runs before Server.Close: an
	// early fatal assertion must not leave the worker blocked.
	release := sync.OnceFunc(func() { close(stuck) })
	t.Cleanup(release)
	var workerCanceled atomic.Bool
	if _, err := f.server.startTransfer("sync", "", func(ctx context.Context, _ *transfer) {
		close(started)
		<-ctx.Done()
		workerCanceled.Store(true)
		<-stuck // A cleanup that does not finish.
	}); err != nil {
		t.Fatal(err)
	}
	// Admission can succeed without dispatching the worker; fail at this
	// checkpoint instead of hanging before the shutdown timing starts.
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("transfer worker did not start before shutdown")
	case <-t.Context().Done():
		t.Fatal("test ended before the transfer worker started")
	}

	begin := time.Now()
	f.shutdown(shutdownStdinEOF)
	f.waitRun(shutdownStdinEOF, 10*time.Second)
	elapsed := time.Since(begin)
	if elapsed < drainTimeout {
		t.Errorf("Run returned after %v, before the drain timeout %v, with a worker still running", elapsed, drainTimeout)
	}
	if elapsed > 5*time.Second {
		t.Errorf("Run took %v, want a bound near the drain timeout %v", elapsed, drainTimeout)
	}
	if !workerCanceled.Load() {
		t.Error("shutdown did not cancel the transfer worker")
	}
	if !strings.Contains(logs.String(), "did not stop before the shutdown drain ended") {
		t.Errorf("logs = %q, want the drain deadline warning", logs.String())
	}

	// Run rejects a transfer after the drain instead of starting a worker
	// that nothing waits for.
	if _, err := f.server.startTransfer("sync", "", func(context.Context, *transfer) {}); err == nil {
		t.Error("startTransfer after shutdown succeeded")
	}
	release()
	if !f.server.settle(5 * time.Second) {
		t.Error("the transfer worker did not end after release")
	}
}

// TestRunDoesNotWaitWithoutTransfers checks that the drain adds no delay when
// no transfer runs.
func TestRunDoesNotWaitWithoutTransfers(t *testing.T) {
	t.Parallel()
	f := newShutdownFixture(t, Config{drainTimeout: time.Minute}, sandrunv1connect.DevSessionServiceGetDevSessionProcedure)
	begin := time.Now()
	f.shutdown(shutdownStdinEOF)
	f.waitRun(shutdownStdinEOF, 10*time.Second)
	if elapsed := time.Since(begin); elapsed > 5*time.Second {
		t.Errorf("Run took %v without active transfers", elapsed)
	}
}

// TestCanceledToolWaitKeepsTransferRunning checks that the cancellation of one
// tool call ends its wait only: the original server wait ends while the sync
// stays gated, then the sync keeps running, stays queryable by ID and
// completes.
func TestCanceledToolWaitKeepsTransferRunning(t *testing.T) { //nolint:paralleltest // Not parallel: newTransferRepo changes the process environment.
	repo := newTransferRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "main.c"), []byte("int main(){}"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The SDK client returns its own context error without waiting for the
	// server handler, so the client result alone does not prove that the
	// original server wait ended. The hook reports each wait end. The
	// channel holds one signal, and the first one belongs to the sync call:
	// the transfer_status polls start after the test has read it.
	waitEnded := make(chan struct{}, 1)
	f := newShutdownFixture(t, Config{WorkDir: repo, afterTransferWait: func() {
		select {
		case waitEnded <- struct{}{}:
		default:
		}
	}}, sandrunv1connect.DevSessionServiceWriteDevSessionFileProcedure)
	id := f.session()

	// The call waits for the end of the sync, then the client cancels it.
	callCtx, cancelCall := context.WithCancel(t.Context())
	defer cancelCall()
	called := make(chan error, 1)
	go func() {
		_, err := f.client.CallTool(callCtx, &mcp.CallToolParams{Name: "sync", Arguments: map[string]any{"session_id": id}})
		called <- err
	}()
	select {
	case <-f.arrived:
	case <-time.After(5 * time.Second):
		t.Fatal("sync did not reach the gated request")
	}
	cancelCall()
	select {
	case err := <-called:
		if err == nil {
			t.Fatal("the canceled sync call succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the canceled sync call did not return")
	}
	// The gate is still closed, so only the cancellation can end the wait of
	// the original handler. A handler that waits for the worker fails here.
	select {
	case <-waitEnded:
	case <-time.After(5 * time.Second):
		t.Fatal("the server wait of the canceled sync call did not end while the transfer was gated")
	}

	f.server.mu.Lock()
	var transferID string
	for tid := range f.server.transfers {
		transferID = tid
	}
	f.server.mu.Unlock()
	if transferID == "" {
		t.Fatal("canceling the call removed the transfer")
	}
	lockRequests := func() []string {
		t.Helper()
		var forces []string
		for _, req := range f.srv.ExecRequests() {
			if force, isLock := req.GetEnv()["SANDRUN_SYNC_FORCE"]; isLock && req.GetDevSessionId() == id {
				forces = append(forces, force)
			}
		}
		return forces
	}
	guestCommands := len(f.srv.ExecRequests())
	for _, retry := range []struct {
		id    string
		force bool
	}{
		{id: id},
		{id: id, force: true},
		{id: strings.ToUpper(id), force: true},
	} {
		retryCtx, cancelRetry := context.WithTimeout(t.Context(), 5*time.Second)
		res, err := f.client.CallTool(retryCtx, &mcp.CallToolParams{Name: "sync", Arguments: map[string]any{
			"session_id": retry.id, "force": retry.force,
		}})
		cancelRetry()
		if err != nil || !res.IsError {
			t.Fatalf("retry sync (session %s, force %t) = %+v, %v; want a tool error", retry.id, retry.force, res, err)
		}
		msg := res.Content[0].(*mcp.TextContent).Text
		if !strings.HasPrefix(msg, "failed_precondition:") || !strings.Contains(msg, transferID) || !strings.Contains(msg, "transfer_status") {
			t.Fatalf("retry sync (session %s, force %t) = %q; want failed_precondition with %s and transfer_status", retry.id, retry.force, msg, transferID)
		}
	}
	if got := len(f.srv.ExecRequests()); got != guestCommands {
		t.Fatalf("rejected retries started %d guest commands", got-guestCommands)
	}
	if forces := lockRequests(); len(forces) != 1 || forces[0] != "0" {
		t.Fatalf("lock requests before release = %v, want one unforced lock", forces)
	}

	otherWorkspace := t.TempDir()
	f.srv.AddDevSessionProfile(f.org, "other", sandrunv1.GuestOs_GUEST_OS_LINUX, otherWorkspace)
	otherSession := f.sessionForProfile("other")
	otherTransfer := f.startTransfer("sync", map[string]any{"session_id": otherSession})
	if otherTransfer == transferID {
		t.Fatal("sync for a different session returned the original transfer ID")
	}

	poll := func(args map[string]any) map[string]any {
		t.Helper()
		res, err := f.client.CallTool(t.Context(), &mcp.CallToolParams{Name: "transfer_status", Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("transfer_status = %v, %+v", err, res)
		}
		sc, _ := res.StructuredContent.(map[string]any)
		return sc
	}
	if sc := poll(map[string]any{"transfer_id": transferID, "wait_seconds": 0}); sc["running"] != true {
		t.Fatalf("transfer after the canceled call = %+v, want running", sc)
	}
	f.release()
	sc := poll(map[string]any{"transfer_id": transferID})
	if sc["running"] == true || sc["sync"] == nil {
		t.Fatalf("transfer after release = %+v, want a completed sync", sc)
	}
	if sc := poll(map[string]any{"transfer_id": otherTransfer}); sc["running"] == true || sc["sync"] == nil {
		t.Fatalf("other session transfer after release = %+v, want a completed sync", sc)
	}
	res, err := f.client.CallTool(t.Context(), &mcp.CallToolParams{Name: "sync", Arguments: map[string]any{
		"session_id": id, "force": true,
	}})
	if err != nil || res.IsError {
		t.Fatalf("forced sync after completion = %+v, %v", res, err)
	}
	sc, _ = res.StructuredContent.(map[string]any)
	if sc["running"] == true || sc["sync"] == nil || sc["transfer_id"] == transferID {
		t.Fatalf("forced sync after completion = %+v, want a new completed sync", sc)
	}
	if forces := lockRequests(); len(forces) != 2 || forces[1] != "1" {
		t.Fatalf("lock requests after retry = %v, want the original lock and one forced lock", forces)
	}
}

// syncBuffer is a concurrency-safe log sink.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
