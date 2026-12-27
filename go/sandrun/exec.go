// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// ExecEventKind is the kind of an exec event that the SDK reports.
// Keepalive events and the started event that a continuation repeats never
// reach the caller.
type ExecEventKind int

const (
	ExecEventStarted ExecEventKind = iota + 1
	ExecEventStdout
	ExecEventStderr
	// ExecEventOutputTruncated reports output that the caller did not
	// receive: the server no longer keeps it (an output_truncated event) or
	// a stream skipped it. The result is then marked incomplete.
	ExecEventOutputTruncated
)

// String returns the stable identifier of k.
func (k ExecEventKind) String() string {
	switch k {
	case ExecEventStarted:
		return "started"
	case ExecEventStdout:
		return "stdout"
	case ExecEventStderr:
		return "stderr"
	case ExecEventOutputTruncated:
		return "output_truncated"
	}
	return fmt.Sprintf("ExecEventKind(%d)", int(k))
}

// ByteRange is the half-open byte range [From, To) of an output stream.
type ByteRange struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// Empty reports whether the range holds no byte.
func (r ByteRange) Empty() bool { return r.To <= r.From }

// ExecEvent is one exec event.
type ExecEvent struct {
	Kind   ExecEventKind
	ExecID string
	// Offset and Data of a stdout or stderr chunk. Data is guest content:
	// never log it.
	Offset int64
	Data   []byte
	// MissingStdout and MissingStderr of an output_truncated event.
	MissingStdout ByteRange
	MissingStderr ByteRange
}

// ExecResultKind is the kind of an exec result.
type ExecResultKind int

const (
	// ExecResultExited: the command ended with an exit code or a signal.
	ExecResultExited ExecResultKind = iota + 1
	// ExecResultFailed: the command could not start.
	ExecResultFailed
	// ExecResultSandboxEnded: the sandbox ended before the exec result.
	ExecResultSandboxEnded
)

// String returns the stable identifier of k.
func (k ExecResultKind) String() string {
	switch k {
	case ExecResultExited:
		return "exited"
	case ExecResultFailed:
		return "failed"
	case ExecResultSandboxEnded:
		return "sandbox_ended"
	}
	return fmt.Sprintf("ExecResultKind(%d)", int(k))
}

// ExecResult is the final result of an exec.
type ExecResult struct {
	ExecID string
	Kind   ExecResultKind
	// ExitCode or Signal is set for ExecResultExited.
	ExitCode *int64
	Signal   *int32
	// TimedOut is true when the exec timeout stopped the command.
	TimedOut bool
	// FailureReason and FailureMessage are set for ExecResultFailed.
	FailureReason  sandrunv1.ExecFailureReason
	FailureMessage string
	// SandboxEndReason is the OwnSand end reason of ExecResultSandboxEnded.
	SandboxEndReason string
	// Incomplete is true when output was lost; the output that the caller
	// received is not the complete output.
	Incomplete bool
	// StdoutOffset and StderrOffset are the offsets after the last byte
	// that the caller received.
	StdoutOffset int64
	StderrOffset int64
}

// ExecParams describes a command.
type ExecParams struct {
	OrganizationID string
	DevSessionID   string
	// ExecID is the exec_id (a UUID v7). Empty generates one.
	ExecID string
	// Command is the argument array; the first element is the program.
	Command []string
	// Env is added to the command's environment. Never logged.
	Env map[string]string
	// WorkingDirectory is an absolute guest path or a path relative to the
	// workspace path. Empty means the workspace path.
	WorkingDirectory string
	// Timeout specifies how long the command can run. Zero means no timeout.
	// Exec rejects negative values.
	Timeout time.Duration
	// OnEvent receives the events in order. An error from it ends the
	// stream (the command keeps running in the guest) and Exec returns that
	// error inside an *ExecStreamError.
	OnEvent func(ExecEvent) error
}

