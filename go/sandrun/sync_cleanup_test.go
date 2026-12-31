// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestSyncCleanupAfterCallerCancellation(t *testing.T) {
	t.Parallel()
	guestOS := sandrunv1.GuestOs_GUEST_OS_LINUX
	if runtime.GOOS == "windows" {
		guestOS = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	}
	for _, tc := range []struct {
		name        string
		changed     bool
		failCleanup bool
		warnings    []string
	}{
		{name: "unchanged"},
		{name: "changed", changed: true},
		{name: "unchanged cleanup fails", failCleanup: true, warnings: []string{
			"the guest could not release the sync lock; the next sync may need force",
		}},
		{name: "changed cleanup fails", changed: true, failCleanup: true, warnings: []string{
			"the guest could not remove the sync archive or release the sync lock; the next sync may need force",
			"the guest could not remove the pending sync updates; the next sync may upload those files again",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, guestOS)
			params := SyncParams{
				OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
				LocalDir: newRepo(t, map[string]string{"a.txt": "old"}, nil, ""),
			}
			if _, err := c.Sync(t.Context(), params); err != nil {
				t.Fatal(err)
			}
			contents, uploaded, skipped := "old", 0, 1
			if tc.changed {
				contents, uploaded, skipped = "new contents", 1, 0
				if err := os.WriteFile(filepath.Join(params.LocalDir, "a.txt"), []byte(contents), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			type contextKey struct{}
			value := new(int)
			parent, cancel := context.WithTimeout(context.WithValue(t.Context(), contextKey{}, value), 10*time.Second)
			defer cancel()
			syncCtx := &cancelAfterTransferCheck{Context: parent, cancel: cancel}
			workspace := ds.GetWorkspacePath()
			var progress []TransferProgress
			var cleanupCalls int
			params.Progress = func(p TransferProgress) { progress = append(progress, p) }
			fault := &syncCleanupCancellation{
				caller: syncCtx, changed: tc.changed, manifestPath: workspace + manifestSuffix,
				onCleanup: func(ctx context.Context, req *sandrunv1.ExecDevSessionRequest) {
					cleanupCalls++
					deadline, ok := ctx.Deadline()
					callerDeadline, _ := parent.Deadline()
					if parent.Err() != context.Canceled || ctx.Err() != nil || ctx.Value(contextKey{}) != value ||
						!ok || !deadline.After(callerDeadline) || time.Until(deadline) > 30*time.Second {
						t.Errorf("cleanup context: caller error = %v, error = %v, deadline = %v, value = %v",
							parent.Err(), ctx.Err(), deadline, ctx.Value(contextKey{}))
					}
					if len(progress) == 0 || progress[len(progress)-1].Phase == TransferDone {
						t.Errorf("progress before cleanup = %v", progress)
					}
					paths := []string{workspace + lockSuffix}
					if tc.changed {
						paths = append(paths, workspace+pendingUpdatesSuffix, req.GetEnv()[guestEnvArchive])
					}
					for _, path := range paths {
						if _, err := os.Stat(path); err != nil {
							t.Errorf("expected %q before cleanup: %v", path, err)
						}
					}
					if tc.failCleanup {
						srv.Fail(execProc, connect.NewError(connect.CodePermissionDenied, errors.New("cleanup denied")))
					}
				},
			}
			c.devSessions = sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, srv.URL,
				connect.WithInterceptors(&authInterceptor{client: c}, fault))
			res, err := c.Sync(syncCtx, params)
			if err != nil || res == nil || res.Uploaded != uploaded || res.Skipped != skipped || res.Deleted != 0 ||
				(res.BytesSent > 0) != tc.changed || !slices.Equal(res.Warnings, tc.warnings) {
				t.Fatalf("sync = %+v, %v", res, err)
			}
			if cleanupCalls != 1 {
				t.Fatalf("cleanup calls = %d, want 1", cleanupCalls)
			}
			done := TransferProgress{Phase: TransferDone, BytesDone: res.BytesSent, BytesTotal: res.BytesSent}
			if len(progress) == 0 || progress[len(progress)-1] != done {
				t.Errorf("progress = %v, want final event %+v", progress, done)
			}
			if got := readGuest(t, ds, "a.txt"); got != contents {
				t.Errorf("guest a.txt = %q, want %q", got, contents)
			}
			if got := guestManifest(t, ds).Files["a.txt"].Size; got != int64(len(contents)) {
				t.Errorf("manifest a.txt size = %d, want %d", got, len(contents))
			}
			if tc.failCleanup {
				return
			}
			for _, path := range []string{workspace + lockSuffix, workspace + pendingUpdatesSuffix} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("stat after cleanup of %q = %v, want not exist", path, err)
				}
			}
			if paths := artifactsBeside(t, workspace, ".sandrun-sync-"); len(paths) != 0 {
				t.Errorf("temporary sync files after cleanup = %v", paths)
			}
			c.devSessions = sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, srv.URL,
				connect.WithInterceptors(&authInterceptor{client: c}))
			retry, err := c.Sync(t.Context(), params)
			if err != nil || retry == nil || retry.Skipped != 1 || len(retry.Warnings) != 0 {
				t.Fatalf("unforced sync after cleanup = %+v, %v", retry, err)
			}
		})
	}
}

