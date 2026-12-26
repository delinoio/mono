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
	"github.com/delinoio/mono/internal/semver"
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
// ends or the channel closes. The removal event worker calls this while the
// channel handler may still read the device limits, which is the only caller
// that can arrive earlier. When the wait fails, the channel closes with
// errDeviceRemoved (an earlier close cause stays) and no clean-up command
// goes out, so the agent never sees a clean-up command ahead of the
// configuration. The agent then reconnects and learns of the removal from
// Authenticate.
func (s *Service) cleanUpRemovedDevice(ctx context.Context, conn *hub.Conn) {
	if err := conn.WaitInitialConfiguration(ctx); err != nil {
		s.Logger.WarnContext(ctx, "device_removal_cleanup_skipped", slog.String("device_id", conn.DeviceID), slog.Uint64("generation", conn.Generation), slog.Any("error", err))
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

// handleCommandResult applies the effect of a command result and hands it
// to a waiting RPC.
func (s *Service) handleCommandResult(ctx context.Context, conn *hub.Conn, res *ownsandv1.AgentCommandResult) {
	info, outcome := s.commands.take(res.GetCommandId(), conn.DeviceID, s.commandRetentionNow(), s.commandGrace())
	log := s.Logger.With(slog.String("device_id", conn.DeviceID), slog.String("command_id", res.GetCommandId()), slog.String("channel_id", conn.ID))
	if outcome == takeWrongDevice {
		// The record stays for the device that the command was sent to.
		log.WarnContext(ctx, "agent_command_result_wrong_device")
		return
	}
	if info.kind == cmdImportSnapshot && res.GetError() == nil && res.GetImportSnapshot() == nil {
		// Only the import result variant confirms the import; an empty one is
		// enough. Handle any other result without an error as a failed import,
		// so that no copy is recorded and the waiting create fails.
		log.WarnContext(ctx, "snapshot_import_result_invalid", slog.String("snapshot_id", info.snapshotID))
		res = &ownsandv1.AgentCommandResult{CommandId: res.GetCommandId(), Error: &ownsandv1.ErrorDetail{
			Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "the import command returned no import result",
		}}
	}
	if info.kind == cmdImportSnapshot {
		// The import result is terminal, so the import ends when the server
		// accepts it: a download URL request that arrives while the result is
		// applied or delivered must no longer be signed. Retention still
		// treats a successful import as pending until its copy is recorded.
		if res.GetError() == nil {
			defer s.imports.holdRegistration(info.snapshotID)()
		}
		s.imports.end(conn, info.snapshotID, res.GetCommandId())
	}
	handled, err := s.settleSandboxCommand(ctx, conn, res, info, outcome)
	if outcome == takeUnknown {
		switch {
		case err != nil:
			log.WarnContext(ctx, "pending_sandbox_command_result_apply_failed", slog.Any("error", err))
		case handled:
			log.InfoContext(ctx, "pending_sandbox_command_result_received")
		default:
			log.InfoContext(ctx, "agent_command_result_unknown")
		}
		return
	}
	code := "ok"
	if res.GetError() != nil {
		code = res.GetError().GetCode().String()
	}
	log.InfoContext(ctx, "agent_command_result", slog.String("command", info.kind.String()), slog.String("result", code),
		slog.String("sandbox_id", info.sandboxID), slog.String("snapshot_id", info.snapshotID))
	switch info.kind {
	case cmdCreateSandbox:
		if res.GetError().GetCode() == ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
			// A competing end owns teardown. Apply its state through the
			// sandbox updates or the next state report.
			break
		}
		if res.GetError() != nil {
			// A transient database error is retried inside
			// Timing.CreateFailTimeout; a failure that remains closes this
			// channel while it is current, so the replacement channel's
			// state report settles the CREATING sandbox.
			var attempts int
			var channelClosed bool
			attempts, channelClosed, err = s.failUnsentCreate(ctx, conn, "create_fail_transition_retry",
				[]any{slog.String("sandbox_id", info.sandboxID), slog.String("channel_id", conn.ID)},
				func(dbCtx context.Context) error { return s.failCreateRejected(dbCtx, info.sandboxID) })
			if err != nil {
				log.ErrorContext(ctx, "create_fail_transition_failed", slog.String("sandbox_id", info.sandboxID), slog.String("reason", "agent_rejected"),
					slog.Int("attempts", attempts), slog.Bool("channel_closed", channelClosed), slog.Any("error", err))
			}
			s.watch.fire(info.sandboxID)
		} else if e := res.GetCreateSandbox().GetSandbox(); e != nil {
			err = s.applyResultEntry(ctx, conn, e)
		}
	case cmdDeleteSandbox, cmdPauseSandbox, cmdResumeSandbox:
		if e := res.GetSandbox().GetSandbox(); err == nil && !handled && res.GetError() == nil && e != nil {
			err = s.applyResultEntry(ctx, conn, e)
		}
	case cmdCreateSnapshot:
		err = s.applySnapshotResult(ctx, conn, info, res)
	case cmdExportSnapshot:
		err = s.applyExportResultWithRetry(ctx, conn, info, res)
	case cmdImportSnapshot:
		if res.GetError() == nil {
			err = s.applyImportResult(ctx, conn, info, res, log)
		}
	case cmdWithdrawUpdate:
		if res.GetError() == nil && info.updateOfferID != "" {
			// An acknowledgement from either channel must leave any newer offer intact.
			// The server removed the command record before it applied the result and
			// the agent answers once, so a transient database error would leave the
			// stale offer that a later channel withdraws again. Retry with the guard
			// `update_offer_id = $2`: a retry after an unknown commit outcome or after
			// a newer offer clears nothing more. A failure that remains closes this
			// channel while it is current, so the replacement channel evaluates the
			// device again and withdraws the offer that is still recorded.
			err = s.applyResultWithRetry(ctx, conn, resultApplyEvents{
				retry:     "withdraw_offer_clear_retry",
				recovered: "withdraw_offer_clear_recovered",
				abandoned: "withdraw_offer_clear_abandoned",
			}, errWithdrawOfferNotCleared, []any{slog.String("device_id", conn.DeviceID), slog.String("offer_id", info.updateOfferID), slog.String("command_id", res.GetCommandId())},
				func(ctx context.Context) error {
					_, err := s.DB.Pool.Exec(ctx, "UPDATE devices SET update_offer_id = NULL WHERE device_id = $1 AND update_offer_id = $2",
						conn.DeviceID, info.updateOfferID)
					return err
				})
		}
	}
	if err != nil {
		log.WarnContext(ctx, "agent_command_result_apply_failed", slog.Any("error", err))
		// A pause settlement error leaves caller_pause_command_id pending
		// even when the agent rejected the pause, so the waiting caller must
		// see INTERNAL instead of the rejection that was not recorded. A
		// rejected resume changes no sandbox state, so it keeps the agent's
		// status also when its pending ID could not be cleared.
		if info.kind == cmdPauseSandbox || (res.GetError() == nil && info.kind == cmdResumeSandbox) {
			res = &ownsandv1.AgentCommandResult{CommandId: res.GetCommandId(), Error: &ownsandv1.ErrorDetail{
				Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "the control plane could not record the sandbox command result",
			}}
		}
	}
	deliver := func() bool { return s.Hub.Commands.Deliver(res.GetCommandId(), res) }
	if gate := s.commandDeliveryGate.Load(); gate != nil {
		(*gate)(deliver)
		return
	}
	deliver()
}

// errWithdrawOfferNotCleared is the cause that closes a channel whose
// successful withdrawal could not clear the recorded update offer.
var errWithdrawOfferNotCleared = errors.New("the update offer of a successful withdrawal could not be cleared")

// applyImportResult records the copy of a successful import result with
// applyResultWithRetry. The server removed the command record before it
// applied the result and the agent sends the result once, so a result that a
// transient database error loses would leave the copy on the device untracked
// by snapshot_copies: a later deletion of the snapshot would not include the
// device. registerImportedCopy is idempotent (the copy row is inserted with
// ON CONFLICT DO NOTHING, and a snapshot that was deleted meanwhile only
// makes the importer get the delete command), so a retry after a commit whose
// outcome is unknown changes nothing more. When the application ends without
// success while conn is still the current channel of its device, the channel
// is closed: the state report of the replacement channel then recovers the
// copy that the agent lists or removes the copy that it does not list. A
// replacement channel that already owns the device is never closed. The
// caller delivers the result to the waiting create after this returns, so the
// create observes the outcome: it sends its create command only on a channel
// that is still open.
func (s *Service) applyImportResult(ctx context.Context, conn *hub.Conn, info commandInfo, res *ownsandv1.AgentCommandResult, log *slog.Logger) error {
	return s.applyResultWithRetry(ctx, conn, resultApplyEvents{
		retry:     "import_result_apply_retry",
		recovered: "import_result_apply_recovered",
		abandoned: "import_result_apply_abandoned",
	}, errImportResultNotApplied, []any{slog.String("snapshot_id", info.snapshotID), slog.String("command_id", res.GetCommandId())},
		func(ctx context.Context) error { return s.registerImportedCopy(ctx, conn, info, log) })
}

// errImportResultNotApplied is the cause that closes a channel whose
// import-snapshot result could not be applied.
var errImportResultNotApplied = errors.New("the import-snapshot result could not be applied")

// registerImportedCopy records the local copy that a successful import
// result reports, and the macOS hardware model of the snapshot, in one
// transaction. The transaction first locks the importing device row FOR UPDATE
// and reads its stored capabilities, and skips the write when the device is
// absent or removed. It then locks the parent snapshot row FOR SHARE, inserts
// the copy row and merges the model of the snapshot into the capabilities.
//
// The agent checks that it supports the model before it downloads the
// snapshot, so a successful import confirms the support, but the agent lists
// the model in its capability report only later. The scheduler treats a
// device that holds the snapshot without the listed model as a permanent
// mismatch, and it evaluates that rule before the lineage reservation (a
// transient condition). The copy row and the model therefore commit together:
// a create takes the device row FOR UPDATE before it reads the capabilities
// and the copy list (placementDevices, refreshPlacement), so it sees both
// changes or neither, never the copy without the model. The next capability
// report of the agent replaces the stored value, so an agent that no longer
// lists the model withdraws it. The merge is idempotent, so the result
// application retry may repeat it. A snapshot without a model (not a macOS
// snapshot) changes no capabilities, and a device without stored capabilities
// stays without them: the scheduler treats that device as not reported yet.
//
// The device lock is FOR UPDATE from the start and never upgraded from FOR
// SHARE: two results of one device that both held FOR SHARE would deadlock on
// the upgrade, while two FOR UPDATE locks serialize. The lock is the one that
// the state report and the removal take.
//
// The device lock keeps a copy row from outliving a removal: the removal
// holds the device row FOR UPDATE before it deletes the snapshot_copies rows
// of the device, and snapshot_copies has no foreign key on device_id, so
// without the lock an insert that commits after that delete would leave a row
// for a removed device that a later snapshot deletion would then list as a
// holder. A result that waits for an in-flight removal finds the removed
// state once the removal commits and writes nothing. No delete_snapshot is
// sent in that case: the removal already deleted the copy rows and closes the
// channel, and the agent's data for the device is the removal's concern. The
// device row comes before the snapshot row, the order of the removal (device
// FOR UPDATE, then snapshot rows FOR UPDATE), so the two cannot deadlock. The
// organization row is not locked: the device row already serializes with the
// removal.
//
// The snapshot lock conflicts with the FOR UPDATE lock that every snapshot
// deletion takes before it lists the holders of the snapshot, so the two
// orders are consistent: when the result commits first, the deletion reads
// the copy row and includes the importer in its fanout, and when the
// deletion commits first, the snapshot is absent here, no row is written and
// the importer is sent the delete command itself, because the deletion's
// fanout could not know a device that had not reported its copy yet. The
// command is sent after the transaction ended, so no database lock is held
// while the channel is written.
func (s *Service) registerImportedCopy(ctx context.Context, conn *hub.Conn, info commandInfo, log *slog.Logger) error {
	present := false
	deviceActive := true
	err := s.DB.InTx(ctx, func(tx pgx.Tx) error {
		present, deviceActive = false, true
		var state int16
		var caps []byte
		err := tx.QueryRow(ctx, "SELECT state, capabilities FROM devices WHERE device_id = $1 FOR UPDATE", conn.DeviceID).Scan(&state, &caps)
		if errors.Is(err, pgx.ErrNoRows) {
			deviceActive = false
			return nil
		}
		if err != nil {
			return err
		}
		if ownsandv1.DeviceState(state) == ownsandv1.DeviceState_DEVICE_STATE_REMOVED {
			deviceActive = false
			return nil
		}
		var one int
		var model []byte
		err = tx.QueryRow(ctx, "SELECT 1, COALESCE(macos_hardware_model, ''::bytea) FROM snapshots WHERE snapshot_id = $1 FOR SHARE", info.snapshotID).Scan(&one, &model)
		if errors.Is(err, pgx.ErrNoRows) {
			present = false
			return nil
		}
		if err != nil {
			return err
		}
		present = true
		if _, err = tx.Exec(ctx, "INSERT INTO snapshot_copies (snapshot_id, device_id) VALUES ($1, $2) ON CONFLICT DO NOTHING", info.snapshotID, conn.DeviceID); err != nil {
			return err
		}
		if len(model) == 0 || len(caps) == 0 {
			return nil
		}
		return s.mergeMacOSModelTx(ctx, tx, conn.DeviceID, caps, model)
	})
	if err != nil {
		return err
	}
	if !deviceActive {
		log.InfoContext(ctx, "snapshot_import_result_device_removed", slog.String("snapshot_id", info.snapshotID))
		return nil
	}
	if !present {
		log.InfoContext(ctx, "snapshot_import_result_late", slog.String("snapshot_id", info.snapshotID))
		s.sendDeleteSnapshot(ctx, conn, info.orgID, info.snapshotID)
	}
	return nil
}

func (s *Service) applyResultEntry(ctx context.Context, conn *hub.Conn, e *ownsandv1.SandboxStateEntry) error {
	res, err := s.applySandboxUpdate(ctx, conn.DeviceID, e, sandboxEntryFromCommandResult)
	if err != nil {
		return err
	}
	if res.applied {
		// Watchers are keyed by the lowercase canonical ID, so an agent's
		// uppercase spelling must not skip them.
		s.watch.fire(canonicalUUID(e.GetSandboxId()))
	}
	if res.delete != nil {
		s.sendDelete(ctx, conn, conn.OrganizationID, *res.delete)
	}
	return nil
}

// initialUpdateEvaluatedKey records a completed evaluation after reconciliation.
type initialUpdateEvaluatedKey struct{}

type updateEvaluationTrigger uint8

const (
	updateEvaluationRequired updateEvaluationTrigger = iota
	updateEvaluationHeartbeat
	updateEvaluationPendingHeartbeat
)

// releaseKey is the per-channel value of the last update decision queued.
type releaseKey struct{}

// These keys identify withdrawals under each policy mode. Target keys use
// the form "<version>/<recovery>".
const (
	holdWithdrawKey   = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD
	followWithdrawKey = ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_FOLLOW_DEFAULT
)

func mayQueueUpdate(state ownsandv1.AgentUpdateState) bool {
	return state == ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_DOWNLOADING ||
		state == ownsandv1.AgentUpdateState_AGENT_UPDATE_STATE_PENDING_IDLE
}

// updateDecision is what the control plane sends a device for an update.
type updateDecision struct {
	// target is the version to install; empty when none is sent.
	target string
	// recovery marks the target as a revocation recovery.
	recovery bool
	// pinned marks the target as the version of an organization PIN that is
	// not a revocation recovery. A pinned target is sent also when it equals
	// the running version, because the agent may hold a queued update that
	// the command for the running version drops.
	pinned bool
	// withdrawal is the decision key when no recovery applies and policy
	// calls for withdrawing a queued update.
	withdrawal ownsandv1.AgentVersionPolicyMode
	offerID    string
}

// updateTarget computes the update decision of a device from the
// organization policy and the agent releases table. A revoked running or
// pinned version selects the platform default as a revocation recovery,
// regardless of HOLD or PIN. A PIN sends the pinned version even when it is
// lower than or equal to the running version. Under FOLLOW_DEFAULT the
// platform default is a target only when it is strictly newer than the
// running version, so a default that was rolled back never downgrades a
// healthy device. HOLD withdraws queued updates. FOLLOW_DEFAULT does so
// when it has no eligible target and the device may still hold an update.
func (s *Service) updateTarget(ctx context.Context, deviceID string) (updateDecision, error) {
	var orgID, running, offerID string
	var hostOS, arch, updateState int16
	err := s.DB.Pool.QueryRow(ctx, `SELECT organization_id::text, agent_version, host_os, arch, update_state, COALESCE(update_offer_id::text, '')
		FROM devices WHERE device_id = $1 AND state <> $2`, deviceID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)).
		Scan(&orgID, &running, &hostOS, &arch, &updateState, &offerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return updateDecision{}, errDeviceRemoved
	}
	if err != nil {
		return updateDecision{}, err
	}
	policy, err := s.loadPolicy(ctx, s.DB.Pool, orgID)
	if err != nil {
		return updateDecision{}, err
	}
	// A signed catalog refresh replaces all releases in one transaction.
	// Read its default and both revocations in a single statement so a
	// recovery cannot select the old default after a new revocation.
	var def string
	var runningRevoked, pinnedRevoked bool
	err = s.DB.Pool.QueryRow(ctx, `SELECT
		COALESCE((SELECT version FROM agent_releases WHERE host_os = $1 AND arch = $2 AND is_default), ''),
		EXISTS (SELECT 1 FROM agent_releases WHERE host_os = $1 AND arch = $2 AND version = $3 AND revoked),
		EXISTS (SELECT 1 FROM agent_releases WHERE host_os = $1 AND arch = $2 AND version = $4 AND revoked)`,
		hostOS, arch, running, policy.GetPinnedVersion()).Scan(&def, &runningRevoked, &pinnedRevoked)
	if err != nil {
		return updateDecision{}, err
	}
	if runningRevoked {
		return updateDecision{target: def, recovery: true}, nil
	}
	switch policy.GetMode() {
	case ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_PIN:
		if pinnedRevoked {
			return updateDecision{target: def, recovery: true}, nil
		}
		return updateDecision{target: policy.GetPinnedVersion(), pinned: true}, nil
	case ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_HOLD:
		return updateDecision{withdrawal: holdWithdrawKey, offerID: offerID}, nil
	}
	var noTarget updateDecision
	if offerID != "" || mayQueueUpdate(ownsandv1.AgentUpdateState(updateState)) {
		noTarget = updateDecision{withdrawal: followWithdrawKey, offerID: offerID}
	}
	if def == "" {
		return noTarget, nil
	}
	cmp, err := semver.CompareStrings(def, running)
	if err != nil {
		// Without an order the server cannot tell an upgrade from a
		// downgrade, so it sends no ordinary default target.
		s.Logger.WarnContext(ctx, "agent_update_skipped", slog.String("device_id", deviceID),
			slog.String("reason", "version_not_comparable"), slog.String("default_version", def),
			slog.String("running_version", running), slog.Any("error", err))
		return noTarget, nil
	}
	if cmp <= 0 {
		return noTarget, nil
	}
	return updateDecision{target: def}, nil
}