// AttachParams describes a continuation of an exec from given offsets.
type AttachParams struct {
	OrganizationID string
	DevSessionID   string
	ExecID         string
	StdoutOffset   int64
	StderrOffset   int64
	OnEvent        func(ExecEvent) error
}

// ExecStreamError reports that the SDK could not deliver the result of an
// exec whose request it sent: ctx ended, OnEvent failed, the server
// rejected a continuation, or transient failures lasted longer than the
// retry budget or streams ended repeatedly without command progress. The
// command may still run in the guest. StdoutOffset and StderrOffset tell a
// later AttachExec where to continue.
type ExecStreamError struct {
	ExecID       string
	StdoutOffset int64
	StderrOffset int64
	// Started is true when the SDK accepted the started event.
	Started bool
	// OutcomeUnknown is true when the server does not know the exec
	// (AttachDevSessionExec returned not_found) and the SDK cannot tell
	// whether it ran.
	OutcomeUnknown bool
	Err            error
}

func (e *ExecStreamError) Error() string {
	msg := "sandrun: exec stream ended before the result for exec " + e.ExecID
	if e.OutcomeUnknown {
		msg += " (outcome unknown)"
	}
	if e.Err != nil {
		msg += ": " + e.Err.Error()
	}
	return msg
}

func (e *ExecStreamError) Unwrap() error { return e.Err }

// Exec runs a command in a running dev session and reports its events to
// p.OnEvent. The SDK generates the exec_id when p.ExecID is empty, never
// sends ExecDevSession twice, and continues with AttachDevSessionExec from
// the last offsets after each stream end without a final event. The server
// ends each stream before 14 minutes. Transient failures and short clean
// ends without command progress start a bounded recovery window with
// exponential backoff. A clean end after command progress or a healthy idle
// stream continues immediately. Output that the continuation can no longer
// read is reported with an ExecEventOutputTruncated event and marks the
// result incomplete.
//
// For stdout and stderr, a nil callback or a nil return from the callback
// acknowledges the entire data range. If the callback returns an error, the
// ExecStreamError offset for that stream points to the first byte offered
// to the callback. AttachExec can replay that range while it is retained.
// A sink that saves a prefix before returning an error can receive that
// prefix again. To avoid duplicate writes, use atomic chunk writes or track
// durable bytes by stream and offset.
//
// After each successful receive, the SDK checks the caller context before
// handling the event. If the context has ended, or an event arrives at or
// after the context's absolute deadline before the context reports the
// expiry, the SDK discards the event, closes the stream and returns an
// *ExecStreamError with the last accepted offsets. It wraps
// [context.DeadlineExceeded] for a deadline.
// During recovery, the SDK also discards events received at or after the
// recovery deadline. An event received before the deadline is passed to
// the callbacks as usual. Command progress clears the deadline for the stream.
//
// The SDK also checks the caller context before it sends each continuation
// request, and the retry backoff ends at the caller's absolute deadline. If
// the context has ended, or the deadline has passed before the context
// reports the expiry, the SDK sends no request and returns an
// *ExecStreamError with the last accepted offsets. A terminal status that
// ends the initial response at or after the deadline gets the same error,
// while a timely status stays unchanged.
//
// If the caller context ends while the callback accepts an inferred gap,
// the stream stops before delivering the chunk that revealed the gap.
// The ExecStreamError offset for that stream points to the start of the
// chunk so a later AttachExec can replay it.
//
// If credential acquisition fails before the first request, Exec returns
// that error with its cause and sends no start or attach request. Exec also
// returns a terminal server status before the first event unchanged.
// Later stream failures return an *ExecStreamError.
//
// Exec returns an invalid_argument error at once, before it acquires a
// credential, sends a request or calls p.OnEvent, if p.OrganizationID,
// p.DevSessionID, p.ExecID, p.WorkingDirectory, a command argument or an
// environment variable name or value is not valid UTF-8. The message names
// the field and never contains the value.
func (c *Client) Exec(ctx context.Context, p ExecParams) (*ExecResult, error) {
	if len(p.Command) == 0 {
		return nil, localError(connect.CodeInvalidArgument, errors.New("sandrun: exec needs a command"))
	}
	if p.Timeout < 0 {
		return nil, localError(connect.CodeInvalidArgument, errors.New("sandrun: exec timeout must be nonnegative"))
	}
	if err := validateExecUTF8(p); err != nil {
		return nil, err
	}
	execID := p.ExecID
	if execID == "" {
		id, err := uuidv7.NewString()
		if err != nil {
			return nil, err
		}
		execID = id
	}
	req := &sandrunv1.ExecDevSessionRequest{
		OrganizationId:   p.OrganizationID,
		DevSessionId:     p.DevSessionID,
		ExecId:           execID,
		Command:          p.Command,
		Env:              p.Env,
		WorkingDirectory: p.WorkingDirectory,
	}
	if p.Timeout > 0 {
		req.Timeout = durationpb.New(p.Timeout)
	}
	op := &execOp{c: c, org: p.OrganizationID, session: p.DevSessionID, execID: execID, onEvent: p.OnEvent, start: req}
	return op.run(ctx)
}

