// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/connectcode"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
)

// RelayGrantHeader carries the grant ID of a RelayService request.
const RelayGrantHeader = "Ownsand-Relay-Grant-Id"

// MaxRequestBytes is the largest request message that any handler reads, in
// bytes after decompression. connect-go reads a request message before the
// interceptor chain runs and, without a limit, buffers and inflates it
// without bound, so the server sets the limit on every handler. It applies to
// each message of a stream, not to the stream as a whole.
//
// The value is 2 MiB. The largest legitimate message is a relay WriteFile
// request that carries 1 MiB of file data: protojson encodes the bytes field
// as base64, which is about 1.4 MB, and the binary codec needs 1 MiB plus the
// identifiers. The largest relay frame, datapath.MaxFrameSize (1 MiB plus
// 64 KiB, 1,179,648 bytes), travels inside a RelayAgentService.Connect
// message, and a full agent state report is far smaller than both. 2 MiB
// leaves headroom above all of them.
const MaxRequestBytes = 2 << 20

// Compile-time check that the limit holds the largest relay frame with room
// to spare; it fails to build when MaxFrameSize grows past the limit.
const _ = uint(MaxRequestBytes - datapath.MaxFrameSize - 1)

// RelayHandler serves RelayService.
type RelayHandler struct{ *DataPlane }

var _ ownsandv1connect.RelayServiceHandler = RelayHandler{}

func (p *DataPlane) logCall(ctx context.Context, c *relayCall, err error) {
	p.S.Logger.LogAttrs(ctx, slog.LevelInfo, "relay_rpc",
		slog.String("procedure", c.procedure), slog.String("grant_id", c.grant.ID),
		slog.String("principal_kind", c.grant.Principal.Kind.String()), slog.String("principal_id", c.grant.Principal.ID),
		slog.String("organization_id", c.grant.OrgID), slog.String("sandbox_id", c.grant.SandboxID), slog.String("device_id", c.grant.DeviceID),
		slog.Uint64("stream_id", c.stream.ID), slog.String("code", connectcode.Name(err)), slog.Int("frames", c.frames), slog.Int64("bytes", c.bytes),
		slog.Int64("duration_ms", time.Since(c.start).Milliseconds()))
}

// fileRequestFrame builds the request frame of a ReadFile or WriteFile call as
// the stream forwards it and rejects one above datapath.MaxFrameSize. The path
// has no length limit of its own, and an agent only has to grant a window of
// one maximum frame, so a larger frame would wait for credit until the request
// deadline.
func (c *relayCall) fileRequestFrame(m proto.Message) (*ownsandv1.DataFrame, error) {
	// The size includes the stream_id and sandbox_id of the stream.
	f := datapath.MustNewFrame(c.stream.ID, c.stream.SandboxID, m)
	if datapath.CheckFrameSize(f) != nil {
		return nil, errInvalidf("the request does not fit in one relay frame of at most %d bytes; use a shorter path", datapath.MaxFrameSize)
	}
	return f, nil
}

// streamEvents is how a server-streaming relay RPC turns frames into
// responses.
type streamEvents struct {
	// payload converts an agent payload frame into a response and reports
	// whether it ends the RPC; ok is false for a frame of another kind.
	payload   func(f *ownsandv1.DataFrame) (resp any, terminal bool, ok bool)
	accepted  func() error
	keepalive func() error
	send      func(resp any) error
}

// sendRequest forwards the request frame within the agent's credit and the
// request deadline, which the request gate counted from the stream_id
// allocation, so the upload of the request body already used part of it.
// onWritten, when set, receives the bytes and time of each write of the
// frame on the agent connection. A positive acceptance window makes
// sendRequest wait for the connection writer. The request deadline then
// covers the wait behind a blocked writer. The writer starts the acceptance
// window if the transport send succeeds before that deadline. For a unary
// write, sendRequest also returns when the agent ends the stream so the
// handler can read the terminal frame.
func (p *DataPlane) sendRequest(ctx context.Context, c *relayCall, f *ownsandv1.DataFrame, deadline time.Time, onWritten func([]relay.WireWrite), acceptance time.Duration) error {
	return p.sendRequestWithDone(ctx, c, f, deadline, onWritten, nil, acceptance)
}

