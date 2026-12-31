// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// TestSyncPlansAgainUnderTheLock starts with a matching manifest. Another
// sync replaces a.txt and the manifest before this sync takes the lock.
func TestSyncPlansAgainUnderTheLock(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{"a.txt": "v1"}, nil, "")
	ctx := context.Background()
	if _, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}); err != nil {
		t.Fatal(err)
	}
	want := guestManifest(t, ds)
	// Build the other sync's manifest here: the callback below runs on the fake
	// server's request goroutine, where t.Fatal must not be called.
	replaced := manifest{Version: want.Version, PathsValidated: want.PathsValidated, Files: maps.Clone(want.Files)}
	sum := sha256.Sum256([]byte("v2"))
	replaced.Files["a.txt"] = manifestEntry{Size: 2, SHA256: hex.EncodeToString(sum[:]), Mode: modeFile}
	replacedBody, err := json.Marshal(replaced)
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu       sync.Mutex
		other    bool
		writeErr error
	)
	srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
		mu.Lock()
		defer mu.Unlock()
		if other || req.GetEnv()[guestEnvLock] == "" || req.GetEnv()[guestEnvForce] == "" {
			return
		}
		// The other sync ends just before this sync takes the lock.
		other = true
		writeErr = errors.Join(
			os.WriteFile(filepath.Join(ws, "a.txt"), []byte("v2"), 0o644),
			os.WriteFile(ws+manifestSuffix, replacedBody, 0o644),
		)
	}
	res, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	mu.Lock()
	tookLock, failure := other, writeErr
	mu.Unlock()
	// Report the fixture's own failure first: it explains any sync error below.
	if failure != nil {
		t.Fatalf("replacing the guest files before the lock failed: %v (sync error: %v)", failure, err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if !tookLock {
		t.Fatal("the sync took no lock")
	}
	if res.Uploaded != 1 || readGuest(t, ds, "a.txt") != "v1" {
		t.Fatalf("sync = %+v, a.txt = %q", res, readGuest(t, ds, "a.txt"))
	}
	if m := guestManifest(t, ds); !maps.Equal(m.Files, want.Files) {
		t.Fatalf("manifest = %+v, want %+v", m, want)
	}
	if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the sync kept its lock")
	}
}

func TestSyncUnchangedTakesLock(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	const warning = "the guest could not release the sync lock; the next sync may need force"
	for _, tc := range []struct {
		name        string
		existing    bool
		force       bool
		failCleanup bool
	}{
		{name: "held lock", existing: true},
		{name: "force stale lock", existing: true, force: true},
		{name: "cleanup failure", failCleanup: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			dir := newRepo(t, map[string]string{"a.txt": "v1"}, nil, "")
			params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
			if _, err := c.Sync(ctx, params); err != nil {
				t.Fatal(err)
			}
			ws := ds.GetWorkspacePath()
			lock := ws + lockSuffix
			marker := filepath.Join(lock, "existing")
			if tc.existing {
				if err := os.Mkdir(lock, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(marker, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			readsBefore := len(srv.ReadRequests())
			execsBefore := srv.Calls(execProc)
			writesBefore := srv.Calls(writeProc)
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				switch {
				case env[guestEnvLock] == lock && env[guestEnvForce] != "":
					if n := len(srv.ReadRequests()) - readsBefore; n != 1 {
						t.Errorf("manifest reads before lock = %d, want 1", n)
					}
					if (env[guestEnvForce] == "1") != tc.force {
						t.Errorf("force lock value = %q, force = %t", env[guestEnvForce], tc.force)
					}
					if tc.failCleanup {
						srv.Fail(execProc, connect.NewError(connect.CodePermissionDenied, errors.New("cleanup denied")))
					}
				case env[guestEnvLock] == lock && env[guestEnvWorkspace] == "":
					if reads := srv.ReadRequests()[readsBefore:]; len(reads) != 4 || reads[1].GetPath() != ws+manifestSuffix || reads[2].GetPath() != ws+pendingUpdatesSuffix || reads[3].GetPath() != ws+createdFilesSuffix {
						t.Errorf("expected a second manifest read, a pending update read and a created-file record read before cleanup, got %v", reads)
					}
					if _, err := os.Stat(lock); err != nil {
						t.Errorf("lock before cleanup: %v", err)
					}
					if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("stale lock marker before cleanup: %v", err)
					}
				default:
					t.Error("unchanged sync ran an unexpected guest command")
				}
			}
			var phases []TransferPhase
			params.Force = tc.force
			params.Progress = func(p TransferProgress) { phases = append(phases, p.Phase) }
			res, err := c.Sync(ctx, params)
			if srv.Calls(writeProc) != writesBefore {
				t.Fatal("unchanged sync wrote to the guest")
			}
			if tc.existing && !tc.force {
				if res != nil || !errors.Is(err, ErrSyncLocked) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
					t.Fatalf("locked sync = %+v, %v", res, err)
				}
				if _, err := os.Stat(marker); err != nil {
					t.Fatalf("existing lock marker: %v", err)
				}
				return
			}
			if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.Skipped != 1 || res.BytesSent != 0 {
				t.Fatalf("unchanged sync = %+v, %v", res, err)
			}
			if n := srv.Calls(execProc) - execsBefore; n != 2 {
				t.Fatalf("guest commands = %d, want lock and cleanup", n)
			}
			if !slices.Equal(phases, []TransferPhase{TransferPreparing, TransferDone}) {
				t.Fatalf("unchanged sync phases = %v", phases)
			}
			_, statErr := os.Stat(lock)
			if tc.failCleanup {
				if !slices.Equal(res.Warnings, []string{warning}) || statErr != nil {
					t.Fatalf("cleanup failure warnings = %v, lock stat = %v", res.Warnings, statErr)
				}
			} else if len(res.Warnings) != 0 || !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("cleanup warnings = %v, lock stat = %v", res.Warnings, statErr)
			}
		})
	}
}

