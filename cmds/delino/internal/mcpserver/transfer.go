// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"fmt"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/cmds/delino/internal/syncpath"
	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/uuidv7"
)

const transferHistoryLimit = 64

// transferDrainTimeout bounds how long Run waits for canceled transfer
// workers at shutdown. A canceled sync or download releases its guest sync
// lock and removes its staging directory with a few cleanup RPCs on a
// context that outlives the cancellation, so the workers need a short grace
// period before the process exits. A worker that cannot finish (for example,
// the cleanup RPC hangs) never delays the exit beyond this bound.
const transferDrainTimeout = 10 * time.Second

// drainTransfers cancels the transfers, rejects new ones and waits up to the
// drain timeout for the running workers to return.
func (s *Server) drainTransfers() {
	s.cancel()
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()

	drained := make(chan struct{})
	go func() {
		s.transferWorkers.Wait()
		close(drained)
	}()
	timer := time.NewTimer(s.cfg.drainTimeout)
	defer timer.Stop()
	select {
	case <-drained:
	case <-timer.C:
		s.cfg.Logger.Warn("delino sandrun mcp transfers did not stop before the shutdown drain ended", "drain_timeout", s.cfg.drainTimeout.String())
	}
}

type syncArgs struct {
	SessionID   string `json:"session_id" jsonschema:"the dev session ID"`
	LocalPath   string `json:"local_path,omitempty" jsonschema:"local directory in a Git working tree; default: the server's working directory"`
	Force       bool   `json:"force,omitempty" jsonschema:"remove the sync lock that a stopped sync left behind"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for the end, 0 to 50, default 50"`
}

type downloadArgs struct {
	SessionID   string `json:"session_id" jsonschema:"the dev session ID"`
	GuestPath   string `json:"guest_path" jsonschema:"guest file or directory: absolute, or relative to the workspace path"`
	LocalPath   string `json:"local_path" jsonschema:"local destination; relative paths start at the server's working directory"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for the end, 0 to 50, default 50"`
}

type transferStatusArgs struct {
	TransferID  string `json:"transfer_id" jsonschema:"the transfer_id of a sync or download result"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for the end, 0 to 50, default 50"`
}

// Progress is the progress of a running transfer.
type Progress struct {
	Phase      string `json:"phase"`
	BytesDone  int64  `json:"bytes_done"`
	BytesTotal int64  `json:"bytes_total,omitempty"`
}

type transferResult struct {
	TransferID string                  `json:"transfer_id"`
	Kind       string                  `json:"kind"`
	Running    bool                    `json:"running"`
	Progress   *Progress               `json:"progress,omitempty"`
	Sync       *sandrun.SyncResult     `json:"sync,omitempty"`
	Download   *sandrun.DownloadResult `json:"download,omitempty"`
}

// transfer is one sync or download that runs in the server process.
type transfer struct {
	id            string
	kind          string
	syncSessionID string
	done          chan struct{}
	mu            sync.Mutex
	progress      sandrun.TransferProgress
	sync          *sandrun.SyncResult
	download      *sandrun.DownloadResult
	err           error
	// doneAt is when the transfer ended. finishTransfer sets it under mu
	// before it closes done, so a waiter that sees done closed reads the
	// time the result became ready, not the time the waiter woke.
	doneAt time.Time
}

func (t *transfer) onProgress(p sandrun.TransferProgress) {
	t.mu.Lock()
	t.progress = p
	t.mu.Unlock()
}

// checkTransferAdmission reports whether a transfer can start. The caller holds s.mu.
func (s *Server) checkTransferAdmission(syncSessionID string) error {
	if s.closed || s.ctx.Err() != nil {
		// Shutdown cancels the context before it closes admission.
		return context.Canceled
	}
	if activeID := s.activeSyncs[syncSessionID]; activeID != "" {
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Errorf("this MCP server is already syncing this dev session. Use transfer_status with transfer_id %s", activeID))
	}
	return nil
}

func (s *Server) startTransfer(kind, syncSessionID string, run func(ctx context.Context, t *transfer)) (*transfer, error) {
	id, err := uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	t := &transfer{id: id, kind: kind, syncSessionID: syncSessionID, done: make(chan struct{})}
	s.mu.Lock()
	if err := s.checkTransferAdmission(syncSessionID); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if syncSessionID != "" {
		s.activeSyncs[syncSessionID] = id
	}
	s.transfers[id] = t
	s.transferWorkers.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.transferWorkers.Done()
		defer s.finishTransfer(t)
		// The transfer runs on the server context, not the tool call, so
		// it continues after the call returns.
		run(s.ctx, t)
	}()
	return t, nil
}