func (p *DataPlane) sendRequestWithDone(ctx context.Context, c *relayCall, f *ownsandv1.DataFrame, deadline time.Time, onWritten func([]relay.WireWrite), onWriteDone func(), acceptance time.Duration) error {
	rctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	var err error
	if acceptance > 0 {
		err = c.stream.SendConfirmed(rctx, f, onWritten, acceptance)
	} else {
		var onDone func()
		var leaveUsage func()
		// The relay writer can account for a queued WriteFile after the RPC
		// ends. Give the frame its own registration before queue admission.
		if onWritten != nil {
			leaveUsage = p.S.enterUsage()
		}
		if leaveUsage != nil || onWriteDone != nil {
			onDone = func() {
				if onWriteDone != nil {
					onWriteDone()
				}
				if leaveUsage != nil {
					leaveUsage()
				}
			}
		}
		err = c.stream.SendWriteRequest(rctx, f, onWritten, onDone)
	}
	if err != nil {
		// The caller leaving first takes precedence over a connection
		// failure that is ready when the confirmation wait resumes. A
		// connection failure with a live caller is still unavailable.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, relay.ErrConnClosed) {
			return errUnavailable("the relay connection closed")
		}
		if errors.Is(err, relay.ErrStreamClosed) {
			// The stream ended (the agent ended it, or the RPC closed it)
			// before the request frame was queued; this is not a deadline.
			return connect.NewError(connect.CodeUnavailable, errRelayStreamClosed)
		}
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("the request was not forwarded within the request deadline"))
	}
	return nil
}

// errRelayStreamClosed is the cause of the unavailable status that sendRequest
// returns when the stream closed before the request was forwarded.
var errRelayStreamClosed = errors.New("the relay stream closed")

// uploadStreamClosed reports whether err is the stream-closed result of
// sendRequest. serveStream then reads the stream's own failure with Next (the
// queue limit or an unknown frame kind) instead of the generic status, so those
// failures keep their mapping.
func uploadStreamClosed(err error) bool {
	return errors.Is(err, errRelayStreamClosed)
}

// errRelayRevoked is the status of a call whose stream the control plane
// closed for a revoked grant. It has the code and the session-end reason of an
// agent REVOKED session end, which cannot reach the caller any more because
// the closed stream drops the agent's frames.
func errRelayRevoked() error {
	return errorFromDetail(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "the relay grant was revoked",
		SessionEndReason: ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED})
}

// endFromAgent maps an agent session-end or error frame to the RPC error.
func endFromAgent(f *ownsandv1.DataFrame) (error, bool) {
	switch pl := f.GetPayload().(type) {
	case *ownsandv1.DataFrame_SessionEnd:
		return errorFromDetail(&ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, Message: "the agent ended the relay stream",
			SessionEndReason: pl.SessionEnd.GetReason()}), true
	case *ownsandv1.DataFrame_Error:
		return errorFromDetail(pl.Error), true
	}
	return nil, false
}

