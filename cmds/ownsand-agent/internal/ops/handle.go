// SPDX-License-Identifier: FSL-1.1-ALv2

package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-guest/execlog"
	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// guestStreamID is the stream_id that the agent uses on its own Serve
// streams to the guest helper; each operation has its own Serve call.
const guestStreamID = 1

type opErr struct {
	detail *ownsandv1.ErrorDetail
}

func (e *opErr) Error() string { return e.detail.GetMessage() }

func fail(code ownsandv1.ErrorCode, format string, args ...any) *opErr {
	return &opErr{detail: &ownsandv1.ErrorDetail{Code: code, Message: fmt.Sprintf(format, args...)}}
}

func asDetail(err error) *ownsandv1.ErrorDetail {
	var oe *opErr
	if errors.As(err, &oe) {
		return oe.detail
	}
	var ve *validate.Error
	if errors.As(err, &ve) {
		return ve.Detail()
	}
	var ae *datapath.AdmissionError
	if errors.As(err, &ae) {
		return ae.Detail()
	}
	return &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, Message: "internal agent error"}
}

// terminalCode reports whether an error leaves no operation to continue.
func terminalCode(code ownsandv1.ErrorCode) bool {
	switch code {
	case ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND,
		ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED,
		ownsandv1.ErrorCode_ERROR_CODE_ALREADY_EXISTS,
		ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION,
		ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT:
		return true
	}
	return false
}

// Handle serves the first request frame of a stream until the response of
// the operation ends on this stream (or the stream's context ends). It
// sends every response frame, including an error frame, to sink.
func (d *Dispatcher) Handle(ctx context.Context, req Request, sink Sink) Outcome {
	h := &handler{d: d, req: req, sink: sink}
	out, err := h.serve(ctx)
	if err != nil {
		detail := asDetail(err)
		out.Error = detail
		if !h.notTerminal {
			out.Terminal = terminalCode(detail.GetCode())
		}
		_ = sink.Send(ctx, datapath.MustNewFrame(req.Frame.GetStreamId(), req.Frame.GetSandboxId(), detail))
	}
	return out
}

type handler struct {
	d    *Dispatcher
	req  Request
	sink Sink
	// notTerminal keeps an error from releasing the grant (AttachExec
	// not_found under an EXEC grant).
	notTerminal bool
}

func (h *handler) send(ctx context.Context, payload proto.Message) error {
	return h.sink.Send(ctx, datapath.MustNewFrame(h.req.Frame.GetStreamId(), h.req.Frame.GetSandboxId(), payload))
}

func (h *handler) accepted() {
	if h.req.OnAccepted != nil {
		h.req.OnAccepted()
	}
}

func (h *handler) serve(ctx context.Context) (Outcome, error) {
	f := h.req.Frame
	if f.GetSandboxId() != h.req.SandboxID {
		return Outcome{}, fail(ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, "frame names another sandbox than the session or grant")
	}
	switch p := f.GetPayload().(type) {
	case *ownsandv1.DataFrame_ExecRequest:
		return h.exec(ctx, p.ExecRequest)
	case *ownsandv1.DataFrame_ExecAttachRequest:
		return h.attach(ctx, p.ExecAttachRequest)
	case *ownsandv1.DataFrame_FileReadRequest:
		return h.read(ctx, p.FileReadRequest)
	case *ownsandv1.DataFrame_FileWriteChunk:
		return h.write(ctx, p.FileWriteChunk)
	}
	return Outcome{}, fail(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "frame kind %s is not an operation request", f.GetKind())
}

func (h *handler) checkSandbox(sandboxID string) error {
	if sandboxID != h.req.SandboxID {
		return fail(ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, "request names another sandbox than the session or grant")
	}
	return nil
}