// AttachExec continues the event stream of an exec from the given offsets,
// with the same continuation rules as Exec. It suppresses the callback for
// the started event.
//
// AttachExec returns an invalid_argument error at once, before it acquires a
// credential, sends a request or calls p.OnEvent, if p.OrganizationID,
// p.DevSessionID or p.ExecID is not valid UTF-8.
//
// The callback acknowledges stdout and stderr chunks and inferred gaps as
// described in [Client.Exec]. A callback error returns an *ExecStreamError
// with the offset of the first byte in the rejected range, which a later
// AttachExec can replay.
func (c *Client) AttachExec(ctx context.Context, p AttachParams) (*ExecResult, error) {
	for _, f := range []struct{ field, value string }{
		{"organization ID", p.OrganizationID},
		{"dev session ID", p.DevSessionID},
		{"exec ID", p.ExecID},
	} {
		if err := requireValidUTF8(f.field, f.value); err != nil {
			return nil, err
		}
	}
	op := &execOp{
		c: c, org: p.OrganizationID, session: p.DevSessionID, execID: p.ExecID, onEvent: p.OnEvent,
		stdout: p.StdoutOffset, stderr: p.StderrOffset, suppressStarted: true,
	}
	return op.run(ctx)
}

// validateExecUTF8 rejects the Exec parameters that the protobuf codec cannot
// marshal. The codec reports invalid UTF-8 in a string field as a retryable
// internal error, so without this check Exec would fail after it acquired a
// credential and attempted the request. The errors never contain the values,
// which can hold secrets.
func validateExecUTF8(p ExecParams) error {
	for _, f := range []struct{ field, value string }{
		{"organization ID", p.OrganizationID},
		{"dev session ID", p.DevSessionID},
		{"exec ID", p.ExecID},
		{"working directory", p.WorkingDirectory},
	} {
		if err := requireValidUTF8(f.field, f.value); err != nil {
			return err
		}
	}
	for i, arg := range p.Command {
		if err := requireValidUTF8(fmt.Sprintf("command argument %d", i), arg); err != nil {
			return err
		}
	}
	for name, value := range p.Env {
		if err := requireValidUTF8("environment variable name", name); err != nil {
			return err
		}
		if err := requireValidUTF8("environment variable value", value); err != nil {
			return err
		}
	}
	return nil
}

type execOp struct {
	c                   *Client
	org, session        string
	execID              string
	onEvent             func(ExecEvent) error
	start               *sandrunv1.ExecDevSessionRequest // nil after the first call
	stdout, stderr      int64
	started, incomplete bool
	suppressStarted     bool
}

func (o *execOp) emit(ev ExecEvent) error {
	if o.onEvent == nil {
		return nil
	}
	ev.ExecID = o.execID
	if err := o.onEvent(ev); err != nil {
		return &handlerError{err: err}
	}
	return nil
}