// serveStream runs a server-streaming relay RPC after begin: it forwards the
// request within the deadline of the call, sends keepalives at least every keepalive interval (also before
// the accepted event), ends a stream without the agent's accepted notice
// after the acceptance timeout (restarted when the connection receives a
// large frame, because a notice cannot overtake a large frame in transit), and
// rotates an accepted stream with an OK status before 14 minutes or when
// its queue reaches the frame limit.
func (p *DataPlane) serveStream(ctx context.Context, c *relayCall, deadline time.Time, request *ownsandv1.DataFrame, ev streamEvents) (err error) {
	sendClose := true
	// rotated is set when the handler ends the call with an OK status
	// without a final event: at the rotation time, at the queue limit, or
	// at the credit deadline. No terminal event reached the caller then, so
	// a caller that canceled while the handler closed the stream must not
	// see an OK call, which the billing meter would count.
	rotated := false
	defer func() {
		c.stream.Close(sendClose)
		if rotated && err == nil {
			err = ctx.Err()
		}
		// Replacement can occur after Next, during a send or credit return.
		if c.stream.Replaced() {
			err = c.responseError(ctx, err)
		}
		if rotated && err == nil {
			// The caller can still leave before the meter counts the call,
			// so the meter interceptor takes the final result and writes the
			// relay_rpc record with it.
			if rotation := relayRotationFrom(ctx); rotation != nil {
				rotation.logCall = func(err error) { p.logCall(ctx, c, err) }
				return
			}
		}
		p.logCall(ctx, c, err)
	}()
	// Keepalives also cover the request upload and the wait for credit. The
	// request counts as forwarded only when the connection writer sent it, so
	// the acceptance timeout below never runs while the frame still waits
	// behind a blocked writer; that wait stays under the request deadline.
	//
	// Stream.Next waits on one wake channel. The wake channel carries the
	// periodic tick and the completion of the upload, so a forwarding
	// deadline (or any other upload result) ends the RPC when it occurs and
	// not at the next tick, which can be several seconds later on an idle
	// stream. The channel holds one pending wake; a coalesced wake is
	// harmless because the loop polls uploadDone after every wake.
	wake := make(chan time.Time, 1)
	notify := func(at time.Time) {
		select {
		case wake <- at:
		default:
		}
	}
	uploadDone := make(chan error, 1)
	go func(done chan<- error) {
		done <- p.sendRequest(ctx, c, request, deadline, nil, p.Timing.Acceptance)
		notify(time.Now())
	}(uploadDone)
	tick := min(p.Timing.Keepalive, p.Timing.Acceptance) / 4
	ticker := time.NewTicker(tick)
	stopTicks := make(chan struct{})
	defer func() {
		ticker.Stop()
		close(stopTicks)
	}()
	go func() {
		for {
			select {
			case at := <-ticker.C:
				notify(at)
			case <-stopTicks:
				return
			}
		}
	}()
	// Arm wire-byte egress quota enforcement on the response egress writer for
	// the duration of serveStream (covering accepted events, keepalives,
	// payload frames, and their Connect/gRPC envelopes) and disarm it before
	// returning so Connect can still write a clean resource_exhausted
	// end-of-stream status envelope.
	egress := relayEgressFrom(ctx)
	egress.armQuota(c.egressBudget)
	defer egress.disarmQuota()
	sendAndCheck := func(send func() error) error {
		err := send()
		if err != nil {
			if info, exceeded := egress.takeQuotaExceeded(); exceeded {
				p.S.Logger.WarnContext(ctx, "relay_egress_quota_exceeded",
					slog.String("organization_id", c.grant.OrgID),
					slog.String("procedure", c.procedure),
					slog.Int64("stream_bytes", info.streamBytes),
					slog.Int64("frame_bytes", info.frameBytes),
					slog.Int64("used_bytes", info.usedBytes),
					slog.Int64("daily_limit_bytes", info.limitBytes))
				return errRelayEgressQuotaExceeded()
			}
			return c.responseError(ctx, err)
		}
		return c.responseError(ctx, nil)
	}
	lastEmit := time.Now()
	accepted := false
	rotateAt := c.stream.Started.Add(p.Timing.Rotation)
	creditCtx := ctx
	for {
		if uploadDone != nil {
			select {
			case err := <-uploadDone:
				if err != nil && !uploadStreamClosed(err) {
					return c.responseError(ctx, err)
				}
				// A closed stream: Next reports the reason below.
				uploadDone = nil
			default:
			}
		}
		f, nerr := c.stream.Next(ctx, wake)
		queueLimit := errors.Is(nerr, relay.ErrQueueLimit)
		if queueLimit {
			// The relay sends the stream close itself.
			sendClose = false
		}
		if err := c.responseError(ctx, nil); err != nil {
			return err
		}
		if nerr != nil {
			if queueLimit {
				if accepted {
					rotated = true
					return nil // the caller can resume from its last delivered offsets
				}
				return errUnavailable(relayQueueLimitMessage)
			}
			if errors.Is(nerr, relay.ErrUnknownKind) {
				// The relay already ended the stream with an error frame.
				sendClose = false
				return connect.NewError(connect.CodeUnimplemented, nerr)
			}
			if errors.Is(nerr, relay.ErrRevoked) {
				return errRelayRevoked()
			}
			return errUnavailable("the relay connection closed")
		}
		now := time.Now()
		// The deadline holds on every successful receive, not only on an empty
		// wake: Next returns queued frames before it looks at the wake channel,
		// so a continuously populated queue would otherwise never rotate. The
		// frame received at or after the deadline is not forwarded; the caller
		// resumes from its last delivered offsets.
		if accepted && !now.Before(rotateAt) {
			rotated = true
			return nil // rotation: OK status without a final event
		}
		if !accepted && c.stream.AcceptanceExpired() {
			return errUnavailable("the agent did not accept the request")
		}
		if f == nil {
			if now.Sub(lastEmit) >= p.Timing.Keepalive {
				if err := sendAndCheck(ev.keepalive); err != nil {
					return err
				}
				lastEmit = now
			}
			continue
		}
		if e, ok := endFromAgent(f); ok {
			sendClose = false
			return e
		}
		if f.GetKind() == ownsandv1.DataFrameKind_DATA_FRAME_KIND_REQUEST_ACCEPTED {
			if !accepted {
				// The agent can reply before the writer reports the send.
				// Publish acceptance only after forwarding succeeded.
				if uploadDone != nil {
					// Test-only observation point; a no-op without a probe.
					c.stream.NoteConfirmationWait()
					if err := <-uploadDone; err != nil {
						if uploadStreamClosed(err) {
							// The stream closed before forwarding was
							// confirmed, so acceptance is not published. Next
							// reports the reason, as unavailable.
							uploadDone = nil
							continue
						}
						return c.responseError(ctx, err)
					}
					uploadDone = nil
				}
				accepted = true
				var cancelCredit context.CancelFunc
				creditCtx, cancelCredit = context.WithDeadline(ctx, rotateAt)
				defer cancelCredit()
				if err := sendAndCheck(ev.accepted); err != nil {
					return err
				}
				lastEmit = now
			}
			continue
		}
		resp, terminal, ok := ev.payload(f)
		if !ok {
			return connect.NewError(connect.CodeInternal, errors.New("unexpected frame from the agent"))
		}
		frameCost := datapath.FrameCost(f)
		if egress == nil && c.egressBudget != nil {
			// Fallback for internal unit tests that invoke serveStream without
			// MeterRelayEgress middleware.
			reserveDay, usedBytes, limitBytes, ok := c.egressBudget.reserve(frameCost)
			if !ok {
				p.S.Logger.WarnContext(ctx, "relay_egress_quota_exceeded",
					slog.String("organization_id", c.grant.OrgID),
					slog.String("procedure", c.procedure),
					slog.Int64("stream_bytes", c.bytes),
					slog.Int64("frame_bytes", frameCost),
					slog.Int64("used_bytes", usedBytes),
					slog.Int64("daily_limit_bytes", limitBytes))
				return errRelayEgressQuotaExceeded()
			}
			sendErr := sendAndCheck(func() error { return ev.send(resp) })
			if sendErr == nil {
				c.egressBudget.commit(reserveDay, frameCost, p.S.now(), frameCost)
			} else {
				c.egressBudget.release(reserveDay, frameCost)
				return sendErr
			}
		} else if err := sendAndCheck(func() error { return ev.send(resp) }); err != nil {
			return err
		}
		c.frames++
		c.bytes += frameCost
		lastEmit = now
		// Returning credit can wait for room on the agent connection. Use
		// the rotation deadline once the agent has accepted the request.
		c.stream.Consumed(creditCtx, f)
		if terminal {
			return nil // the caller already received the final event
		}
		if creditCtx.Err() != nil {
			rotated = true
			return ctx.Err() // preserve caller cancellation or return OK at rotation
		}
	}
}

