// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/validate"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
)

// commandKind identifies the command behind a command ID.
type commandKind int

const (
	cmdCreateSandbox commandKind = iota + 1
	cmdDeleteSandbox
	cmdPauseSandbox
	cmdResumeSandbox
	cmdCreateSnapshot
	cmdExportSnapshot
	cmdImportSnapshot
	cmdCleanUp
	cmdUpdateAgent
	cmdDeleteSnapshot
	cmdWithdrawUpdate
	cmdFenceResume
)

func (k commandKind) String() string {
	return [...]string{"", "create_sandbox", "delete_sandbox", "pause_sandbox", "resume_sandbox", "create_snapshot",
		"export_snapshot", "import_snapshot", "clean_up", "update_agent", "delete_snapshot", "withdraw_agent_update", "fence_resume"}[k]
}

// commandInfo is what the server remembers about a sent command, so that it
// can apply the result without a waiting RPC.
type commandInfo struct {
	kind     commandKind
	deviceID string
	// generation is the generation of the channel that carried the command;
	// when that channel closes, the record starts to expire.
	generation uint64
	orgID      string
	sandboxID  string
	snapshotID string
	// updateOfferID identifies the offer a successful withdrawal can clear.
	updateOfferID string
}

// errDeviceRemoved indicates that the device is removed or missing.
var errDeviceRemoved = errors.New("the device was removed")

// errInitialStateReportFailed closes a channel whose first full state report
// could not be reconciled with the database. Such a channel never becomes
// reconciled, so it is not eligible for placement, yet its heartbeats would
// keep it open until the agent restarts: the agent sends one full report per
// channel. Closing it makes the agent reconnect through its normal backoff
// and report again.
var errInitialStateReportFailed = errors.New("the first state report of the channel could not be applied")

// DefaultWriterDrainTimeout bounds the wait for the channel writer before
// the device state changes after the channel closed. A writer that is still
// blocked in a send after that (the agent does not read) no longer holds
// back the device state. The handler cannot return while the send is
// active: returning would finish the response writer under the blocked
// send, which is a data race and a panic in net/http. The handler instead
// aborts the blocked write (see abortStalledWrite) right after the drain
// timeout, before the device state update, so a delayed update does not
// keep the blocked write. It then waits for the writer to end.
const DefaultWriterDrainTimeout = 5 * time.Second

// streamControlKey is the context key of the response controller of the
// agent channel request.
type streamControlKey struct{}

// WithStreamControl wraps the handler of the agent service so that the
// channel handler can reach the response controller of its HTTP stream. The
// server sets no WriteTimeout, because the channel is a long-lived stream, so
// this controller is the only way to end a transport write that the agent
// does not drain. Connect passes the request context to the RPC handler, so
// the value is visible there.
func WithStreamControl(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rc := http.NewResponseController(w)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), streamControlKey{}, rc)))
	})
}

// abortStalledWrite ends a transport write that blocks because the agent
// does not read its channel. conn.Close only cancels the hub context, which
// a blocked stream.Send does not observe, so without this the handler, the
// writer, the inbound reader and the full outbound queue stay until the
// agent disconnects. A write deadline in the past makes net/http reset the
// HTTP/2 stream (or fail the HTTP/1.1 connection write), and the blocked
// send returns an error. It returns an error when the abort could not be
// requested.
func abortStalledWrite(ctx context.Context) error {
	rc, ok := ctx.Value(streamControlKey{}).(*http.ResponseController)
	if !ok {
		return errors.New("the request has no response controller")
	}
	return rc.SetWriteDeadline(time.Unix(1, 0))
}

// sendCommand sends cmd on conn and remembers its command ID. A repeat
// delete on that channel returns the outstanding delete's command ID.
func (s *Service) sendCommand(ctx context.Context, conn *hub.Conn, info commandInfo, cmd *ownsandv1.AgentCommand) (string, error) {
	return s.sendAgentCommand(ctx, conn, info, cmd, conn.Send)
}

func (s *Service) sendAgentCommand(ctx context.Context, conn *hub.Conn, info commandInfo, cmd *ownsandv1.AgentCommand, send func(context.Context, *ownsandv1.AgentEnvelope) error) (string, error) {
	if cmd.CommandId == "" {
		cmd.CommandId = newID()
	}
	info.deviceID = conn.DeviceID
	info.generation = conn.Generation
	if existingID := s.commands.add(cmd.CommandId, info, conn, s.commandRetentionNow()); existingID != "" {
		return existingID, nil
	}
	if err := send(ctx, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Command{Command: cmd}}); err != nil {
		s.commands.remove(cmd.CommandId)
		return "", err
	}
	s.Logger.InfoContext(ctx, "agent_command_sent", slog.String("device_id", conn.DeviceID), slog.String("command_id", cmd.CommandId),
		slog.String("command", info.kind.String()), slog.String("sandbox_id", info.sandboxID), slog.String("snapshot_id", info.snapshotID))
	return cmd.CommandId, nil
}