func (o *execOp) streamErr(err error, unknown bool) error {
	var he *handlerError
	if errors.As(err, &he) {
		err = he.err
	}
	return &ExecStreamError{
		ExecID: o.execID, StdoutOffset: o.stdout, StderrOffset: o.stderr,
		Started: o.started, OutcomeUnknown: unknown, Err: err,
	}
}

// eventStream is the common shape of the exec and attach streams.
type eventStream interface {
	Receive() bool
	Err() error
	Close() error
	event() *sandrunv1.DevSessionExecEvent
}

type execStream struct {
	*connect.ServerStreamForClient[sandrunv1.ExecDevSessionResponse]
}

func (s execStream) event() *sandrunv1.DevSessionExecEvent { return s.Msg().GetEvent() }

type attachStream struct {
	*connect.ServerStreamForClient[sandrunv1.AttachDevSessionExecResponse]
}

func (s attachStream) event() *sandrunv1.DevSessionExecEvent { return s.Msg().GetEvent() }

func (o *execOp) run(ctx context.Context) (*ExecResult, error) {
	bo := backoff{min: o.c.timing.backoffMin, max: o.c.timing.backoffMax}
	var retryDeadline time.Time
	var retryErr error
	for attempt := 1; ; attempt++ {
		// A continuation must not start after the caller's absolute deadline,
		// even when the context timer has not published the expiry yet.
		// ctx.Err() alone would let the next attach request go out after the
		// backoff or after a rotated stream.
		if attempt > 1 {
			if err := contextEnded(ctx); err != nil {
				return nil, o.streamErr(err, false)
			}
		}
		a := o.receive(ctx, retryDeadline)
		if a.result != nil {
			return a.result, nil
		}
		if a.eventErr != nil {
			return nil, o.streamErr(a.eventErr, false)
		}
		if o.start != nil {
			// A credential failure means that no request was sent. Report it with
			// its original cause even if the caller context also ended during the
			// lookup, because there is no exec to attach to.
			var credentialErr *streamCredentialError
			if errors.As(a.err, &credentialErr) {
				return nil, credentialErr.err
			}
			// A status decoded after the caller stopped waiting is not a timely
			// answer to the initial request. Report the caller's cancellation with
			// the exec ID so the caller can attach, instead of the bare status.
			// A status that completes at or after the absolute deadline counts
			// even when the context has not reported the expiry yet.
			if err := contextEnded(ctx); err != nil {
				return nil, o.streamErr(err, false)
			}
			if a.err != nil && !a.received {
				if connect.IsWireError(a.err) && connect.CodeOf(a.err) != connect.CodeUnavailable {
					return nil, a.err
				}
			}
			o.start = nil
		}
		if err := contextEnded(ctx); err != nil {
			return nil, o.streamErr(err, false)
		}
		if a.expired {
			if retryErr == nil {
				retryErr = errors.New("the exec streams ended repeatedly without command progress")
			}
			return nil, o.streamErr(retryErr, false)
		}
		if a.err != nil && !transient(ctx, a.err) {
			unknown := connect.CodeOf(a.err) == connect.CodeNotFound && !o.started
			return nil, o.streamErr(a.err, unknown)
		}
		rotated := a.err == nil && (a.progressed || a.healthyIdle)
		if a.progressed || rotated {
			retryDeadline = time.Time{}
			retryErr = nil
			bo.reset()
		}
		if rotated {
			o.c.logger.DebugContext(ctx, "sandrun exec stream rotated", "exec_id", o.execID)
			continue
		}
		if retryDeadline.IsZero() {
			retryDeadline = time.Now().Add(o.c.timing.retryBudget)
		}
		if a.err != nil {
			retryErr = a.err
		}
		delay := max(0, min(bo.next(), time.Until(retryDeadline)))
		o.c.logger.DebugContext(ctx, "sandrun exec continues", "exec_id", o.execID, "attempt", attempt, "delay", delay, "code", codeText(a.err))
		// End the backoff at the caller's absolute deadline so that Exec
		// returns on time even when the context has not reported the expiry.
		// The check at the top of the loop then reports the deadline.
		pause := min(delay, time.Until(retryDeadline))
		if dl, ok := ctx.Deadline(); ok {
			pause = max(0, min(pause, time.Until(dl)))
		}
		if err := sleep(ctx, pause); err != nil {
			return nil, o.streamErr(err, false)
		}
	}
}