// checkState applies the sandbox state rule of the request.
func (h *handler) checkState(allowPaused bool) (ownsandv1.SandboxState, error) {
	state, ok := h.d.sb.State(h.req.SandboxID)
	if ok && (state == ownsandv1.SandboxState_SANDBOX_STATE_RUNNING || (allowPaused && state == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)) {
		return state, nil
	}
	return state, fail(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox is not in a state that allows this request")
}

// checkFileOpState admits a read or write only for a sandbox that can serve
// guest requests. The stored record stays RUNNING while a snapshot pause has
// not been resumed (a failed resume with a pending persistence retry), so the
// stored state alone is not enough: WithRunning also refuses an ending
// sandbox, a missing VM and a retained snapshot-paused VM, like exec admission,
// instead of letting the request wait on a guest that cannot answer.
func (h *handler) checkFileOpState(sandboxID string) error {
	if _, err := h.checkState(false); err != nil {
		return err
	}
	if !h.d.sb.WithRunning(sandboxID, func() {}) {
		return fail(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox is not in a state that allows this request")
	}
	return nil
}

func (h *handler) checkGrant(kinds []ownsandv1.RelayOperationKind, opID string) error {
	g := h.req.Grant
	if g == nil {
		return nil
	}
	for _, k := range kinds {
		if g.Kind == k {
			if g.OperationID != opID {
				return fail(ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, "request operation ID does not match the relay grant")
			}
			return nil
		}
	}
	return fail(ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, "request kind does not match the relay grant")
}

func (h *handler) checkGrantDigest(digest []byte) error {
	if g := h.req.Grant; g != nil && g.Kind != ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC {
		if !relaybinding.Equal(g.Digest, digest) {
			return fail(ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, "request digest does not match the relay grant")
		}
	}
	return nil
}

// admitLocked checks an unknown operation ID: the 30-minute memory of
// ended IDs and the admission window. The caller holds d.mu.
func (h *handler) admitLocked(id string) error {
	if _, ok := h.d.ended[id]; ok {
		return fail(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "operation expired, or the caller's clock may be behind")
	}
	return datapath.CheckOperationID(id, h.d.now())
}

func (h *handler) exec(ctx context.Context, req *ownsandv1.ExecRequest) (Outcome, error) {
	if err := validate.ExecRequest(req); err != nil {
		return Outcome{}, err
	}
	if err := h.checkSandbox(req.GetSandboxId()); err != nil {
		return Outcome{}, err
	}
	digest := relaybinding.ExecDigest(req)
	if err := h.checkGrant([]ownsandv1.RelayOperationKind{ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC}, req.GetExecId()); err != nil {
		return Outcome{}, err
	}
	if err := h.checkGrantDigest(digest); err != nil {
		return Outcome{}, err
	}
	if _, err := h.checkState(false); err != nil {
		return Outcome{}, err
	}
	d := h.d
	// Admission and the start of a sandbox end are ordered by the sandbox
	// manager: while a sandbox is ending, WithRunning does not call the
	// function, so an exec cannot register after SandboxEnded took its
	// snapshot of the execs and then wait for a guest that never comes back.
	var (
		op       *execOp
		existing bool
		admitErr error
	)
	if !d.sb.WithRunning(req.GetSandboxId(), func() { op, existing, admitErr = h.admitExec(req, digest) }) {
		return Outcome{}, fail(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox is not in a state that allows this request")
	}
	if admitErr != nil {
		return Outcome{}, admitErr
	}
	if !existing {
		d.startExecPersistence()
		// admitExec counted this worker before releasing d.mu. It waits for
		// the shared write result independently of the request's context so
		// disconnecting a request does not abandon the registered exec.
		go func() {
			defer d.wg.Done()
			defer op.cancel()
			<-op.recorded
			if op.recordErr != nil {
				return
			}
			d.logger.Info("exec accepted", "exec_id", req.GetExecId(), "sandbox_id", req.GetSandboxId())
			d.sb.Touch(req.GetSandboxId())
			d.forwardExec(op.ctx, op, req)
		}()
	}
	// A retry of the same request attaches from offset zero.
	return h.streamRecordedExec(ctx, op, 0, 0, false)
}

// admitExec registers a new exec or finds the record of a retry. It runs
// inside Sandboxes.WithRunning, so it takes d.mu below the sandbox manager's
// lock and must not call the sandbox manager. existing is true when op is the
// record of an earlier request with the same digest. A new exec is counted in
// d.wg here, under d.mu, so that Close, which sets d.closed under d.mu before
// it waits, either refuses the exec or waits for its worker. The caller
// starts the worker whenever it gets a new op and no error.
func (h *handler) admitExec(req *ownsandv1.ExecRequest, digest []byte) (op *execOp, existing bool, err error) {
	d := h.d
	d.mu.Lock()
	defer d.mu.Unlock()
	if op, known := d.execs[req.GetExecId()]; known {
		if !bytes.Equal(op.digest, digest) {
			return nil, false, fail(ownsandv1.ErrorCode_ERROR_CODE_ALREADY_EXISTS, "exec_id is already used by another request")
		}
		return op, true, nil
	}
	if lost, ok := d.lost[req.GetExecId()]; ok {
		if !bytes.Equal(lost.Digest, digest) {
			return nil, false, fail(ownsandv1.ErrorCode_ERROR_CODE_ALREADY_EXISTS, "exec_id is already used by another request")
		}
		return nil, false, fail(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "the exec result is no longer kept; its outcome is unknown")
	}
	if err := h.admitLocked(req.GetExecId()); err != nil {
		return nil, false, err
	}
	if d.closed {
		return nil, false, fail(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "agent is shutting down")
	}
	if d.persistFenced {
		return nil, false, fail(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "agent could not record the exec")
	}
	sandboxID := req.GetSandboxId()
	held := 0
	var oldestID string
	var oldestEnd time.Time
	for id, op := range d.execs {
		if op.sandboxID != sandboxID || !op.evictedAt.IsZero() {
			continue
		}
		held++
		if _, pending := d.pendingExecs[id]; pending {
			continue
		}
		if end := op.log.EndTime(); !end.IsZero() && (oldestID == "" || end.Before(oldestEnd)) {
			oldestID, oldestEnd = id, end
		}
	}
	var evictedID string
	if held >= d.maxHeldExecs {
		now := d.now()
		if oldestID == "" {
			d.logCapacityRejectionLocked(d.execRejections, sandboxID, now, d.maxHeldExecs, "exec rejected at sandbox capacity")
			return nil, false, fail(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "agent exec capacity for this sandbox reached")
		}
		evictedID = oldestID
		d.execs[evictedID].evictedAt = now
	}

	execCtx, cancel := context.WithCancel(d.ctx)
	op = &execOp{
		sandboxID: sandboxID,
		digest:    digest,
		idTime:    idTime(req.GetExecId()),
		log:       execlog.New(req.GetExecId(), execlog.KeptOutputBytes),
		recorded:  make(chan struct{}),
		ctx:       execCtx,
		cancel:    cancel,
	}
	d.execs[req.GetExecId()] = op
	d.pendingExecs[req.GetExecId()] = pendingExec{op: op, evictedID: evictedID}
	d.wg.Add(1)
	return op, false, nil
}

func (h *handler) attach(ctx context.Context, req *ownsandv1.AttachExecRequest) (Outcome, error) {
	if err := validate.AttachExecRequest(req); err != nil {
		return Outcome{}, err
	}
	if err := h.checkSandbox(req.GetSandboxId()); err != nil {
		return Outcome{}, err
	}
	if err := h.checkGrant([]ownsandv1.RelayOperationKind{
		ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC,
	}, req.GetExecId()); err != nil {
		return Outcome{}, err
	}
	if _, err := h.checkState(true); err != nil {
		return Outcome{}, err
	}
	d := h.d
	d.mu.Lock()
	op, ok := d.execs[req.GetExecId()]
	d.mu.Unlock()
	if !ok || op.sandboxID != req.GetSandboxId() {
		if h.req.Grant != nil && h.req.Grant.Kind == ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC {
			// The caller may follow with the identical ExecRequest.
			h.notTerminal = true
		}
		return Outcome{}, fail(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "exec is unknown or its result is no longer kept")
	}
	if err := h.checkGrantDigest(op.digest); err != nil {
		return Outcome{}, err
	}
	return h.streamRecordedExec(ctx, op, req.GetStdoutOffset(), req.GetStderrOffset(), true)
}

func (h *handler) streamRecordedExec(ctx context.Context, op *execOp, stdoutOff, stderrOff int64, allowPaused bool) (Outcome, error) {
	if h.req.OnAccepted == nil {
		select {
		case <-op.recorded:
		case <-ctx.Done():
			return Outcome{}, nil
		}
	} else {
		// A relay request must report durable acceptance even after its
		// stream closes, so the relay can release the used grant at exec end.
		<-op.recorded
	}
	if op.recordErr != nil {
		return Outcome{}, fail(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "agent could not record the exec")
	}
	h.accepted()
	if ctx.Err() != nil {
		return Outcome{}, nil
	}
	paused := false
	if allowPaused {
		state, _ := h.d.sb.State(op.sandboxID)
		paused = state == ownsandv1.SandboxState_SANDBOX_STATE_PAUSED
	}
	return h.streamExec(ctx, op, stdoutOff, stderrOff, paused)
}

// streamExec sends the event sequence of op from the offsets. On a paused
// sandbox it replays the available events and sends Paused if the exec
// has not ended.
func (h *handler) streamExec(ctx context.Context, op *execOp, stdoutOff, stderrOff int64, paused bool) (Outcome, error) {
	c := op.log.Cursor(stdoutOff, stderrOff)
	started := false
	for {
		var ev *ownsandv1.ExecEvent
		if paused {
			var changed <-chan struct{}
			ev, changed = c.TryNext()
			if ev == nil && changed != nil {
				if !started {
					// The exec is admitted, but the guest start is pending.
					// Send Started on this stream so a later attach can
					// replay the timestamp that the guest reports.
					start := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{
						Started: &ownsandv1.ExecStarted{ExecId: op.log.ExecID()},
					}}
					if err := h.send(ctx, start); err != nil {
						return Outcome{}, nil
					}
				}
				ev = &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Paused{Paused: &ownsandv1.ExecPaused{}}}
				return Outcome{}, h.send(ctx, ev)
			}
			if ev == nil {
				return Outcome{Finished: true}, nil
			}
			started = started || ev.GetStarted() != nil
		} else {
			var err error
			ev, err = c.Next(ctx, KeepaliveInterval)
			if errors.Is(err, io.EOF) {
				return Outcome{Finished: true}, nil
			}
			if err != nil {
				return Outcome{}, nil
			}
		}
		if err := h.send(ctx, ev); err != nil {
			return Outcome{}, nil
		}
		if execlog.IsFinal(ev) {
			return Outcome{Finished: true}, nil
		}
	}
}

// forwardExec runs the exec in the guest helper and applies its events to
// the exec log. It attaches again from the kept offsets after a guest
// connection loss.
//
// The command starts at most once, because the helper deduplicates the start
// request by exec ID: a repeated start request attaches to the existing exec
// from offset zero, and the exec log ignores the bytes that it already holds.
// So every attempt sends the start request again until the helper has shown
// that it registered the exec, that is, until a stream delivered any exec
// event (execOp.guestRegistered). A failure before that point (a failed dial,
// a failed send, a lost response) cannot tell whether the helper received the
// request, and an attach would end the exec with NOT_FOUND when it did not.
// After the helper showed the exec, every later attempt is an attach from the
// kept offsets. An attach to an exec that the helper does not know ends the
// exec with a failure and never starts the command.
//
// The helper deduplicates only for a limited time: it forgets an exec, and
// its admission record, execlog.Retention after the exec ended. A start
// request that arrives after that time could start the command a second time.
// So the repeated start requests stop execStartRetryWindow after the first
// attempt, and the exec ends with a failure. The first attempt is not later
// than the first start of the command, so the helper still holds its record
// for every repeated request inside the window.
func (d *Dispatcher) forwardExec(ctx context.Context, op *execOp, req *ownsandv1.ExecRequest) {
	logger := d.logger.With("exec_id", req.GetExecId(), "sandbox_id", op.sandboxID)
	firstAttempt := d.now()
	for attempt := 0; ; attempt++ {
		if op.log.Final() != nil || ctx.Err() != nil {
			return
		}
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			if !op.guestRegistered.Load() && d.now().Sub(firstAttempt) >= execStartRetryWindow {
				logger.Warn("guest never showed the exec; ending it instead of sending the start request after the helper may have forgotten it", "attempt", attempt, "window", execStartRetryWindow)
				d.sb.Touch(op.sandboxID)
				op.log.Finish(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Failed{Failed: &ownsandv1.ExecFailed{
					Reason:  ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER,
					Message: "guest helper did not show the exec in time; the outcome of the command is unknown",
				}}}, d.now())
				return
			}
		}
		guest, ok := d.sb.Guest(op.sandboxID)
		if !ok {
			continue
		}
		registered := op.guestRegistered.Load()
		var first *ownsandv1.DataFrame
		if !registered {
			first = datapath.MustNewFrame(guestStreamID, op.sandboxID, req)
		} else {
			so, se := op.log.Offsets()
			first = datapath.MustNewFrame(guestStreamID, op.sandboxID, &ownsandv1.AttachExecRequest{
				OrganizationId: req.GetOrganizationId(), SandboxId: op.sandboxID, ExecId: req.GetExecId(),
				StdoutOffset: so, StderrOffset: se,
			})
		}
		done, err := d.runGuestExec(ctx, func(ctx context.Context) guestStream {
			return guest.Serve(ctx)
		}, first, op)
		if done {
			logger.Info("exec ended in the guest")
			return
		}
		if err != nil && ctx.Err() == nil {
			if registered {
				logger.Warn("guest exec stream lost; attaching again", "error", err, "attempt", attempt)
			} else {
				logger.Warn("guest exec stream lost before the guest showed the exec; sending the start request again", "error", err, "attempt", attempt)
			}
		}
	}
}