type cancelAfterTransferCheck struct {
	context.Context
	cancel context.CancelFunc
	armed  atomic.Bool
}

func (c *cancelAfterTransferCheck) Deadline() (time.Time, bool) {
	deadline, ok := c.Context.Deadline()
	// The transfer checks the caller's deadline just after checking Err.
	// Cancel here so the caller ends after the completed RPC's error check.
	if c.armed.Swap(false) {
		c.cancel()
	}
	return deadline, ok
}

type syncCleanupCancellation struct {
	caller       *cancelAfterTransferCheck
	changed      bool
	manifestPath string
	notFound     atomic.Int32
	onCleanup    func(context.Context, *sandrunv1.ExecDevSessionRequest)
}

func (f *syncCleanupCancellation) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		res, err := next(ctx, req)
		if write, ok := req.Any().(*sandrunv1.WriteDevSessionFileRequest); ok &&
			err == nil && write.GetPath() == f.manifestPath && write.GetFinal() && f.changed {
			f.caller.armed.Store(true)
		}
		return res, err
	}
}

func (*syncCleanupCancellation) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

func (f *syncCleanupCancellation) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		return &syncCleanupCancellationConn{StreamingClientConn: next(ctx, spec), ctx: ctx, fault: f}
	}
}

type syncCleanupCancellationConn struct {
	connect.StreamingClientConn
	ctx   context.Context
	fault *syncCleanupCancellation
}

func (c *syncCleanupCancellationConn) Send(msg any) error {
	if req, ok := msg.(*sandrunv1.ExecDevSessionRequest); ok {
		env := req.GetEnv()
		if env[guestEnvLock] != "" && env[guestEnvForce] == "" {
			c.fault.onCleanup(c.ctx, req)
		}
	}
	return c.StreamingClientConn.Send(msg)
}

func (c *syncCleanupCancellationConn) Receive(msg any) error {
	err := c.StreamingClientConn.Receive(msg)
	if _, ok := msg.(*sandrunv1.ReadDevSessionFileResponse); ok && !c.fault.changed && connect.CodeOf(err) == connect.CodeNotFound {
		// The unchanged sync's last read finds no created-file record. The
		// read before it finds no pending updates.
		if c.fault.notFound.Add(1) == 2 {
			c.fault.caller.armed.Store(true)
		}
	}
	return err
}