func TestSyncLockAndRestartAfterStoppedSync(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	dir := newRepo(t, map[string]string{"a.txt": "a", "b.txt": "b"}, nil, "")
	ctx := context.Background()

	// A lock that a stopped sync left.
	lock := ds.GetWorkspacePath() + lockSuffix
	if err := os.Mkdir(lock, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if !errors.Is(err, ErrSyncLocked) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("locked sync = %v", err)
	}
	if _, err := os.Stat(lock); err != nil {
		t.Fatal("a locked sync removed the other sync's lock")
	}
	if srv.Calls(writeProc) != 0 {
		t.Fatal("a locked sync uploaded")
	}

	// A sync that stops during the upload leaves the old (missing)
	// manifest and releases its lock; the next sync sends everything.
	srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("stopped")))
	_, err = c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir, Force: true})
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("stopped sync = %v", err)
	}
	if _, err := os.Stat(ds.GetWorkspacePath() + manifestSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a stopped sync wrote the manifest")
	}
	if _, err := os.Stat(lock); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a failed sync kept its lock")
	}
	res, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if err != nil || res.Uploaded != 2 {
		t.Fatalf("restart = %+v %v", res, err)
	}

	// An unreadable manifest counts as empty.
	if err := os.WriteFile(ds.GetWorkspacePath()+manifestSuffix, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
	if err != nil || res.Uploaded != 2 {
		t.Fatalf("sync after a broken manifest = %+v %v", res, err)
	}

	// A session that is not running fails before any guest command.
	srv.SetSessionState(ds.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_STARTING)
	if _, err := c.Sync(ctx, SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("sync of a starting session = %v", err)
	}
}