// cleanUpSentKey marks a channel whose removed device already got the
// clean-up command.
type cleanUpSentKey struct{}

// cleanUpRemovedDevice sends the clean-up command to a channel of a removed
// device and then closes the channel: the nil envelope makes the writer close
// it after the command. The removal event worker, a heartbeat and a state
// report all call it, whichever observes the removal first, so the agent
// starts its local clean-up without a reconnect. The command goes out at most
// once per channel; a later caller returns without acting because the first
// caller closes the channel.
//
// The configuration is the first message of a channel, so the command waits
// until the handler ended the first configuration send. The wait ends when ctx
// ends, the channel closes or Timing.InitialConfigurationWait passes. The
// bound keeps a stalled first configuration from holding the event worker,
// which handles events one at a time, while the lease is healthy: the
// heartbeat watchdog starts only after that send. The removal event worker calls this while the
// channel handler may still read the device limits, which is the only caller
// that can arrive earlier. When the wait fails, the channel closes with
// errDeviceRemoved (an earlier close cause stays) and no clean-up command
// goes out, so the agent never sees a clean-up command ahead of the
// configuration. The agent then reconnects and learns of the removal from
// Authenticate.
func (s *Service) cleanUpRemovedDevice(ctx context.Context, conn *hub.Conn) {
	waitCtx, cancelWait := context.WithTimeout(ctx, s.initialConfigurationWait())
	err := conn.WaitInitialConfiguration(waitCtx)
	cancelWait()
	if err != nil {
		s.Logger.WarnContext(ctx, "device_removal_cleanup_skipped", slog.String("device_id", conn.DeviceID), slog.Uint64("generation", conn.Generation),
			slog.Duration("wait_limit", s.initialConfigurationWait()), slog.Any("error", err))
		conn.Close(errDeviceRemoved)
		return
	}
	if !conn.ClaimValue(cleanUpSentKey{}) {
		return
	}
	if _, err := s.sendCommand(ctx, conn, commandInfo{kind: cmdCleanUp, orgID: conn.OrganizationID},
		&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_CleanUp{CleanUp: &ownsandv1.CleanUpCommand{}}}); err != nil {
		conn.Close(errDeviceRemoved)
		return
	}
	if err := conn.Send(ctx, nil); err != nil {
		conn.Close(errDeviceRemoved)
	}
}

// deleteSandboxCommand builds the delete command of a sandbox.
func deleteSandboxCommand(orgID string, d pendingDelete) (commandInfo, *ownsandv1.AgentCommand) {
	return commandInfo{kind: cmdDeleteSandbox, orgID: orgID, sandboxID: d.sandboxID},
		&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSandbox{DeleteSandbox: &ownsandv1.DeleteSandboxCommand{SandboxId: d.sandboxID, EndReason: d.reason}}}
}

// deleteSnapshotCommand builds the delete command of a local snapshot copy.
func deleteSnapshotCommand(orgID, snapshotID string) (commandInfo, *ownsandv1.AgentCommand) {
	return commandInfo{kind: cmdDeleteSnapshot, orgID: orgID, snapshotID: snapshotID},
		&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_DeleteSnapshot{DeleteSnapshot: &ownsandv1.DeleteSnapshotCommand{SnapshotId: snapshotID}}}
}

// sendDelete sends a delete command for a sandbox when the device has a
// live channel.
func (s *Service) sendDelete(ctx context.Context, conn *hub.Conn, orgID string, d pendingDelete) {
	info, cmd := deleteSandboxCommand(orgID, d)
	_, err := s.sendCommand(ctx, conn, info, cmd)
	s.logDeleteSendFailure(ctx, conn, err)
}

// sendDeleteSnapshot tells a connected agent to delete its local copy of a
// snapshot whose record was deleted. The agent answers success also when
// it holds no copy and defers the deletion of a copy in use until its
// readers end; a failure (an older agent, a storage error) is only logged,
// and a later state report that lists the copy triggers the command again.
func (s *Service) sendDeleteSnapshot(ctx context.Context, conn *hub.Conn, orgID, snapshotID string) {
	info, cmd := deleteSnapshotCommand(orgID, snapshotID)
	_, err := s.sendCommand(ctx, conn, info, cmd)
	s.logDeleteSendFailure(ctx, conn, err)
}

func (s *Service) logDeleteSendFailure(ctx context.Context, conn *hub.Conn, err error) {
	if err != nil {
		s.Logger.WarnContext(ctx, "agent_command_send_failed", slog.String("device_id", conn.DeviceID), slog.Any("error", err))
	}
}