// evaluateUpdate sends an update command when the combination of target and
// recovery mark differs from the last decision sent on the channel. A pin
// or recovery targeting the running version can clear a queued update, so
// the server sends it even when the agent already runs that version.
// The evaluation also withdraws queued updates under HOLD or when
// FOLLOW_DEFAULT has no eligible target and the device may hold a prior
// offer. A recorded offer survives a channel reconnect. A heartbeat can
// also reveal work from before the control plane began recording offers.
//
// Mixed versions: an agent that predates the withdrawal command answers it
// with UNIMPLEMENTED. The server only logs that result (agent_command_result)
// and does not retry or negotiate; such an agent keeps its queued update.
//
// The channel handler (reports and startup retries) and the control event
// processor (policy changes) both call it for the same channel, so the whole
// decision, from reading the policy to queueing the command, runs under the
// per-channel update lock. A decision that read an older policy then cannot
// send its command after the command of a newer decision.
func (s *Service) evaluateUpdate(ctx context.Context, conn *hub.Conn, trigger updateEvaluationTrigger) error {
	unlock, err := conn.LockUpdates(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if s.Hub.Get(conn.DeviceID) != conn {
		return nil
	}
	reconciled := conn.Reconciled()
	// A policy event may have completed the evaluation while the heartbeat
	// handler was waiting for the lock.
	if conn.Value(initialUpdateEvaluatedKey{}) != nil {
		if trigger == updateEvaluationHeartbeat ||
			(trigger == updateEvaluationPendingHeartbeat && conn.Value(releaseKey{}) != nil) {
			return nil
		}
	}
	if err := s.applyUpdateDecision(ctx, conn); err != nil {
		return err
	}
	if reconciled {
		conn.SetValue(initialUpdateEvaluatedKey{}, true)
	}
	return nil
}

func (s *Service) applyUpdateDecision(ctx context.Context, conn *hub.Conn) error {
	d, err := s.updateTarget(ctx, conn.DeviceID)
	if errors.Is(err, errDeviceRemoved) {
		return nil
	}
	if err != nil {
		return err
	}
	lastDecision := conn.Value(releaseKey{})
	if d.withdrawal != ownsandv1.AgentVersionPolicyMode_AGENT_VERSION_POLICY_MODE_UNSPECIFIED {
		if lastDecision == d.withdrawal {
			return nil
		}
		_, err = s.sendCommand(ctx, conn, commandInfo{kind: cmdWithdrawUpdate, orgID: conn.OrganizationID, updateOfferID: d.offerID},
			&ownsandv1.AgentCommand{Command: &ownsandv1.AgentCommand_WithdrawAgentUpdate{WithdrawAgentUpdate: &ownsandv1.WithdrawAgentUpdateCommand{}}})
		if err == nil {
			conn.SetValue(releaseKey{}, d.withdrawal)
		}
		return err
	}
	var running string
	err = s.DB.Pool.QueryRow(ctx, "SELECT agent_version FROM devices WHERE device_id = $1 AND state <> $2",
		conn.DeviceID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)).Scan(&running)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// Include the recovery mark so an ordinary command for the same
	// target does not suppress revocation recovery.
	sent := fmt.Sprintf("%s/%t", d.target, d.recovery)
	if d.target == "" || (d.target == running && !d.pinned && !d.recovery) || lastDecision == sent {
		// A completed decision can end the HOLD period even without a
		// target. The next HOLD then sends its own withdrawal.
		if lastDecision == holdWithdrawKey {
			conn.SetValue(releaseKey{}, nil)
		}
		return nil
	}
	// Persist the offer before sending it. The agent can receive the
	// command and reconnect before sending any heartbeat about the update.
	offerID := newID()
	tag, err := s.DB.Pool.Exec(ctx, "UPDATE devices SET update_offer_id = $2 WHERE device_id = $1 AND state <> $3",
		conn.DeviceID, offerID, int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED))
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	_, err = s.sendCommand(ctx, conn, commandInfo{kind: cmdUpdateAgent, orgID: conn.OrganizationID},
		&ownsandv1.AgentCommand{CommandId: offerID, Command: &ownsandv1.AgentCommand_UpdateAgent{UpdateAgent: &ownsandv1.UpdateAgentCommand{TargetVersion: d.target, RevocationRecovery: d.recovery}}})
	if err == nil {
		conn.SetValue(releaseKey{}, sent)
	}
	return err
}

// versionRevoked reports whether the running version of a device is
// revoked.
func versionRevokedQuery() string {
	return "EXISTS (SELECT 1 FROM agent_releases r WHERE r.version = d.agent_version AND r.host_os = d.host_os AND r.arch = d.arch AND r.revoked)"
}