func TestSyncLockAcquisitionStreamLoss(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	needPOSIX(t)
	unrelated := filepath.Join(t.TempDir(), "unrelated")
	if err := os.WriteFile(unrelated, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(guestEnvAliasReplace, unrelated)
	t.Setenv(guestEnvPendingUpdates, unrelated)
	for _, tc := range []struct {
		name     string
		exitCode int64
		unknown  bool
	}{
		{name: "existing workspace", exitCode: 0},
		{name: "missing workspace", exitCode: exitWorkspaceMissing},
		{name: "contention", exitCode: exitLocked},
		{name: "unavailable replay", exitCode: 0, unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			ws := ds.GetWorkspacePath()
			lock := ws + lockSuffix
			manifestPath := ws + manifestSuffix
			params := SyncParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
				LocalDir: newRepo(t, map[string]string{"a.txt": "previous"}, nil, ""),
			}
			if _, err := c.Sync(ctx, params); err != nil {
				t.Fatal(err)
			}
			previous, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(params.LocalDir, "a.txt"), []byte("pending"), 0o644); err != nil {
				t.Fatal(err)
			}
			missing := tc.exitCode == exitWorkspaceMissing
			if missing {
				if err := os.RemoveAll(ws); err != nil {
					t.Fatal(err)
				}
			}
			if tc.exitCode == exitLocked {
				if err := os.Mkdir(lock, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(lock, "owner"), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			attachProc := sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure
			if tc.unknown {
				srv.Fail(attachProc, connect.NewError(connect.CodeNotFound, errors.New("exec unknown")))
			}
			syncCtx, cancelSync := context.WithCancel(ctx)
			defer cancelSync()
			fault := &syncLockStreamFault{ctx: syncCtx, cancel: cancelSync}
			c.devSessions = sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, srv.URL,
				connect.WithInterceptors(&authInterceptor{client: c}, fault))

			commands, writes, attaches := len(srv.ExecRequests()), srv.Calls(writeProc), srv.Calls(attachProc)
			res, err := c.Sync(syncCtx, params)
			var streamErr *ExecStreamError
			if res != nil || !errors.As(err, &streamErr) || !errors.Is(err, context.Canceled) || !streamErr.Started {
				t.Fatalf("sync = %+v, %v, want original stream cancellation after Started", res, err)
			}
			if !fault.withheld || fault.exitCode != tc.exitCode {
				t.Fatalf("withheld exit = %t and code = %d, want code %d", fault.withheld, fault.exitCode, tc.exitCode)
			}
			if got := srv.Calls(attachProc) - attaches; got != 1 {
				t.Fatalf("attach calls = %d, want 1", got)
			}
			if got := srv.Calls(writeProc) - writes; got != 0 {
				t.Fatalf("interrupted sync made %d write calls", got)
			}
			requests := srv.ExecRequests()[commands:]
			acquired := !tc.unknown && tc.exitCode != exitLocked
			wantCommands := 1
			if acquired {
				wantCommands++
			}
			if len(requests) != wantCommands || requests[0].GetExecId() != streamErr.ExecID {
				t.Fatalf("sync issued %d commands, want %d starting with the original lock exec", len(requests), wantCommands)
			}
			if acquired && !maps.Equal(requests[1].GetEnv(), map[string]string{
				guestEnvLock: lock, guestEnvAliasReplace: "", guestEnvPendingUpdates: "",
				guestEnvCreatedRecord: "", guestEnvInspectList: "", guestEnvInspectResult: "",
			}) {
				t.Fatal("recovery cleanup must target only the lock and ignore inherited lists")
			}
			if got, err := os.ReadFile(unrelated); err != nil || string(got) != "keep" {
				t.Fatalf("sync touched an inherited list: %q, %v", got, err)
			}
			_, statErr := os.Stat(lock)
			if acquired && !errors.Is(statErr, os.ErrNotExist) || !acquired && statErr != nil {
				t.Fatalf("lock stat = %v, confirmed acquisition = %t", statErr, acquired)
			}
			current, err := os.ReadFile(manifestPath)
			if err != nil || !bytes.Equal(current, previous) {
				t.Fatalf("manifest changed after interrupted acquisition: read error = %v", err)
			}
			if missing {
				if _, err := os.Stat(ws); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("interrupted acquisition restored workspace: %v", err)
				}
			} else if got := readGuest(t, ds, "a.txt"); got != "previous" {
				t.Fatalf("interrupted acquisition changed the guest file to %q", got)
			}
			if !acquired {
				if tc.exitCode == exitLocked {
					if _, err := os.Stat(filepath.Join(lock, "owner")); err != nil {
						t.Fatalf("other sync's lock marker: %v", err)
					}
				}
				if _, err := c.Sync(ctx, params); !errors.Is(err, ErrSyncLocked) {
					t.Fatalf("retry with retained lock = %v, want ErrSyncLocked", err)
				}
				return
			}
			if res, err := c.Sync(ctx, params); err != nil || res.Uploaded != 1 {
				t.Fatalf("ordinary retry = %+v, %v", res, err)
			}
			if got := readGuest(t, ds, "a.txt"); got != "pending" {
				t.Errorf("guest file after retry = %q, want pending", got)
			}
		})
	}
}

type syncLockStreamFault struct {
	ctx      context.Context
	cancel   context.CancelFunc
	withheld bool
	exitCode int64
}

func (*syncLockStreamFault) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc { return next }

func (*syncLockStreamFault) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

func (f *syncLockStreamFault) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		if ctx == f.ctx && spec.Procedure == execProc {
			return &syncLockStreamConn{StreamingClientConn: conn, fault: f}
		}
		return conn
	}
}

type syncLockStreamConn struct {
	connect.StreamingClientConn
	fault *syncLockStreamFault
}

func (c *syncLockStreamConn) Receive(msg any) error {
	if err := c.StreamingClientConn.Receive(msg); err != nil {
		return err
	}
	if exited := msg.(*sandrunv1.ExecDevSessionResponse).GetEvent().GetExited(); exited != nil {
		// The real guest command ended. Cancel before the SDK receives Exited
		// and let the fixture replay the original result through Attach.
		c.fault.withheld, c.fault.exitCode = true, exited.GetExitCode()
		c.fault.cancel()
		return context.Canceled
	}
	return nil
}