// admitChannel runs register only while the instance holds the lease and the
// control event baseline of the lease period is established, as one step
// under the ownership lock of the lease. It reports whether register ran.
func (s *Service) admitChannel(register func(*lease.Period)) bool {
	admitted := false
	s.Lease.WhileHeld(func(period *lease.Period) {
		if s.BaselineReady != nil && !s.BaselineReady() {
			return
		}
		register(period)
		admitted = true
	})
	return admitted
}

// Channel serves the agent channel: a Connect bidirectional stream of
// AgentEnvelope messages over HTTP/2 with the `osd_` credential (recorded
// transport decision).
func (h AgentHandler) Channel(ctx context.Context, stream *connect.BidiStream[ownsandv1.ChannelRequest, ownsandv1.ChannelResponse]) error {
	p, err := principal(ctx)
	if err != nil {
		return err
	}
	if h.Hub == nil || h.Lease == nil {
		return errUnavailable("this instance does not accept agent channels now")
	}
	// The ownership check and the hub registration are one step under the
	// lease's ownership lock. The lease loss transition takes the same lock
	// before it closes all channels, so this channel is either in that
	// close or refused here, before the configuration is sent and before
	// the hub changes. RegisterAdmitted waits for the device's fence, which
	// the offline write of a closing channel of the same device holds across
	// database I/O, before it takes the ownership lock. The step under the
	// lock is in-memory only, so the lock never waits for that I/O and is
	// released before any database or stream I/O below.
	//
	// The same step also requires the control event baseline of the lease
	// period (Service.BaselineReady): a channel that observed the device
	// state or limits before the baseline could miss a control event that
	// committed between that observation and the baseline, because the
	// event processor only dispatches events after the baseline. The agent
	// reconnects through its backoff until the baseline exists.
	//
	// Before that step, the database must confirm the lease. The local
	// ownership deadline does not advance while the host is suspended, so it
	// can stay valid after the database lease expired or moved to another
	// instance. The read runs after the fence wait and outside the lease's
	// ownership lock.
	var period *lease.Period
	var confirmErr error
	conn, err := h.Hub.RegisterAdmitted(ctx, p.ID, p.OrganizationID, func(register func()) bool {
		confirmed, err := h.Lease.ConfirmHolder(ctx)
		if err != nil || !confirmed {
			confirmErr = err
			return false
		}
		return h.admitChannel(func(current *lease.Period) {
			period = current
			register()
		})
	})
	if err != nil {
		return h.internal(ctx, "agent channel admission", err)
	}
	if confirmErr != nil {
		return h.internal(ctx, "confirm the instance lease", confirmErr)
	}
	if conn == nil {
		return errUnavailable("this instance does not accept agent channels now")
	}
	log := h.Logger.With(slog.String("device_id", conn.DeviceID), slog.Uint64("generation", conn.Generation))
	log.InfoContext(ctx, "agent_channel_connected")

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for {
			env, ok := conn.ReceiveOutbound()
			if !ok {
				return
			}
			if env == nil {
				conn.Close(errDeviceRemoved)
				return
			}
			if err := stream.Send(&ownsandv1.ChannelResponse{Envelope: env}); err != nil {
				conn.Close(err)
				return
			}
		}
	}()
	inbound := make(chan *ownsandv1.AgentEnvelope)
	go func() {
		for conn.Context().Err() == nil {
			req, err := stream.Receive()
			if err != nil {
				conn.Close(err)
				return
			}
			env := req.GetEnvelope()
			// Signaling answers only wake a waiter. Publish them here so
			// an earlier database write cannot delay their receipt. Keep
			// the handoff for all other envelopes unbuffered and ordered.
			if signaling, ok := env.GetMessage().(*ownsandv1.AgentEnvelope_Signaling); ok && h.DataPath != nil {
				if answer := signaling.Signaling.GetAnswer(); answer != nil {
					h.DataPath.ReceiveSignalingAnswer(conn, answer)
				}
				continue
			}
			select {
			case inbound <- env:
			case <-conn.Done():
				return
			}
		}
	}()

	defer func() {
		conn.Close(hub.ErrChannelClosed)
		// The commands that this channel carried may still be answered on a
		// replacement channel of the device, so their records expire after
		// the grace period instead of being removed. The channel is closed
		// here, so a concurrent sendCommand either stored its record before
		// this call (and is marked) or sees the closed channel (and starts
		// the expiry itself).
		if hook := h.beforeCommandMarkClosed.Load(); hook != nil {
			(*hook)(conn)
		}
		expiring := h.commands.markClosed(conn.DeviceID, conn.Generation, h.commandRetentionNow())
		stalled := false
		select {
		case <-writerDone:
		case <-h.writerDrainExpiry():
			select {
			case <-writerDone:
			default:
				stalled = true
			}
		}
		if stalled {
			// Abort the blocked transport write before the device state
			// changes: markOffline can wait on the device row lock, and a
			// blocked writer must not stay until it returns.
			// The send returns an error once the stream is reset. When the
			// abort is not possible, the wait for the writer below lasts
			// until the transport ends the stream (the agent disconnects).
			log.WarnContext(context.WithoutCancel(ctx), "agent_channel_writer_stalled", slog.String("cause", fmt.Sprint(context.Cause(conn.Context()))))
			if err := abortStalledWrite(ctx); err != nil {
				log.WarnContext(context.WithoutCancel(ctx), "agent_channel_writer_abort_failed", slog.Any("error", err))
			}
		}
		current := h.Hub.Unregister(conn)
		cause := context.Cause(conn.Context())
		log.InfoContext(context.WithoutCancel(ctx), "agent_channel_disconnected", slog.Bool("current", current), slog.String("cause", fmt.Sprint(cause)),
			slog.Int("commands_marked_for_expiry", expiring))
		if current {
			h.markOffline(context.WithoutCancel(ctx), conn.DeviceID, period)
		}
		if stalled {
			// The handler cannot return while the send is active: returning
			// would finish the response writer under the blocked send.
			<-writerDone
			log.InfoContext(context.WithoutCancel(ctx), "agent_channel_writer_ended")
		}
	}()

	err = h.sendConfiguration(conn.Context(), conn)
	// Release a removal that waits for the first configuration send. After a
	// failed send the channel is already closed, so that removal takes the
	// close path and queues no clean-up command.
	conn.SettleInitialConfiguration()
	if err != nil {
		return streamReadLimitError(context.Cause(conn.Context()))
	}
	refreshHeartbeat := startHeartbeatWatchdog(conn, log, h.Timing.HeartbeatTimeout)
	var stateReport stateReportAssembly
	for {
		select {
		case env := <-inbound:
			env, err := stateReport.receive(env, conn.Reconciled())
			if err != nil {
				var epochErr *invalidStateEpochError
				if errors.As(err, &epochErr) {
					// The first page of an initial report cannot be reconciled
					// yet, so the channel closes with the same cause and
					// diagnostics as an unpaged report. The handler still
					// returns the invalid-argument wire error.
					h.warnRejectedStateEpoch(conn.Context(), conn, epochErr.valueBytes)
					conn.Close(errInitialStateReportFailed)
				} else {
					conn.Close(err)
				}
				return err
			}
			if env == nil {
				continue
			}
			if env.GetHeartbeat() != nil && !refreshHeartbeat() {
				<-conn.Done()
				return streamReadLimitError(context.Cause(conn.Context()))
			}
			h.handleEnvelope(conn.Context(), conn, env)
		case <-conn.UpdateEvaluationRequests():
			channelCtx := conn.Context()
			conn.SetValue(initialUpdateEvaluatedKey{}, nil)
			if err := h.evaluateUpdate(channelCtx, conn, updateEvaluationRequired); err != nil && channelCtx.Err() == nil {
				log.WarnContext(channelCtx, "agent_update_evaluation_failed", slog.Any("error", err))
			}
		case <-conn.Done():
			return streamReadLimitError(context.Cause(conn.Context()))
		}
	}
}