type execAttempt struct {
	result      *ExecResult
	err         error
	eventErr    error
	received    bool
	progressed  bool
	healthyIdle bool
	expired     bool
}

func (o *execOp) receive(ctx context.Context, retryDeadline time.Time) (a execAttempt) {
	streamCtx := ctx
	var retryTimer *time.Timer
	if !retryDeadline.IsZero() {
		if !time.Now().Before(retryDeadline) {
			return execAttempt{expired: true}
		}
		var cancel context.CancelFunc
		streamCtx, cancel = context.WithCancel(ctx)
		defer cancel()
		retryTimer = time.AfterFunc(time.Until(retryDeadline), cancel)
		defer func() {
			retryTimer.Stop()
			if !a.progressed && streamCtx.Err() != nil && !connect.IsWireError(a.err) {
				a.expired = true
			}
		}()
	}

	stream, err := o.openStream(streamCtx)
	if err != nil {
		return execAttempt{err: err}
	}
	defer stream.Close()

	started, stdout, stderr := o.started, o.stdout, o.stderr
	var idleSince time.Time
	for stream.Receive() {
		// An event received at or after the caller's absolute deadline is late
		// even when the context timer has not published the expiry yet. Discard
		// it before the callback, the offset advance or a terminal result.
		if err := contextEnded(ctx); err != nil {
			a.eventErr = err
			return a
		}
		if retryTimer != nil && !a.progressed {
			// A read can succeed after the deadline. Stop the timer before
			// checking the deadline so it cannot interrupt an admitted event.
			retryTimer.Stop()
			if !time.Now().Before(retryDeadline) {
				a.expired = true
				return a
			}
		}
		a.received = true
		ev := stream.event()
		if !a.progressed && idleSince.IsZero() && (ev.GetKeepalive() != nil || (o.started && ev.GetStarted() != nil)) {
			idleSince = time.Now()
		}
		a.result, a.eventErr = o.handle(ctx, ev)
		if a.result != nil || a.eventErr != nil {
			return a
		}
		if !a.progressed {
			a.progressed = o.started != started || o.stdout > stdout || o.stderr > stderr
			if retryTimer != nil && !a.progressed {
				retryTimer.Reset(time.Until(retryDeadline))
			}
		}
	}
	a.err = stream.Err()
	if a.err != nil && retryTimer != nil && !a.progressed && !time.Now().Before(retryDeadline) {
		// A status can finish after the recovery deadline without the timer
		// canceling the read. Treat it as expiry so run() keeps the last timely
		// retryable error instead of accepting the late status.
		a.expired = true
		return a
	}
	a.healthyIdle = !idleSince.IsZero() && time.Since(idleSince) >= o.c.timing.retryBudget
	return a
}

func (o *execOp) openStream(ctx context.Context) (eventStream, error) {
	if o.start != nil {
		s, err := o.c.devSessions.ExecDevSession(ctx, connect.NewRequest(o.start))
		if err != nil {
			return nil, err
		}
		return execStream{s}, nil
	}
	s, err := o.c.devSessions.AttachDevSessionExec(ctx, connect.NewRequest(&sandrunv1.AttachDevSessionExecRequest{
		OrganizationId: o.org, DevSessionId: o.session, ExecId: o.execID,
		StdoutOffset: o.stdout, StderrOffset: o.stderr,
	}))
	if err != nil {
		return nil, err
	}
	return attachStream{s}, nil
}