type guestStream interface {
	Send(*ownsandv1.ServeRequest) error
	Receive() (*ownsandv1.ServeResponse, error)
	CloseResponse() error
}

func (d *Dispatcher) runGuestExec(ctx context.Context, open func(context.Context) guestStream, first *ownsandv1.DataFrame, op *execOp) (bool, error) {
	// Release this stream's request-close callback when the attempt ends.
	attemptCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := open(attemptCtx)
	defer s.CloseResponse()
	if err := s.Send(&ownsandv1.ServeRequest{Frame: first}); err != nil {
		if !errors.Is(err, io.EOF) {
			return false, err
		}
		// Connect reports a failed call as io.EOF from Send and keeps the
		// real error for Receive, so the caller can tell a failed dial from
		// a lost response. Receive below returns that error, or a response
		// that still arrived.
	}
	for {
		resp, err := s.Receive()
		if err != nil {
			if guestclient.IsResponseTooLarge(err) {
				rejection := d.rejectGuestReceiveLimit(ctx, op.sandboxID, op.log.ExecID())
				d.finishGuestExec(op, guestExecFailed(rejection.Error()))
				return true, nil
			}
			return false, err
		}
		f := resp.GetFrame()
		var event *ownsandv1.ExecEvent
		switch p := f.GetPayload().(type) {
		case *ownsandv1.DataFrame_ExecEvent:
			// Any exec event proves that the helper registered the exec, so
			// the next attempt attaches instead of sending the start request.
			if op != nil {
				op.guestRegistered.Store(true)
			}
			event = p.ExecEvent
			if failed := event.GetFailed(); failed != nil {
				failed.Message = boundedGuestMessage(failed.GetMessage())
			}
		case *ownsandv1.DataFrame_Error:
			// The guest rejected the request or no longer knows the exec.
			event = guestExecFailed("guest helper: " + boundedGuestMessage(p.Error.GetMessage()))
		default:
			continue
		}
		// An attach can replay this event on any stream. Allow for the
		// largest encoded stream ID before admitting it to the log.
		frame := datapath.MustNewFrame(math.MaxUint64, op.sandboxID, event)
		if err := d.checkGuestFrame(ctx, op.log.ExecID(), frame); err != nil {
			event = guestExecFailed(err.Error())
		}
		if !execlog.IsFinal(event) {
			if event.GetKeepalive() == nil {
				op.log.Apply(event, d.now())
			}
			continue
		}
		d.finishGuestExec(op, event)
		return true, nil
	}
}