// finishTransfer records the outcome and signals waiters under the same
// lock as registry lookups. A waiter that already has t can still use it.
func (s *Server) finishTransfer(t *transfer) {
	s.mu.Lock()
	defer s.mu.Unlock()

	delete(s.activeSyncs, t.syncSessionID)
	if oldest := s.completeIDs[s.nextCompleteSlot]; oldest != "" {
		delete(s.transfers, oldest)
	}
	s.completeIDs[s.nextCompleteSlot] = t.id
	s.nextCompleteSlot = (s.nextCompleteSlot + 1) % transferHistoryLimit
	t.mu.Lock()
	t.doneAt = time.Now()
	t.mu.Unlock()
	close(t.done)
}

// awaitTransfer waits up to wait and returns the result or the progress with
// the time at which that outcome was ready: the end of the transfer for a
// result, and the end of the wait for a progress snapshot. The time can be
// earlier than the time at which the caller of awaitTransfer resumes, for
// example when the scheduler runs the waiter late.
func (s *Server) awaitTransfer(ctx context.Context, t *transfer, wait time.Duration) (transferResult, time.Time, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	// ready is the time of the event that ended the wait. A wake that the
	// poll cannot date (the caller or the server ended) uses the time of the
	// wake itself.
	var ready time.Time
	select {
	case <-t.done:
	case ready = <-timer.C:
	case <-ctx.Done():
	case <-s.ctx.Done():
	}
	if s.cfg.afterTransferWait != nil {
		s.cfg.afterTransferWait()
	}
	if err := s.ctx.Err(); err != nil {
		return transferResult{}, time.Time{}, toolError(err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	r := transferResult{TransferID: t.id, Kind: t.kind}
	select {
	case <-t.done:
		// The outcome is ready when the transfer ended, even if the waiter
		// picked another wake-up first or resumed later.
		if t.err != nil {
			return r, t.doneAt, toolError(t.err)
		}
		r.Sync, r.Download = t.sync, t.download
		return r, t.doneAt, nil
	default:
		if ready.IsZero() {
			ready = time.Now()
		}
		r.Running = true
		r.Progress = &Progress{Phase: t.progress.Phase.String(), BytesDone: t.progress.BytesDone, BytesTotal: t.progress.BytesTotal}
		if t.progress.Phase == 0 {
			r.Progress.Phase = sandrun.TransferPreparing.String()
		}
	}
	return r, ready, nil
}

// startedTransferResult returns the result of sync or download after it
// started a transfer. The handler handed off the tool deadline, so
// withToolDeadline returns this result unchanged: a caller that canceled or
// whose deadline passed gets that error here. The tool deadline and the end of
// the wait still return the result to an active caller. The transfer continues
// in both cases. Server shutdown keeps precedence: awaitTransfer already
// reported it.
func (s *Server) startedTransferResult(ctx context.Context, r transferResult, err error) (*mcp.CallToolResult, transferResult, error) {
	if callerErr := toolCallerEnded(ctx, time.Now()); callerErr != nil && s.ctx.Err() == nil {
		return nil, transferResult{}, toolError(callerErr)
	}
	return nil, r, err
}

func (s *Server) sync(ctx context.Context, _ *mcp.CallToolRequest, in syncArgs) (*mcp.CallToolResult, transferResult, error) {
	wait, err := s.waitDuration(in.WaitSeconds)
	if err != nil {
		return nil, transferResult{}, err
	}
	// The API accepts UUIDs in either case and validates malformed IDs.
	var syncSessionID string
	if sessionID, err := uuidv7.Parse(in.SessionID); err == nil {
		syncSessionID = sessionID.String()
	}
	// Like transfer_status for a known ID, this lookup uses the local registry
	// even when credentials are unavailable. startTransfer checks again under
	// the same lock because another sync can start during client setup.
	s.mu.Lock()
	err = s.checkTransferAdmission(syncSessionID)
	s.mu.Unlock()
	if err != nil {
		return nil, transferResult{}, toolError(err)
	}
	c, err := s.client(ctx)
	if err != nil {
		return nil, transferResult{}, err
	}
	handOffToolDeadline(ctx)
	if err := ctx.Err(); err != nil {
		return nil, transferResult{}, toolError(err)
	}
	wait = remainingWait(ctx, wait)
	dir := syncpath.FromWorkDir(s.cfg.WorkDir, in.LocalPath)
	t, err := s.startTransfer("sync", syncSessionID, func(tctx context.Context, t *transfer) {
		res, err := c.Sync(tctx, sandrun.SyncParams{OrganizationID: s.cfg.OrganizationID, DevSessionID: in.SessionID, LocalDir: dir, Force: in.Force, Progress: t.onProgress})
		t.mu.Lock()
		t.sync, t.err = res, err
		t.mu.Unlock()
		s.cfg.Logger.Info("delino sandrun mcp sync ended", "transfer_id", t.id, "dev_session_id", in.SessionID, "code", codeText(err))
	})
	if err != nil {
		return nil, transferResult{}, toolError(err)
	}
	r, _, err := s.awaitTransfer(ctx, t, wait)
	return s.startedTransferResult(ctx, r, err)
}

func (s *Server) download(ctx context.Context, _ *mcp.CallToolRequest, in downloadArgs) (*mcp.CallToolResult, transferResult, error) {
	wait, err := s.waitDuration(in.WaitSeconds)
	if err != nil {
		return nil, transferResult{}, err
	}
	if in.GuestPath == "" || in.LocalPath == "" {
		return nil, transferResult{}, invalid("guest_path and local_path are required")
	}
	c, err := s.client(ctx)
	if err != nil {
		return nil, transferResult{}, err
	}
	handOffToolDeadline(ctx)
	if err := ctx.Err(); err != nil {
		return nil, transferResult{}, toolError(err)
	}
	wait = remainingWait(ctx, wait)
	local := syncpath.FromWorkDir(s.cfg.WorkDir, in.LocalPath)
	t, err := s.startTransfer("download", "", func(tctx context.Context, t *transfer) {
		res, err := c.Download(tctx, sandrun.DownloadParams{OrganizationID: s.cfg.OrganizationID, DevSessionID: in.SessionID, GuestPath: in.GuestPath, LocalPath: local, Progress: t.onProgress})
		t.mu.Lock()
		t.download, t.err = res, err
		t.mu.Unlock()
		s.cfg.Logger.Info("delino sandrun mcp download ended", "transfer_id", t.id, "dev_session_id", in.SessionID, "code", codeText(err))
	})
	if err != nil {
		return nil, transferResult{}, toolError(err)
	}
	r, _, err := s.awaitTransfer(ctx, t, wait)
	return s.startedTransferResult(ctx, r, err)
}

func (s *Server) transferStatus(ctx context.Context, _ *mcp.CallToolRequest, in transferStatusArgs) (*mcp.CallToolResult, transferResult, error) {
	wait, err := s.waitDuration(in.WaitSeconds)
	if err != nil {
		return nil, transferResult{}, err
	}
	s.mu.Lock()
	t := s.transfers[in.TransferID]
	s.mu.Unlock()
	if t == nil {
		// wait_seconds controls polling. The local credential check uses the tool cap.
		return withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.missingTransferStatus))(ctx, nil, noArgs{})
	}
	// A caller that ended before the poll started gets its error whatever the
	// transfer outcome is, so a result from before the deadline cannot hide
	// that the caller has gone. Server shutdown keeps precedence:
	// awaitTransfer reports it.
	if callerErr := callerEnded(ctx, time.Now()); callerErr != nil && s.ctx.Err() == nil {
		return nil, transferResult{}, toolError(callerErr)
	}
	r, ready, err := s.awaitTransfer(ctx, t, wait)
	// awaitTransfer also wakes when the caller ends. Unlike sync and download,
	// whose tool deadline hands the started transfer back as a snapshot, a
	// status poll has no transfer to hand off: report the caller's end, even
	// over a failed transfer's stored error. callerEnded compares the caller
	// deadline with the time the outcome was ready, not with the time this
	// poll resumed: an outcome that is ready at or after the deadline is late
	// even while the context does not report it yet, and an outcome that was
	// ready before it stays timely when the poll resumes later. The transfer
	// stays pollable with a fresh context. Server shutdown keeps precedence:
	// awaitTransfer already reported it.
	if callerErr := callerEnded(ctx, ready); callerErr != nil && s.ctx.Err() == nil {
		return nil, transferResult{}, toolError(callerErr)
	}
	return nil, r, err
}

func (s *Server) missingTransferStatus(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, transferResult, error) {
	if _, err := s.client(ctx); err != nil {
		return nil, transferResult{}, err
	}
	return nil, transferResult{}, toolError(connect.NewError(connect.CodeNotFound, fmt.Errorf("no transfer with this transfer_id is available in this server process. The process keeps only the %d most recent sync or download outcomes, including failures", transferHistoryLimit)))
}

func codeText(err error) string {
	if err == nil {
		return "ok"
	}
	return connect.CodeOf(err).String()
}