// responseError checks for caller cancellation or relay replacement before
// accepting a received frame or the outcome of a send. Connect can return nil
// from Send after a failed flush.
func (c *relayCall) responseError(ctx context.Context, err error) error {
	if callerErr := ctx.Err(); callerErr != nil {
		return callerErr
	}
	if c.stream.Replaced() {
		return connect.NewError(connect.CodeUnavailable, relay.ErrReplaced)
	}
	return err
}

func isTerminalExecEvent(e *ownsandv1.ExecEvent) bool {
	switch e.GetEvent().(type) {
	case *ownsandv1.ExecEvent_Exited, *ownsandv1.ExecEvent_Failed, *ownsandv1.ExecEvent_SandboxEnded, *ownsandv1.ExecEvent_Paused:
		return true
	}
	return false
}

func execEvents(send func(*ownsandv1.ExecEvent) error) streamEvents {
	return streamEvents{
		payload: func(f *ownsandv1.DataFrame) (any, bool, bool) {
			e := f.GetExecEvent()
			if e == nil {
				return nil, false, false
			}
			return e, isTerminalExecEvent(e), true
		},
		accepted: func() error {
			return send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}})
		},
		keepalive: func() error {
			return send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Keepalive{Keepalive: &ownsandv1.Keepalive{}}})
		},
		send: func(r any) error { return send(r.(*ownsandv1.ExecEvent)) },
	}
}