type syncLockAttachTimeout struct {
	sandrunv1connect.DevSessionServiceClient
	req *sandrunv1.AttachDevSessionExecRequest
}

func (a *syncLockAttachTimeout) AttachDevSessionExec(ctx context.Context, req *connect.Request[sandrunv1.AttachDevSessionExecRequest]) (*connect.ServerStreamForClient[sandrunv1.AttachDevSessionExecResponse], error) {
	a.req = req.Msg
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSyncLockAcquisitionRecoveryTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		attach := &syncLockAttachTimeout{}
		c := &Client{devSessions: attach, logger: slog.New(slog.DiscardHandler)}
		ds := &sandrunv1.DevSession{OrganizationId: "org", DevSessionId: "session"}
		streamErr := &ExecStreamError{ExecID: "lock-exec", StdoutOffset: 9, StderrOffset: 7}
		start := time.Now()
		if c.syncLockAcquired(ctx, ds, streamErr) {
			t.Fatal("timeout confirmed acquisition")
		}
		if elapsed := time.Since(start); elapsed != 30*time.Second {
			t.Errorf("recovery elapsed = %v, want 30s", elapsed)
		}
		req := attach.req
		if req.GetOrganizationId() != "org" || req.GetDevSessionId() != "session" ||
			req.GetExecId() != "lock-exec" || req.GetStdoutOffset() != 9 || req.GetStderrOffset() != 7 {
			t.Errorf("recovery attached with unexpected request: %v", req)
		}
	})
}