func TestPOSIXSyncCleanup(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, scenario := range []struct {
		name        string
		archiveDir  bool
		lockDotPath bool
	}{
		{name: "archive removal fails", archiveDir: true},
		{name: "missing and empty paths"},
		{name: "lock removal fails", lockDotPath: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			dir := t.TempDir()
			archive := filepath.Join(dir, "archive.tar")
			lock := filepath.Join(dir, "lock")
			if err := os.Mkdir(lock, 0o755); err != nil {
				t.Fatal(err)
			}
			if scenario.archiveDir {
				if err := os.Mkdir(archive, 0o755); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(archive, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			lockArg := lock
			if scenario.lockDotPath {
				lockArg += "/."
			}
			args, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_LINUX, opCleanup)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(args[0], args[1:]...)
			cmd.Env = []string{
				"PATH=" + os.Getenv("PATH"),
				guestEnvArchive + "=" + archive,
				guestEnvLock + "=" + lockArg,
			}
			for _, key := range []string{guestEnvDeletes, guestEnvReplaceFiles, guestEnvAliasReplace, guestEnvPrunes, guestEnvAliasPrunes} {
				path := filepath.Join(dir, key)
				if scenario.archiveDir {
					if err := os.WriteFile(path, nil, 0o644); err != nil {
						t.Fatal(err)
					}
					cmd.Env = append(cmd.Env, key+"="+path)
				} else if key == guestEnvDeletes {
					cmd.Env = append(cmd.Env, key+"="+path)
				} else if key == guestEnvReplaceFiles {
					cmd.Env = append(cmd.Env, key+"=")
				}
			}
			out, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if scenario.archiveDir || scenario.lockDotPath {
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
					t.Errorf("cleanup should exit 1, got %v: %s", err, out)
				}
			} else if err != nil {
				t.Errorf("cleanup should succeed, got %v: %s", err, out)
			}
			var leftovers []string
			if scenario.archiveDir {
				leftovers = append(leftovers, filepath.Base(archive))
			}
			if scenario.lockDotPath {
				leftovers = append(leftovers, filepath.Base(lock))
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			if !slices.Equal(names, leftovers) {
				t.Errorf("remaining paths = %v, want %v", names, leftovers)
			}
		})
	}
}

func TestSyncCleanupWarnings(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	for _, scenario := range []string{"committed sync", "manifest write fails"} {
		t.Run(scenario, func(t *testing.T) {
			c, srv, org := newTestClient(t, "")
			ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
			dir := newRepo(t, map[string]string{"a.txt": "a"}, nil, "")
			var logs bytes.Buffer
			c.logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
				env := req.GetEnv()
				if env[guestEnvWorkspace] != "" && env[guestEnvLock] == "" && scenario == "manifest write fails" {
					srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
				}
				if archive := env[guestEnvArchive]; archive != "" && env[guestEnvLock] != "" && env[guestEnvForce] == "" && env[guestEnvWorkspace] == "" {
					// rm -f fails on a directory even when the test runs as root.
					if err := os.Remove(archive); err != nil {
						t.Error(err)
						return
					}
					if err := os.Mkdir(archive, 0o755); err != nil {
						t.Error(err)
					}
				}
			}
			res, err := c.Sync(context.Background(), SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir})
			ws := ds.GetWorkspacePath()
			if scenario == "manifest write fails" {
				var connectErr *connect.Error
				if res != nil || !errors.As(err, &connectErr) || connectErr.Code() != connect.CodePermissionDenied || connectErr.Message() != "manifest write denied" {
					t.Fatalf("sync = %+v, %v, want manifest write error", res, err)
				}
				if _, err := os.Stat(ws + manifestSuffix); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("manifest after failed write: %v", err)
				}
				assertCleanupExitLog(t, logs.String(), "sandrun sync clean-up failed")
			} else {
				if err != nil || res == nil || res.Uploaded != 1 {
					t.Fatalf("sync = %+v, %v", res, err)
				}
				const warning = "the guest could not remove the sync archive or release the sync lock; the next sync may need force"
				if !slices.Contains(res.Warnings, warning) {
					t.Errorf("cleanup warning missing from %v", res.Warnings)
				}
				if m := guestManifest(t, ds); m.Version != manifestVersion || len(m.Files) != 1 || m.Files["a.txt"].Size != 1 {
					t.Errorf("committed manifest = %+v", m)
				}
			}
			if got := readGuest(t, ds, "a.txt"); got != "a" {
				t.Errorf("applied file = %q", got)
			}
			if _, err := os.Stat(ws + lockSuffix); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("sync lock should be removed, got %v", err)
			}
		})
	}
}