var errHeartbeatTimeout = errors.New("no heartbeat for the heartbeat timeout")

// startHeartbeatWatchdog closes conn even while the dispatch loop is blocked
// processing an envelope. The returned function refreshes the deadline only
// if the dispatch loop accepts a heartbeat before it expires.
func startHeartbeatWatchdog(conn *hub.Conn, log *slog.Logger, timeout time.Duration) func() bool {
	var mu sync.Mutex
	deadline := time.Now().Add(timeout)
	timer := time.NewTimer(time.Until(deadline))
	go func() {
		defer timer.Stop()
		for {
			select {
			case <-conn.Done():
				return
			case <-timer.C:
			}
			mu.Lock()
			if remaining := time.Until(deadline); remaining > 0 {
				// A heartbeat moved the deadline after the timer was armed.
				timer.Reset(remaining)
				mu.Unlock()
				continue
			}
			mu.Unlock()
			// Once the deadline passes, refresh cannot extend it.
			conn.Close(errHeartbeatTimeout)
			if context.Cause(conn.Context()) == errHeartbeatTimeout {
				log.InfoContext(conn.Context(), "agent_channel_heartbeat_timeout")
			}
			return
		}
	}()
	return func() bool {
		mu.Lock()
		defer mu.Unlock()
		now := time.Now()
		if !now.Before(deadline) || conn.Context().Err() != nil {
			return false
		}
		deadline = now.Add(timeout)
		return true
	}
}

// streamReadLimitError passes the Connect decoder's message size error
// through to the agent. Other causes retain normal stream closure.
func streamReadLimitError(cause error) error {
	var ce *connect.Error
	if errors.As(cause, &ce) && ce.Code() == connect.CodeResourceExhausted {
		return ce
	}
	return nil
}