// handle processes one event and returns the result for a final event.
func (o *execOp) handle(ctx context.Context, ev *sandrunv1.DevSessionExecEvent) (*ExecResult, error) {
	switch {
	case ev.GetKeepalive() != nil:
		return nil, nil
	case ev.GetStarted() != nil:
		if o.started {
			return nil, nil
		}
		o.started = true
		if o.suppressStarted {
			return nil, nil
		}
		return nil, o.emit(ExecEvent{Kind: ExecEventStarted})
	case ev.GetOutputTruncated() != nil:
		t := ev.GetOutputTruncated()
		missOut := ByteRange{From: o.stdout, To: t.GetStdoutOffset()}
		missErr := ByteRange{From: o.stderr, To: t.GetStderrOffset()}
		if missOut.Empty() && missErr.Empty() {
			return nil, nil
		}
		return nil, o.lose(missOut, missErr)
	case ev.GetStdout() != nil:
		return nil, o.output(ctx, ExecEventStdout, &o.stdout, ev.GetStdout())
	case ev.GetStderr() != nil:
		return nil, o.output(ctx, ExecEventStderr, &o.stderr, ev.GetStderr())
	case ev.GetExited() != nil:
		x := ev.GetExited()
		r := o.result(ExecResultExited)
		r.TimedOut = x.GetTimedOut()
		switch s := x.GetStatus().(type) {
		case *sandrunv1.DevSessionExecExited_ExitCode:
			v := s.ExitCode
			r.ExitCode = &v
		case *sandrunv1.DevSessionExecExited_Signal:
			v := s.Signal
			r.Signal = &v
		}
		return r, nil
	case ev.GetFailed() != nil:
		r := o.result(ExecResultFailed)
		r.FailureReason = ev.GetFailed().GetReason()
		r.FailureMessage = ev.GetFailed().GetMessage()
		return r, nil
	case ev.GetSandboxEnded() != nil:
		r := o.result(ExecResultSandboxEnded)
		r.SandboxEndReason = ev.GetSandboxEnded().GetReason()
		return r, nil
	}
	return nil, nil
}

func (o *execOp) lose(out, errRange ByteRange) error {
	nextStdout, nextStderr := o.stdout, o.stderr
	if !out.Empty() {
		nextStdout = out.To
	} else {
		out = ByteRange{}
	}
	if !errRange.Empty() {
		nextStderr = errRange.To
	} else {
		errRange = ByteRange{}
	}
	if err := o.emit(ExecEvent{Kind: ExecEventOutputTruncated, MissingStdout: out, MissingStderr: errRange}); err != nil {
		return err
	}
	o.stdout, o.stderr = nextStdout, nextStderr
	o.incomplete = true
	return nil
}

// output reports one chunk. It drops previously acknowledged bytes,
// reports skipped bytes as lost output, and advances past the chunk
// when the callback accepts it.
func (o *execOp) output(ctx context.Context, kind ExecEventKind, next *int64, ch *sandrunv1.DevSessionExecOutput) error {
	off, data := ch.GetOffset(), ch.GetData()
	if off > *next {
		missing := ByteRange{From: *next, To: off}
		var err error
		if kind == ExecEventStdout {
			err = o.lose(missing, ByteRange{})
		} else {
			err = o.lose(ByteRange{}, missing)
		}
		if err != nil {
			return err
		}
		// The gap callback can run past the caller's absolute deadline before
		// the context timer publishes the expiry. Keep the chunk unacknowledged
		// then, so a later attach can replay it.
		if err := contextEnded(ctx); err != nil {
			return err
		}
	}
	end := off + int64(len(data))
	if end <= *next {
		return nil
	}
	if off < *next {
		data = data[*next-off:]
		off = *next
	}
	if err := o.emit(ExecEvent{Kind: kind, Offset: off, Data: data}); err != nil {
		return err
	}
	*next = end
	return nil
}

func (o *execOp) result(kind ExecResultKind) *ExecResult {
	return &ExecResult{
		ExecID: o.execID, Kind: kind, Incomplete: o.incomplete,
		StdoutOffset: o.stdout, StderrOffset: o.stderr,
	}
}