// canonicalizeIDs rewrites validated UUID fields of a relay request to their
// lowercase text form in place. The grant check and the agent compare the
// organization, sandbox and operation identifiers as text, and the request
// frame that is forwarded to the agent must spell them like the grant does.
// exec_id is not listed: it is lowercase-only and validation rejects any other
// spelling before this runs.
func canonicalizeIDs(ids ...*string) {
	for _, id := range ids {
		*id = canonicalID(*id)
	}
}

func (h RelayHandler) Exec(ctx context.Context, req *connect.Request[ownsandv1.ExecRequest], stream *connect.ServerStream[ownsandv1.ExecResponse]) error {
	m := req.Msg
	verr := validate.ExecRequest(m)
	if verr == nil {
		canonicalizeIDs(&m.OrganizationId, &m.SandboxId)
	}
	c, deadline, err := h.begin(ctx, ownsandv1connect.RelayServiceExecProcedure, req.Header(), verr, m.GetOrganizationId(), m.GetSandboxId(), ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, m.GetExecId())
	if err != nil {
		return err
	}
	startRelayEgress(ctx, c.grant.OrgID)
	return h.serveStream(ctx, c, deadline, datapath.MustNewFrame(0, "", m), execEvents(func(e *ownsandv1.ExecEvent) error {
		return stream.Send(&ownsandv1.ExecResponse{Event: e})
	}))
}

func (h RelayHandler) AttachExec(ctx context.Context, req *connect.Request[ownsandv1.AttachExecRequest], stream *connect.ServerStream[ownsandv1.AttachExecResponse]) error {
	m := req.Msg
	verr := validate.AttachExecRequest(m)
	if verr == nil {
		canonicalizeIDs(&m.OrganizationId, &m.SandboxId)
	}
	c, deadline, err := h.begin(ctx, ownsandv1connect.RelayServiceAttachExecProcedure, req.Header(), verr, m.GetOrganizationId(), m.GetSandboxId(), ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC, m.GetExecId())
	if err != nil {
		return err
	}
	startRelayEgress(ctx, c.grant.OrgID)
	return h.serveStream(ctx, c, deadline, datapath.MustNewFrame(0, "", m), execEvents(func(e *ownsandv1.ExecEvent) error {
		return stream.Send(&ownsandv1.AttachExecResponse{Event: e})
	}))
}