// markOffline sets the device offline after its current channel closed.
// Its non-terminal sandboxes then show as UNREACHABLE.
//
// The closing channel was current when Unregister removed it, but a
// replacement channel may have registered, and its state report may have
// committed ONLINE, before this write. The write therefore runs under the
// hub's device fence and only while the device has no registered channel:
// either the replacement registered first and the write is skipped, or the
// replacement registers after the check, and its state report cannot
// commit ONLINE before this transaction commits, because the transaction
// holds the device row lock until then. The replacement's state report
// then sets the device ONLINE after the write.
//
// Lock the device row before taking the hub fence or the shared lease row
// lock. Release and takeover can then proceed while this write waits on the
// device. Once the shared lease row is locked, hold it through commit so a
// successor cannot acquire the lease between the check and the update.
func (s *Service) markOffline(parent context.Context, deviceID string, period *lease.Period) {
	const leaseEnded = "the channel's lease period is no longer current"
	log := s.Logger.With(slog.String("device_id", deviceID))
	ctx, cancel := period.Context(parent)
	defer cancel()
	if ctx.Err() != nil {
		log.InfoContext(parent, "device_offline_skipped", slog.String("reason", leaseEnded))
		return
	}
	var offline bool
	var skipReason string
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT 1 FROM devices WHERE device_id = $1 FOR UPDATE", deviceID); err != nil {
			return err
		}
		var writeErr error
		if !s.Hub.IfNoChannel(deviceID, func() {
			expiry, err := period.LockRow(ctx, tx)
			if err != nil {
				writeErr = err
				return
			}
			if expiry.IsZero() {
				skipReason = leaseEnded
				return
			}
			// Evaluate expiry after both row locks, with the database
			// clock at the update instead of the transaction start time.
			var held bool
			writeErr = tx.QueryRow(ctx, `WITH validity AS MATERIALIZED (SELECT clock_timestamp() < $4::timestamptz AS held),
				updated AS (
					UPDATE devices SET state = $2 WHERE device_id = $1 AND state = $3 AND (SELECT held FROM validity)
					RETURNING 1
				)
				SELECT held, EXISTS (SELECT 1 FROM updated) FROM validity`,
				deviceID, int16(ownsandv1.DeviceState_DEVICE_STATE_OFFLINE), int16(ownsandv1.DeviceState_DEVICE_STATE_ONLINE), expiry).Scan(&held, &offline)
			if writeErr == nil && !held {
				skipReason = leaseEnded
			}
		}) {
			skipReason = "a newer agent channel is registered"
		}
		return writeErr
	})
	if err != nil && errors.Is(err, ctx.Err()) {
		err = nil
		skipReason = leaseEnded
	}
	switch {
	case err != nil:
		log.WarnContext(parent, "device_offline_update_failed", slog.Any("error", err))
	case skipReason != "":
		log.InfoContext(parent, "device_offline_skipped", slog.String("reason", skipReason))
	case offline:
		log.InfoContext(parent, "device_offline")
	}
}

// deviceLimits loads the limits of a device.
func (s *Service) deviceLimits(ctx context.Context, deviceID string) (*ownsandv1.DeviceLimits, error) {
	var l ownsandv1.DeviceLimits
	err := s.DB.Pool.QueryRow(ctx, "SELECT limit_vcpu_count, limit_memory_mib, limit_disk_gib, vcpu_overcommit_percent FROM devices WHERE device_id = $1", deviceID).
		Scan(&l.VcpuCount, &l.MemoryMib, &l.DiskGib, &l.VcpuOvercommitPercent)
	return &l, err
}

// configSentKey is the channel value that holds the device limits of the
// configuration message that was queued last on the channel. It is only read
// and written while the configuration lock is held.
type configSentKey struct{}

// sendConfiguration sends the STUN URLs and the device limits. The channel
// handler and the control event processor both call it for one channel; the
// per-channel configuration lock makes the read of the limits and the queueing
// of the message one step, so the message that is queued last always carries
// the newest committed limits.
func (s *Service) sendConfiguration(ctx context.Context, conn *hub.Conn) error {
	unlock, err := conn.LockConfig(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return s.sendConfigurationLocked(ctx, conn)
}

// ensureConfigurationCurrent queues a configuration message on the channel
// unless the message that was queued last already carries limits. A create
// command carries the limits that placement read. The agent checks a create
// against the stricter of those limits and its last configuration, and it
// cannot tell a limit increase that has not arrived yet from a stale command.
// The channel keeps its order, so a configuration queued before the command is
// applied before the agent starts the create. Without this step, a create that
// is placed right after an increase can reach the agent before the control
// event processor sends the new limits, and the agent rejects it with a
// terminal error.
func (s *Service) ensureConfigurationCurrent(ctx context.Context, conn *hub.Conn, limits *ownsandv1.DeviceLimits) error {
	unlock, err := conn.LockConfig(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if sent, _ := conn.Value(configSentKey{}).(*ownsandv1.DeviceLimits); sent != nil && proto.Equal(sent, limits) {
		return nil
	}
	return s.sendConfigurationLocked(ctx, conn)
}

// sendConfigurationLocked reads the device limits and queues the
// configuration message. The caller holds the configuration lock of conn.
func (s *Service) sendConfigurationLocked(ctx context.Context, conn *hub.Conn) error {
	limits, err := s.deviceLimits(ctx, conn.DeviceID)
	if hook := s.afterConfigLimitsRead.Load(); hook != nil && err == nil {
		(*hook)(conn.DeviceID)
	}
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		s.Logger.WarnContext(ctx, "device_limits_load_failed", slog.String("device_id", conn.DeviceID), slog.Any("error", err))
		conn.Close(err)
		return err
	}
	if err := conn.Send(ctx, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Configuration{Configuration: &ownsandv1.AgentConfiguration{
		StunUrls: s.STUNURLs, Limits: limits,
		StateReportPaging: &ownsandv1.StateReportPaging{
			MaxPageBytes: MaxRequestBytes, MaxPages: maxStateReportPages, MaxSnapshots: maxStateReportSnapshots,
		},
	}}}); err != nil {
		return err
	}
	conn.SetValue(configSentKey{}, limits)
	return nil
}