func (d *Dispatcher) finishGuestExec(op *execOp, event *ownsandv1.ExecEvent) {
	// Tick uses the exec log to decide whether idle expiry can proceed.
	// Renew the deadline before making the final event visible.
	d.sb.Touch(op.sandboxID)
	op.log.Finish(event, d.now())
}

// fileOpFor returns the record of a read or write and registers a new one
// after the admission checks. digest is the digest of the request, or nil
// for a write continuation without bound fields. An idle record whose
// retention elapsed is expired instead of reused, even when no sweep has
// moved it to ended memory yet. The caller updates lastUse when the call
// ends.
func (h *handler) fileOpFor(m map[string]*fileOp, id, sandboxID string, digest []byte, mayCreate bool) (*fileOp, error) {
	d := h.d
	d.mu.Lock()
	defer d.mu.Unlock()
	if op, ok := m[id]; ok {
		if op.sandboxID != sandboxID {
			return nil, fail(ownsandv1.ErrorCode_ERROR_CODE_ALREADY_EXISTS, "operation ID is already used by another sandbox")
		}
		if digest != nil && !bytes.Equal(op.digest, digest) {
			return nil, fail(ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED, "request does not match the recorded operation")
		}
		if err := h.checkGrantDigest(op.digest); err != nil {
			return nil, err
		}
		now := d.now()
		if op.open == 0 && now.Sub(op.lastUse) >= fileOpRetention {
			d.forgetFileOpLocked(m, id, now)
			return nil, fail(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "operation expired, or the caller's clock may be behind")
		}
		op.open++
		return op, nil
	}
	if !mayCreate {
		if _, ok := d.ended[id]; ok {
			return nil, fail(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "operation expired, or the caller's clock may be behind")
		}
		return nil, fail(ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "unknown operation; the first call must carry the path and the binding salt")
	}
	if err := h.checkGrantDigest(digest); err != nil {
		return nil, err
	}
	if err := h.admitLocked(id); err != nil {
		return nil, err
	}
	now := d.now()
	if err := d.makeRoomForFileOpLocked(sandboxID, now); err != nil {
		return nil, err
	}
	op := &fileOp{sandboxID: sandboxID, digest: digest, lastUse: now, open: 1}
	m[id] = op
	return op, nil
}