func (h RelayHandler) ReadFile(ctx context.Context, req *connect.Request[ownsandv1.ReadFileRequest], stream *connect.ServerStream[ownsandv1.ReadFileResponse]) error {
	m := req.Msg
	verr := validate.ReadFileRequest(m)
	if verr == nil {
		canonicalizeIDs(&m.OrganizationId, &m.SandboxId, &m.ReadId)
	}
	c, deadline, err := h.begin(ctx, ownsandv1connect.RelayServiceReadFileProcedure, req.Header(), verr, m.GetOrganizationId(), m.GetSandboxId(), ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, m.GetReadId())
	if err != nil {
		return err
	}
	startRelayEgress(ctx, c.grant.OrgID)
	frame, err := c.fileRequestFrame(m)
	if err != nil {
		c.stream.Close(true)
		h.logCall(ctx, c, err)
		return err
	}
	send := func(e *ownsandv1.FileReadEvent) error { return stream.Send(&ownsandv1.ReadFileResponse{Event: e}) }
	return h.serveStream(ctx, c, deadline, frame, streamEvents{
		payload: func(f *ownsandv1.DataFrame) (any, bool, bool) {
			e := f.GetFileReadEvent()
			if e == nil {
				return nil, false, false
			}
			return e, e.GetEnd() != nil, true
		},
		accepted: func() error {
			return send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}})
		},
		keepalive: func() error {
			return send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Keepalive{Keepalive: &ownsandv1.Keepalive{}}})
		},
		send: func(r any) error { return send(r.(*ownsandv1.FileReadEvent)) },
	})
}

const ()

const relayQueueLimitMessage = "the relay stream queue limit was reached"