// handleEnvelope dispatches one envelope from the agent.
func (s *Service) handleEnvelope(ctx context.Context, conn *hub.Conn, env *ownsandv1.AgentEnvelope) {
	log := s.Logger.With(slog.String("device_id", conn.DeviceID))
	var err error
	switch m := env.GetMessage().(type) {
	case *ownsandv1.AgentEnvelope_Heartbeat:
		err = s.handleHeartbeat(ctx, conn, m.Heartbeat)
	case *ownsandv1.AgentEnvelope_CapabilityReport:
		err = s.handleCapabilityReport(ctx, conn, m.CapabilityReport)
	case *ownsandv1.AgentEnvelope_StateReport:
		err = s.handleStateReport(ctx, conn, m.StateReport)
	case *ownsandv1.AgentEnvelope_SandboxUpdate:
		err = s.handleSandboxUpdate(ctx, conn, m.SandboxUpdate.GetSandbox())
	case *ownsandv1.AgentEnvelope_CommandResult:
		s.handleCommandResult(ctx, conn, m.CommandResult)
	case *ownsandv1.AgentEnvelope_SignedUrlRequest:
		err = s.handleSignedURLRequest(ctx, conn, m.SignedUrlRequest)
	default:
		if s.DataPath != nil && s.DataPath.HandleEnvelope(ctx, conn, env) {
			return
		}
		log.InfoContext(ctx, "agent_envelope_ignored", slog.String("type", fmt.Sprintf("%T", env.GetMessage())))
	}
	if err != nil && ctx.Err() == nil {
		log.WarnContext(ctx, "agent_envelope_failed", slog.String("type", fmt.Sprintf("%T", env.GetMessage())), slog.Any("error", err))
	}
}

type agentReportRejectReason string

const (
	agentReportRejectReasonTooLong       agentReportRejectReason = "too_long"
	agentReportRejectReasonNUL           agentReportRejectReason = "nul"
	agentReportRejectReasonUndefinedEnum agentReportRejectReason = "undefined_enum"
)

func validAgentEnum(value int32, names map[int32]string) bool {
	return value != 0 && names[value] != ""
}

func checkAgentVersion(field, version string) (agentReportRejectReason, error) {
	if len(version) > maxVersionLength {
		// Keep the error message that Enroll returns for a long version.
		return agentReportRejectReasonTooLong, &validate.Error{Field: field, Rule: "is required"}
	}
	if err := validate.NoNUL(field, version); err != nil {
		return agentReportRejectReasonNUL, err
	}
	return "", nil
}

func (s *Service) warnAgentReportField(ctx context.Context, conn *hub.Conn, field string, reason agentReportRejectReason) {
	s.Logger.WarnContext(ctx, "agent_report_field_rejected", slog.String("device_id", conn.DeviceID),
		slog.String("field", field), slog.String("reason", string(reason)))
}

// Placement readings are private to this authenticated channel generation.
// Later capability probes run concurrently with heartbeats, so only the
// initial report seeds the reading. Heartbeats are ordered on the stream.
type placementKey struct{}
type placementReading struct {
	at     time.Time
	load   *ownsandv1.HostLoad
	paused bool
}