// makeRoomForFileOpLocked applies the shared read and write record limit.
func (d *Dispatcher) makeRoomForFileOpLocked(sandboxID string, now time.Time) error {
	held := 0
	var oldestID string
	var oldestUse time.Time
	var oldestKind fileOpKind
	var oldestRecords map[string]*fileOp
	for _, group := range [...]struct {
		kind    fileOpKind
		records map[string]*fileOp
	}{
		{fileOpRead, d.reads},
		{fileOpWrite, d.writes},
	} {
		for id, op := range group.records {
			if op.sandboxID != sandboxID {
				continue
			}
			held++
			if op.open == 0 && (oldestID == "" || op.lastUse.Before(oldestUse)) {
				oldestID, oldestUse = id, op.lastUse
				oldestKind, oldestRecords = group.kind, group.records
			}
		}
	}
	if held < d.maxHeldFileOps {
		return nil
	}
	if oldestID == "" {
		d.logCapacityRejectionLocked(d.fileOpRejections, sandboxID, now, d.maxHeldFileOps, "file operation rejected at sandbox capacity")
		return fail(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "agent file operation capacity for this sandbox reached")
	}
	d.forgetFileOpLocked(oldestRecords, oldestID, now)
	d.logger.Debug("evicted idle file operation at sandbox capacity", "sandbox_id", sandboxID,
		"operation_id", oldestID, "kind", string(oldestKind))
	return nil
}