func TestSyncApplyStreamLoss(t *testing.T) { //nolint:paralleltest // Not parallel: changes the process environment.
	needPOSIX(t)
	for _, tc := range []struct {
		name    string
		unknown bool
	}{
		{name: "terminal"},
		{name: "unknown", unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
			defer stop()
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			params := func(content string) SyncParams {
				return SyncParams{
					OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
					LocalDir: newRepo(t, map[string]string{"a.txt": content}, nil, ""),
				}
			}
			initial, first, second := params("initial"), params("first"), params("second")
			if err := os.WriteFile(filepath.Join(initial.LocalDir, "obsolete.txt"), []byte("obsolete"), 0o644); err != nil {
				t.Fatal(err)
			}
			lock := ds.GetWorkspacePath() + lockSuffix
			var manifestAtCleanup atomic.Pointer[manifest]
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				if env[guestEnvLock] != lock || env[guestEnvArchive] == "" {
					return
				}
				body, err := os.ReadFile(ds.GetWorkspacePath() + manifestSuffix)
				if err != nil {
					t.Error(err)
					return
				}
				var published manifest
				if err := json.Unmarshal(body, &published); err != nil {
					t.Error(err)
					return
				}
				manifestAtCleanup.Store(&published)
			}
			if _, err := c.Sync(ctx, initial); err != nil {
				t.Fatal(err)
			}
			old := guestManifest(t, ds)
			requireOldManifest := func() {
				t.Helper()
				if got := guestManifest(t, ds); !maps.Equal(got.Files, old.Files) {
					t.Fatalf("manifest entries changed before a successful sync: %+v", got.Files)
				}
			}

			// Run the actual apply script and hold tar just before extraction.
			// Its process remains alive when the client cancels the stream.
			tarBin, err := exec.LookPath("tar")
			if err != nil {
				t.Fatal(err)
			}
			gate := t.TempDir()
			script := `#!/bin/sh
set -eu
if [ "$1" = --version ]; then exec "$SANDRUN_TEST_REAL_TAR" "$@"; fi
: > "$SANDRUN_TEST_GATE/started"
while [ ! -f "$SANDRUN_TEST_GATE/release" ]; do sleep 0.02; done
exec "$SANDRUN_TEST_REAL_TAR" "$@"
`
			if err := os.WriteFile(filepath.Join(gate, "tar"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("SANDRUN_TEST_GATE", gate)
			t.Setenv("SANDRUN_TEST_REAL_TAR", tarBin)
			t.Setenv("PATH", gate+string(os.PathListSeparator)+os.Getenv("PATH"))

			syncErr := make(chan error, 1)
			applyCtx, cancelApply := context.WithCancel(ctx)
			defer cancelApply()
			go func() {
				_, err := c.Sync(applyCtx, first)
				syncErr <- err
			}()
			waitFor := func(description string, ready func() bool) {
				t.Helper()
				ticker := time.NewTicker(5 * time.Millisecond)
				defer ticker.Stop()
				for !ready() {
					select {
					case err := <-syncErr:
						t.Fatalf("sync returned before %s: %v", description, err)
					case <-ctx.Done():
						t.Fatalf("waiting for %s: %v", description, ctx.Err())
					case <-ticker.C:
					}
				}
			}
			waitFor("apply to reach tar", func() bool {
				_, err := os.Stat(filepath.Join(gate, "started"))
				return err == nil
			})
			requests := srv.ExecRequests()
			apply := requests[len(requests)-1]
			archive, deletes := apply.GetEnv()[guestEnvArchive], apply.GetEnv()[guestEnvDeletes]
			if archive == "" || deletes == "" {
				t.Fatal("the apply request needs an archive and deletion list")
			}
			retainedPaths := []string{lock, archive, deletes}
			attachProc := sandrunv1connect.DevSessionServiceAttachDevSessionExecProcedure
			attachments := srv.Calls(attachProc)
			if tc.unknown {
				srv.Fail(attachProc, connect.NewError(connect.CodeNotFound, errors.New("exec unknown")))
			}
			cancelApply()
			requireCanceled := func() {
				t.Helper()
				select {
				case err := <-syncErr:
					var streamErr *ExecStreamError
					if !errors.As(err, &streamErr) || !errors.Is(err, context.Canceled) || streamErr.ExecID != apply.GetExecId() {
						t.Fatalf("sync returned %v, want original cancellation for apply %s", err, apply.GetExecId())
					}
				case <-ctx.Done():
					t.Fatalf("canceled sync did not return: %v", ctx.Err())
				}
			}
			if tc.unknown {
				requireCanceled()
			} else {
				waitFor("SDK to attach to apply", func() bool { return srv.Calls(attachProc) > attachments })
			}

			for _, path := range retainedPaths {
				if _, err := os.Stat(path); err != nil {
					t.Fatalf("apply still needs %s: %v", path, err)
				}
			}
			writes := srv.Calls(writeProc)
			if _, err := c.Sync(ctx, second); !errors.Is(err, ErrSyncLocked) {
				t.Fatalf("concurrent sync returned %v, want ErrSyncLocked", err)
			}
			if got := srv.Calls(writeProc); got != writes {
				t.Errorf("concurrent sync issued %d write calls", got-writes)
			}
			requireOldManifest()
			if err := os.WriteFile(filepath.Join(gate, "release"), nil, 0o644); err != nil {
				t.Fatal(err)
			}

			if tc.unknown {
				// The test observes apply directly so it can verify that a
				// command with an unknown outcome could still write.
				result, err := c.AttachExec(ctx, AttachParams{
					OrganizationID: org, DevSessionID: ds.GetDevSessionId(), ExecID: apply.GetExecId(),
				})
				if err != nil || result.Kind != ExecResultExited {
					t.Fatalf("observe original apply = %+v, %v", result, err)
				}
			} else {
				requireCanceled()
			}
			if got := readGuest(t, ds, "a.txt"); got != "first" {
				t.Fatalf("original apply wrote %q, want first", got)
			}
			requireOldManifest()
			applyCount := 0
			for _, req := range srv.ExecRequests() {
				if req.GetEnv()[guestEnvArchive] != "" && req.GetEnv()[guestEnvWorkspace] != "" {
					applyCount++
				}
			}
			if applyCount != 2 { // Initial sync and the canceled sync each applied once.
				t.Errorf("got %d apply commands, want 2", applyCount)
			}
			for _, path := range retainedPaths {
				_, err := os.Stat(path)
				if tc.unknown && err != nil || !tc.unknown && !errors.Is(err, os.ErrNotExist) {
					t.Errorf("stat %s after %s outcome: %v", path, tc.name, err)
				}
			}
			if tc.unknown {
				return
			}
			if res, err := c.Sync(ctx, second); err != nil || res.Uploaded != 1 {
				t.Fatalf("retry sync = %+v, %v", res, err)
			}
			if got := readGuest(t, ds, "a.txt"); got != "second" {
				t.Errorf("retry wrote %q, want second", got)
			}
			if _, err := os.Stat(lock); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("lock after successful retry: %v", err)
			}
			hash := sha256.Sum256([]byte("second"))
			if m := manifestAtCleanup.Load(); m == nil || m.Files["a.txt"].SHA256 != hex.EncodeToString(hash[:]) {
				t.Errorf("manifest at lock release = %+v, want second file hash", m)
			}
		})
	}
}