func (s *Service) handleHeartbeat(ctx context.Context, conn *hub.Conn, hb *ownsandv1.Heartbeat) error {
	if err := conn.Send(ctx, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_HeartbeatAck{HeartbeatAck: &ownsandv1.HeartbeatAck{Sequence: hb.GetSequence()}}}); err != nil {
		return err
	}
	now := s.now()
	conn.SetValue(placementKey{}, placementReading{now, hb.GetHostLoad(), hb.GetNewWorkPaused()})
	var updateState *int16
	if validAgentEnum(int32(hb.GetUpdateState()), ownsandv1.AgentUpdateState_name) {
		state := int16(hb.GetUpdateState())
		updateState = &state
	} else {
		s.warnAgentReportField(ctx, conn, "update_state", agentReportRejectReasonUndefinedEnum)
	}
	var updateTarget *string
	target := hb.GetUpdateTargetVersion()
	if reason, err := checkAgentVersion("update_target_version", target); err != nil {
		s.warnAgentReportField(ctx, conn, "update_target_version", reason)
	} else {
		updateTarget = &target
	}

	// A rejected state leaves the pending-idle time alone. The first valid
	// PENDING_IDLE report starts it, and any other valid state clears it.
	var state int16
	err := s.DB.Pool.QueryRow(ctx, `UPDATE devices SET last_seen_time = $2,
		update_state = COALESCE($3::smallint, update_state), update_target_version = COALESCE($4::text, update_target_version),
		pending_idle_since = CASE WHEN $3::smallint IS NULL THEN pending_idle_since
			WHEN $3::smallint = 2 THEN COALESCE(pending_idle_since, $2) ELSE NULL END
		WHERE device_id = $1 RETURNING state`,
		conn.DeviceID, now, updateState, updateTarget).Scan(&state)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && ownsandv1.DeviceState(state) == ownsandv1.DeviceState_DEVICE_STATE_REMOVED) {
		s.cleanUpRemovedDevice(ctx, conn)
		return nil
	}
	if err != nil {
		return err
	}
	if conn.Reconciled() {
		if conn.Value(releaseKey{}) == nil && updateState != nil && mayQueueUpdate(ownsandv1.AgentUpdateState(*updateState)) {
			return s.evaluateUpdate(ctx, conn, updateEvaluationPendingHeartbeat)
		}
		if conn.Value(initialUpdateEvaluatedKey{}) == nil {
			return s.evaluateUpdate(ctx, conn, updateEvaluationHeartbeat)
		}
	}
	return nil
}

func (s *Service) handleCapabilityReport(ctx context.Context, conn *hub.Conn, r *ownsandv1.CapabilityReport) error {
	caps, err := proto.Marshal(r.GetCapabilities())
	if err != nil {
		return err
	}
	hostOS := r.GetHostOs()
	if hostOS != ownsandv1.HostOs_HOST_OS_UNSPECIFIED && !validAgentEnum(int32(hostOS), ownsandv1.HostOs_name) {
		s.warnAgentReportField(ctx, conn, "host_os", agentReportRejectReasonUndefinedEnum)
		hostOS = ownsandv1.HostOs_HOST_OS_UNSPECIFIED
	}
	arch := r.GetArch()
	if arch != ownsandv1.Arch_ARCH_UNSPECIFIED && !validAgentEnum(int32(arch), ownsandv1.Arch_name) {
		s.warnAgentReportField(ctx, conn, "arch", agentReportRejectReasonUndefinedEnum)
		arch = ownsandv1.Arch_ARCH_UNSPECIFIED
	}
	version := r.GetAgentVersion()
	if reason, err := checkAgentVersion("agent_version", version); err != nil {
		s.warnAgentReportField(ctx, conn, "agent_version", reason)
		version = ""
	}
	if _, err := s.DB.Pool.Exec(ctx, `UPDATE devices SET capabilities = $2,
		host_os = CASE WHEN $3 > 0 THEN $3 ELSE host_os END, arch = CASE WHEN $4 > 0 THEN $4 ELSE arch END,
		agent_version = CASE WHEN $5 <> '' THEN $5 ELSE agent_version END WHERE device_id = $1`,
		conn.DeviceID, caps, int16(hostOS), int16(arch), version); err != nil {
		return err
	}
	if conn.Value(placementKey{}) == nil {
		conn.SetValue(placementKey{}, placementReading{s.now(), r.GetHostLoad(), r.GetNewWorkPaused()})
	}
	conn.SetValue(resumeFenceSupportKey{}, r.GetResumeFenceSupported())
	conn.SetValue(pauseFenceSupportKey{}, r.GetPauseFenceSupported())
	return s.evaluateUpdate(ctx, conn, updateEvaluationRequired)
}

// warnRejectedStateEpoch logs the rejection of an invalid state_epoch of a
// full or first-page state report. It records the field and the value length
// and never the value.
func (s *Service) warnRejectedStateEpoch(ctx context.Context, conn *hub.Conn, valueBytes int) {
	s.Logger.WarnContext(ctx, "agent_state_report_rejected", slog.String("device_id", conn.DeviceID),
		slog.String("channel_id", conn.ID), slog.String("field", "state_epoch"), slog.Int("value_bytes", valueBytes))
}