// releaseFileOp ends one call of a read or write. A call that the guest
// answered with not_found is a failed retry of an expired or unknown
// operation and does not extend the record's lifetime; otherwise the guest
// counts this call end too, including a call whose stream ended early.
func (d *Dispatcher) releaseFileOp(op *fileOp, extend bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	op.open--
	if extend {
		op.lastUse = d.now()
	}
}

func (h *handler) read(ctx context.Context, req *ownsandv1.ReadFileRequest) (Outcome, error) {
	if err := validate.ReadFileRequest(req); err != nil {
		return Outcome{}, err
	}
	if err := h.checkSandbox(req.GetSandboxId()); err != nil {
		return Outcome{}, err
	}
	// Spellings of one UUID name one read and its snapshot. The record, the
	// digest and the guest helper use the ID as text, so use the lowercase
	// text that the control plane forwards on the relay.
	if id := strings.ToLower(req.GetReadId()); id != req.GetReadId() {
		req = proto.Clone(req).(*ownsandv1.ReadFileRequest)
		req.ReadId = id
	}
	if err := h.checkGrant([]ownsandv1.RelayOperationKind{ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE}, req.GetReadId()); err != nil {
		return Outcome{}, err
	}
	if err := h.checkFileOpState(req.GetSandboxId()); err != nil {
		return Outcome{}, err
	}
	guest, ok := h.d.sb.Guest(req.GetSandboxId())
	if !ok {
		return Outcome{}, fail(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "guest helper is not reachable")
	}
	op, err := h.fileOpFor(h.d.reads, req.GetReadId(), req.GetSandboxId(), relaybinding.ReadFileDigest(req), true)
	if err != nil {
		return Outcome{}, err
	}
	extend := true
	defer func() { h.d.releaseFileOp(op, extend) }()
	h.d.sb.TouchFile(req.GetSandboxId())
	defer h.d.sb.TouchFile(req.GetSandboxId())
	h.accepted()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := guest.Serve(ctx)
	defer s.CloseResponse()
	if err := s.Send(&ownsandv1.ServeRequest{Frame: datapath.MustNewFrame(guestStreamID, req.GetSandboxId(), req)}); err != nil {
		return Outcome{}, guestError(err)
	}
	for {
		resp, err := s.Receive()
		if err != nil {
			return Outcome{}, h.guestFileReceiveError(ctx, req.GetReadId(), err)
		}
		switch p := resp.GetFrame().GetPayload().(type) {
		case *ownsandv1.DataFrame_FileReadEvent:
			frame, err := h.guestFrame(ctx, req.GetReadId(), p.FileReadEvent)
			if err != nil {
				return Outcome{}, err
			}
			if err := h.sink.Send(ctx, frame); err != nil {
				return Outcome{}, nil
			}
			if p.FileReadEvent.GetEnd() != nil {
				return Outcome{Finished: true}, nil
			}
		case *ownsandv1.DataFrame_Error:
			if p.Error.GetCode() == ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
				extend = false
			}
			return Outcome{}, h.guestFileError(ctx, req.GetReadId(), p.Error)
		}
	}
}