func (h RelayHandler) WriteFile(ctx context.Context, req *connect.Request[ownsandv1.WriteFileRequest]) (resp *connect.Response[ownsandv1.WriteFileResponse], err error) {
	m := req.Msg
	verr := validate.WriteFileRequest(m, false)
	if verr == nil {
		canonicalizeIDs(&m.OrganizationId, &m.SandboxId, &m.WriteId)
	}
	c, deadline, err := h.begin(ctx, ownsandv1connect.RelayServiceWriteFileProcedure, req.Header(), verr, m.GetOrganizationId(), m.GetSandboxId(), ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, m.GetWriteId())
	if err != nil {
		return nil, err
	}
	// The whole call, including the upload and the agent's result, must
	// finish within the request deadline of the call.
	cctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	sendClose := true
	defer func() {
		c.stream.Close(sendClose)
		if c.stream.Replaced() {
			resp, err = nil, c.writeResponseError(ctx, cctx)
		}
		h.logCall(ctx, c, err)
	}()
	frame, err := c.fileRequestFrame(m)
	if err != nil {
		return nil, err
	}
	// Reserve the exact encoded ConnectResponse wire envelope size on the
	// agent relay connection (including codec, response compression, and the
	// 5-byte envelope prefix); onWritten settles the reservation to the
	// metered wire bytes written to the agent stream.
	var frameCost int64
	var reserveDay time.Time
	if c.egressBudget != nil {
		frameCost, err = c.stream.WireEnvelopeSize(frame)
		if err != nil {
			return nil, h.S.internal(ctx, "estimate write file wire size", err)
		}
		var usedBytes, limitBytes int64
		var ok bool
		reserveDay, usedBytes, limitBytes, ok = c.egressBudget.reserve(frameCost)
		if !ok {
			h.S.Logger.WarnContext(ctx, "relay_egress_quota_exceeded",
				slog.String("organization_id", c.grant.OrgID),
				slog.String("procedure", c.procedure),
				slog.Int64("stream_bytes", 0),
				slog.Int64("frame_bytes", frameCost),
				slog.Int64("used_bytes", usedBytes),
				slog.Int64("daily_limit_bytes", limitBytes))
			return nil, errRelayEgressQuotaExceeded()
		}
	}
	var reservationSettled atomic.Bool
	var releaseReservation func()
	if c.egressBudget != nil && !reserveDay.IsZero() && frameCost > 0 {
		releaseReservation = func() {
			if reservationSettled.CompareAndSwap(false, true) {
				c.egressBudget.release(reserveDay, frameCost)
			}
		}
	}
	// Relay egress toward the agent: the WriteFile request frame leaves the
	// VPS on the agent's relay connection.
	orgID := c.grant.OrgID
	var egress func([]relay.WireWrite)
	if h.S.Usage != nil || c.egressBudget != nil {
		egress = func(writes []relay.WireWrite) {
			if c.egressBudget != nil {
				if !reserveDay.IsZero() && reservationSettled.CompareAndSwap(false, true) {
					c.egressBudget.commitWrites(reserveDay, frameCost, writes)
				} else {
					for _, write := range writes {
						h.S.relayEgress.recordIfTracked(orgID, write.At, write.Bytes)
					}
				}
			}
			if usage := h.S.Usage; usage != nil {
				byWindow := make(map[time.Time]int64)
				for _, write := range writes {
					byWindow[billing.WindowStart(write.At)] += write.Bytes
				}
				for window, n := range byWindow {
					usage.Add(orgID, ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS, window, n)
				}
			}
		}
	}
	if err := h.sendRequestWithDone(cctx, c, frame, deadline, egress, releaseReservation, 0); err != nil {
		return nil, err
	}
	for {
		f, nerr := c.stream.Next(cctx, nil)
		if nerr != nil {
			queueLimit := errors.Is(nerr, relay.ErrQueueLimit)
			if queueLimit {
				sendClose = false
			}
			if err := c.writeResponseError(ctx, cctx); err != nil {
				return nil, err
			}
			if queueLimit {
				return nil, errUnavailable(relayQueueLimitMessage)
			}
			if errors.Is(nerr, relay.ErrUnknownKind) {
				// The relay already ended the stream with an error frame.
				sendClose = false
				return nil, connect.NewError(connect.CodeUnimplemented, nerr)
			}
			if errors.Is(nerr, relay.ErrRevoked) {
				return nil, errRelayRevoked()
			}
			return nil, errUnavailable("the relay connection closed")
		}
		agentErr, ended := endFromAgent(f)
		result := f.GetFileWriteResult()
		if hook := h.afterWriteResponseDequeued.Load(); hook != nil && (ended || result != nil) {
			(*hook)(ctx, cctx)
		}
		// Recheck the call deadline and connection after dequeuing the result.
		if err := c.writeResponseError(ctx, cctx); err != nil {
			return nil, err
		}
		if ended {
			sendClose = false
			return nil, agentErr
		}
		if result == nil {
			continue
		}
		c.frames++
		c.bytes += datapath.FrameCost(f)
		// Returning credit can wait for room in the agent connection's
		// outbound queue. Bound that wait by the call deadline too.
		c.stream.Consumed(cctx, f)
		if err := c.writeResponseError(ctx, cctx); err != nil {
			return nil, err
		}
		return connect.NewResponse(result), nil
	}
}

// writeResponseError reports why a WriteFile call can no longer accept the
// agent's result or return its credit: the caller left, the call deadline
// passed or a newer connection replaced the relay connection, in that order.
//
// The call deadline is compared with the wall clock as well as through
// call.Err. A context deadline ends the context from a timer, so the timer can
// fire after the handler dequeued a result that arrived at or after the
// deadline and call.Err is still nil at that moment. Without the clock check
// the handler would count and consume that late result and answer with
// success after the absolute cutoff. The comparison uses time.Now like the
// request gate, which derives the deadline from the same clock.
func (c *relayCall) writeResponseError(caller, call context.Context) error {
	if err := caller.Err(); err != nil {
		return err
	}
	if deadline, ok := call.Deadline(); call.Err() != nil || (ok && !time.Now().Before(deadline)) {
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("the write did not finish within the call deadline"))
	}
	if c.stream.Replaced() {
		return connect.NewError(connect.CodeUnavailable, relay.ErrReplaced)
	}
	return nil
}