func (s *Service) handleStateReport(ctx context.Context, conn *hub.Conn, r *ownsandv1.StateReport) error {
	epoch := r.GetStateEpoch()
	if !uuidv7.Valid(epoch) {
		s.warnRejectedStateEpoch(ctx, conn, len(epoch))
		if !conn.Reconciled() {
			conn.Close(errInitialStateReportFailed)
		}
		return nil
	}
	initial := !conn.Reconciled()
	if initial && s.control != nil {
		s.control.beginInitialReport(conn)
	}
	res, err := s.reconcileStateReport(ctx, conn.DeviceID, conn.ID, r)
	if err != nil {
		if initial && ctx.Err() == nil {
			// No acknowledgement is sent and the channel stays not
			// reconciled. Close it so that the agent connects again and
			// sends a new full report once the database recovers. A failed
			// report on an already reconciled channel keeps the channel,
			// which is eligible and keeps its earlier state.
			s.Logger.WarnContext(ctx, "agent_state_report_failed", slog.String("device_id", conn.DeviceID),
				slog.String("channel_id", conn.ID), slog.Int("sandboxes", len(r.GetSandboxes())), slog.Any("error", err))
			conn.Close(errInitialStateReportFailed)
			return nil
		}
		return err
	}
	if res.removed {
		// The device was removed before the report took the device lock, so
		// nothing was applied. Like a heartbeat of a removed device, send the
		// clean-up command, close the channel and send no acknowledgement. An
		// agent that is offline gets the removal notice at its next
		// Authenticate.
		s.Logger.InfoContext(ctx, "agent_state_report_device_removed", slog.String("device_id", conn.DeviceID),
			slog.Int("sandboxes", len(r.GetSandboxes())), slog.Bool("removed", true))
		s.cleanUpRemovedDevice(ctx, conn)
		return nil
	}
	if initial {
		if hook := s.afterInitialReportCommit.Load(); hook != nil {
			(*hook)(conn)
		}
	}
	ack := &ownsandv1.StateReportAck{ReportSequence: r.GetReportSequence()}
	for _, e := range r.GetSandboxes() {
		ack.Sandboxes = append(ack.Sandboxes, sandboxUpdateAck(e))
	}
	if err := conn.Send(ctx, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_StateAck{StateAck: &ownsandv1.StateAck{
		Ack: &ownsandv1.StateAck_StateReport{StateReport: ack},
	}}}); err != nil {
		return err
	}
	if initial {
		if s.control == nil {
			conn.SetReconciled()
		} else {
			s.control.finishInitialReport(conn, res)
		}
	}
	s.Logger.InfoContext(ctx, "agent_state_report", slog.String("device_id", conn.DeviceID), slog.Int("sandboxes", len(r.GetSandboxes())),
		slog.Int("snapshots", len(r.GetSnapshots())), slog.Int("changed", len(res.changed)), slog.Int("deletes", len(res.deletes)),
		slog.Int("recovered_copies", res.recoveredCopies))
	for _, id := range res.changed {
		s.watch.fire(id)
	}
	for _, d := range res.deletes {
		s.sendDelete(ctx, conn, conn.OrganizationID, d)
	}
	for _, f := range res.resumeFences {
		s.sendResumeFence(ctx, conn, f)
	}
	for _, id := range res.snapshotDeletes {
		s.sendDeleteSnapshot(ctx, conn, conn.OrganizationID, id)
	}
	return s.evaluateUpdate(ctx, conn, updateEvaluationRequired)
}

// sandboxUpdateAck acknowledges e with the lowercase sandbox ID that the
// server sends, also when the agent used uppercase hex. The revision stays as
// the agent sent it, because the agent compares it with its own.
func sandboxUpdateAck(e *ownsandv1.SandboxStateEntry) *ownsandv1.SandboxUpdateAck {
	return &ownsandv1.SandboxUpdateAck{SandboxId: canonicalUUID(e.GetSandboxId()), Revision: e.GetRevision()}
}

func (s *Service) handleSandboxUpdate(ctx context.Context, conn *hub.Conn, e *ownsandv1.SandboxStateEntry) error {
	res, err := s.applySandboxUpdate(ctx, conn.DeviceID, e, sandboxEntryFromIncrementalUpdate)
	if err != nil {
		return err
	}
	if res.applied {
		// Watchers are keyed by the lowercase canonical ID, so an agent's
		// uppercase spelling must not skip them.
		s.watch.fire(canonicalUUID(e.GetSandboxId()))
	}
	// The server acknowledges every update, also a stale retry that it did
	// not apply, so the agent stops resending it.
	if err := conn.Send(ctx, &ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_StateAck{StateAck: &ownsandv1.StateAck{
		Ack: &ownsandv1.StateAck_SandboxUpdate{SandboxUpdate: sandboxUpdateAck(e)},
	}}}); err != nil {
		return err
	}
	if res.delete != nil {
		s.sendDelete(ctx, conn, conn.OrganizationID, *res.delete)
	}
	return nil
}