func (h *handler) write(ctx context.Context, req *ownsandv1.WriteFileRequest) (Outcome, error) {
	if err := h.checkSandbox(req.GetSandboxId()); err != nil {
		return Outcome{}, err
	}
	// Spellings of one UUID name one write. As in read, the record, the
	// digest and the guest helper use the lowercase text, so a retry or a
	// continuation in the other case reaches the same write and staging file.
	writeID := req.GetWriteId()
	if id := strings.ToLower(writeID); id != writeID {
		req = proto.Clone(req).(*ownsandv1.WriteFileRequest)
		req.WriteId = id
	}
	if err := h.checkGrant([]ownsandv1.RelayOperationKind{ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE}, req.GetWriteId()); err != nil {
		return Outcome{}, err
	}
	bound := req.GetPath() != "" || len(req.GetBindingSalt()) > 0
	if err := validate.WriteFileRequest(req, false); err != nil {
		return Outcome{}, err
	}
	if err := h.checkFileOpState(req.GetSandboxId()); err != nil {
		return Outcome{}, err
	}
	guest, ok := h.d.sb.Guest(req.GetSandboxId())
	if !ok {
		return Outcome{}, fail(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "guest helper is not reachable")
	}
	var digest []byte
	if bound {
		digest = relaybinding.WriteFileDigest(req)
	}
	op, err := h.fileOpFor(h.d.writes, req.GetWriteId(), req.GetSandboxId(), digest, bound)
	if err != nil {
		return Outcome{}, err
	}
	extend := true
	defer func() { h.d.releaseFileOp(op, extend) }()
	h.d.sb.TouchFile(req.GetSandboxId())
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := guest.Serve(ctx)
	defer s.CloseResponse()
	if err := s.Send(&ownsandv1.ServeRequest{Frame: datapath.MustNewFrame(guestStreamID, req.GetSandboxId(), req)}); err != nil {
		return Outcome{}, guestError(err)
	}
	for {
		resp, err := s.Receive()
		if err != nil {
			return Outcome{}, h.guestFileReceiveError(ctx, req.GetWriteId(), err)
		}
		switch p := resp.GetFrame().GetPayload().(type) {
		case *ownsandv1.DataFrame_FileWriteResult:
			frame, err := h.guestFrame(ctx, req.GetWriteId(), p.FileWriteResult)
			if err != nil {
				return Outcome{}, err
			}
			// The acknowledgement echoes the text of this request, which the
			// SDKs compare with what they sent. The guest helper only saw the
			// lowercase text, and can return a result that it retained.
			p.FileWriteResult.WriteId = writeID
			if err := h.d.checkGuestFrame(ctx, req.GetWriteId(), frame); err != nil {
				return Outcome{}, err
			}
			finished := p.FileWriteResult.GetFinished()
			if finished {
				h.d.sb.TouchFile(req.GetSandboxId())
			}
			if err := h.sink.Send(ctx, frame); err != nil {
				return Outcome{}, nil
			}
			return Outcome{Finished: finished}, nil
		case *ownsandv1.DataFrame_Error:
			if p.Error.GetCode() == ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
				extend = false
			}
			return Outcome{}, h.guestFileError(ctx, req.GetWriteId(), p.Error)
		}
	}
}

func guestError(err error) error {
	if connect.CodeOf(err) == connect.CodeCanceled || errors.Is(err, context.Canceled) {
		return fail(ownsandv1.ErrorCode_ERROR_CODE_CANCELED, "request canceled")
	}
	return fail(ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE, "guest helper is not reachable")
}
