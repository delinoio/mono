// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/cmds/delino/internal/term"
	ownsand "github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/ownsand/validate"
)

// execExitStatus returns the text-mode exit status of an exec, in the
// order of the contract: data path failure or lost output (255), sandbox
// ended (125), could not start (127), timeout (124), signal (128+N, at
// most 255), exit code (0 to 255, otherwise 255).
func execExitStatus(res *ownsand.ExecResult, dpErr error) int {
	switch {
	case dpErr != nil || res == nil || res.Incomplete:
		return ExitDataPath
	case res.Kind == ownsand.ExecResultSandboxEnded:
		return ExitSandboxEnded
	case res.Kind == ownsand.ExecResultFailed:
		return ExitCommandNotStart
	case res.TimedOut:
		return ExitExecTimedOut
	case res.Signal != nil:
		return min(ExitSignalBase+int(*res.Signal), 255)
	case res.ExitCode != nil && *res.ExitCode >= 0 && *res.ExitCode <= 255:
		return int(*res.ExitCode)
	}
	return ExitDataPath
}

// execJSONExit returns the JSON-mode exit status: 0 after a complete
// result, 255 after a data path error or lost output.
func execJSONExit(res *ownsand.ExecResult, dpErr error) int {
	if dpErr != nil || res == nil || res.Incomplete {
		return ExitDataPath
	}
	return ExitOK
}

type jsonRange struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

// dataPathErrorEvent builds the final JSON line of an exec whose data path
// failed. It carries the exec ID that the SDK error holds, so a script can
// correlate the failure with the exec, which may still run in the sandbox.
// A failure that happened before the exec ID existed has no ID, so the line
// omits exec_id.
func dataPathErrorEvent(err error) execJSONEvent {
	ev := execJSONEvent{Event: "data_path_error", Message: describeError(err)}
	var dp *ownsand.DataPathError
	if errors.As(err, &dp) {
		ev.ExecID = dp.OperationID
	}
	return ev
}

// execJSONEvent is one line of `sandbox exec --output json`.
type execJSONEvent struct {
	Event         string     `json:"event"`
	ExecID        string     `json:"exec_id,omitempty"`
	Offset        *int64     `json:"offset,omitempty"`
	Data          *string    `json:"data,omitempty"`
	DataBase64    *string    `json:"data_base64,omitempty"`
	MissingStdout *jsonRange `json:"missing_stdout,omitempty"`
	MissingStderr *jsonRange `json:"missing_stderr,omitempty"`
	ExitCode      *int64     `json:"exit_code,omitempty"`
	Signal        *int32     `json:"signal,omitempty"`
	TimedOut      *bool      `json:"timed_out,omitempty"`
	Reason        string     `json:"reason,omitempty"`
	Message       string     `json:"message,omitempty"`
	Transport     string     `json:"transport,omitempty"`
}

func (a *app) sandboxExec(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	env := &multiFlag{name: "env"}
	fs.Var(env, "env", "environment variable KEY=VALUE (repeatable)")
	cwd := fs.String("cwd", "", "working directory")
	timeout := fs.String("timeout", "", "exec timeout, for example 10m")
	binary := fs.Bool("binary", false, "with --output json, encode output as base64")
	// Set before parsing: the implicit help of fs prints it.
	a.operands = " <sandbox-id> [--] <command> [arguments]"
	rest, _, err := a.parseUntil(fs, args, 2)
	if err != nil {
		return err
	}
	if len(rest) > 1 && rest[1] == "--" {
		rest = append(rest[:1:1], rest[2:]...)
	}
	if len(rest) < 2 {
		return usageErr("usage: delino ownsand sandbox exec [flags] <sandbox-id> -- <command> [arguments]")
	}
	if err := idArg("sandbox-id", rest[0]); err != nil {
		return err
	}
	if err := rejectEmptyFlag(fs, "timeout", *timeout); err != nil {
		return err
	}
	d, err := parseDuration("timeout", *timeout)
	if err != nil {
		return err
	}
	// The first interrupt must end the command even while a consumer holds a
	// full output pipe open without reading it, so every write of exec output
	// stops waiting when ctx ends. This includes every later write to standard
	// error: the guest output, the warnings, the diagnostics of this function
	// and of Run and the --verbose records. After one of them is abandoned, the
	// writer rejects all the others.
	stderr := &cancelableWriter{ctx: ctx, w: a.env.Stderr}
	a.env.Stderr = stderr
	// Rebuild the logger, which the SDK client keeps, on that writer.
	a.applyGlobals(a.fmt)
	org, err := a.orgSetup()
	if err != nil {
		return err
	}
	s, err := a.client.Sandbox(org, rest[0])
	if err != nil {
		return err
	}
	defer s.Close()

	jsonMode := a.fmt == FormatJSON
	stdout := &cancelableWriter{ctx: ctx, w: a.env.Stdout}
	jw := &execJSONWriter{a: a, out: stdout, binary: *binary}
	// started records that the guest confirmed the exec with a started
	// event. An interrupt before that event leaves the exec unconfirmed: the
	// request may never have been sent, or may be running without a reply.
	var started atomic.Bool
	onEvent := func(ev ownsand.ExecEvent) error {
		if ev.Kind == ownsand.ExecEventStarted {
			started.Store(true)
		}
		if jsonMode {
			if err := jw.event(ev); err != nil {
				return execWriteError(err)
			}
			return nil
		}
		switch ev.Kind {
		case ownsand.ExecEventStdout:
			if err := writeAll(stdout, ev.Data); err != nil {
				return execWriteError(err)
			}
		case ownsand.ExecEventStderr:
			if err := writeAll(stderr, ev.Data); err != nil {
				return execWriteError(err)
			}
		case ownsand.ExecEventOutputTruncated:
			var parts []string
			if !ev.MissingStdout.Empty() {
				parts = append(parts, fmt.Sprintf("stdout bytes %d to %d", ev.MissingStdout.From, ev.MissingStdout.To))
			}
			if !ev.MissingStderr.Empty() {
				parts = append(parts, fmt.Sprintf("stderr bytes %d to %d", ev.MissingStderr.From, ev.MissingStderr.To))
			}
			a.warnf("output was lost: %s", strings.Join(parts, " and "))
			// An abandoned warning ends the stream like abandoned guest
			// output, so the interrupt decides the status even when the
			// result of the exec already follows.
			if stderr.isAbandoned() {
				return errOutputAbandoned
			}
		}
		return nil
	}
	// Without this line, a wait for a paused sandbox looks like a hang. It is
	// a diagnostic in every output format. Its write error does not change
	// the wait or the exit status.
	onPaused := func() {
		id := term.SafeText(s.ID())
		fmt.Fprintf(stderr, "Sandbox %s is paused; waiting until it resumes. Run \"delino ownsand sandbox resume %s\" to resume it, or press Ctrl-C to stop.\n", id, id)
	}
	res, err := s.Exec(ctx, ownsand.ExecParams{Command: rest[1:], Env: env.m, WorkingDirectory: *cwd, Timeout: d, OnEvent: onEvent, OnPaused: onPaused})
	if err != nil {
		if validate.IsValidationError(err) {
			return usageErr("%v", err)
		}
		var lw *localWriteError
		if errors.As(err, &lw) {
			// A local write failure uses the ordinary CLI error status. Check
			// it before the interruption: a caller cancellation that races
			// with the failed write must not hide the write error, and the
			// output writer is known to be failing, so do not flush to it.
			return lw.err
		}
		if ctx.Err() != nil {
			if jsonMode {
				// Write the held-back bytes of an incomplete character as
				// replacement text, as at the end of any other output, so that
				// an interrupt or an expired deadline does not drop output
				// already received. A write abandoned at the end of the
				// context is not a write failure: the status below applies.
				if werr := jw.flushAll(); werr != nil && !errors.Is(werr, errOutputAbandoned) {
					return werr
				}
			}
			if ctx.Err() != context.Canceled {
				// The deadline of the caller's context expired. It is not an
				// interrupt: keep the ordinary error status and report the
				// deadline. A write that the end of the context abandoned
				// reports the deadline too, not the abandoned write.
				a.logger.Debug("ownsand exec ended by the context deadline", "started", started.Load())
				if errors.Is(err, errOutputAbandoned) {
					return ctx.Err()
				}
				return err
			}
			if !started.Load() {
				return &exitError{code: ExitInterrupted, msg: "interrupted; the command start was not confirmed: it may or may not be running in the sandbox"}
			}
			return &exitError{code: ExitInterrupted, msg: "interrupted; the command keeps running in the sandbox"}
		}
		var dp *ownsand.DataPathError
		if !errors.As(err, &dp) {
			// Errors before the data path (for example a missing
			// credential) are ordinary errors, but an exec never exits 0
			// without a result.
			err = &ownsand.DataPathError{Operation: "exec", Err: err}
		}
		if jsonMode {
			if werr := jw.flushAll(); werr != nil {
				return execOutputInterrupted(werr)
			}
			if werr := writeJSON(stdout, dataPathErrorEvent(err)); werr != nil {
				return execOutputInterrupted(werr)
			}
			return &exitError{code: ExitDataPath}
		}
		return &exitError{code: ExitDataPath, msg: "data path: " + describeError(err)}
	}
	a.logger.Debug("ownsand exec ended", "exec_id", res.ExecID, "result", res.Kind.String(), "transport", res.Transport.String())
	if jsonMode {
		if err := jw.flushAll(); err != nil {
			return execOutputInterrupted(err)
		}
		if err := writeJSON(stdout, a.jsonResult(res)); err != nil {
			return execOutputInterrupted(err)
		}
		return &exitError{code: execJSONExit(res, nil)}
	}
	switch res.Kind {
	case ownsand.ExecResultSandboxEnded:
		a.errorf("the sandbox ended before the command finished (%s)", protoview.EnumName(res.EndReason))
	case ownsand.ExecResultFailed:
		a.errorf("the command could not start (%s): %s", protoview.EnumName(res.FailureReason), res.FailureMessage)
	default:
		if res.TimedOut {
			a.errorf("the exec timeout stopped the command")
		}
	}
	if res.Incomplete {
		a.warnf("the output is incomplete")
	}
	return &exitError{code: execExitStatus(res, nil)}
}

// execJSONWriter writes the exec events of sandbox exec --output json.
type execJSONWriter struct {
	a *app
	// out receives the JSON lines.
	out    io.Writer
	binary bool
	execID string
	// stdout and stderr decode the text of each stream without --binary.
	stdout, stderr utf8Stream
}

func (w *execJSONWriter) stream(k ownsand.ExecEventKind) *utf8Stream {
	if k == ownsand.ExecEventStderr {
		return &w.stderr
	}
	return &w.stdout
}

func (w *execJSONWriter) event(ev ownsand.ExecEvent) error {
	if ev.ExecID != "" {
		w.execID = ev.ExecID
	}
	switch ev.Kind {
	case ownsand.ExecEventStdout, ownsand.ExecEventStderr:
		if w.binary {
			s := base64.StdEncoding.EncodeToString(ev.Data)
			return w.writeOutput(ev.Kind, ev.Offset, nil, &s)
		}
		u := w.stream(ev.Kind)
		if u.started && ev.Offset != u.next {
			// Bytes are missing before this chunk: a held-back partial
			// character cannot be completed.
			if err := w.flush(ev.Kind); err != nil {
				return err
			}
		}
		off, text := u.decode(ev.Offset, ev.Data)
		if text == "" {
			return nil
		}
		return w.writeOutput(ev.Kind, off, &text, nil)
	case ownsand.ExecEventOutputTruncated:
		if !ev.MissingStdout.Empty() {
			if err := w.flush(ownsand.ExecEventStdout); err != nil {
				return err
			}
		}
		if !ev.MissingStderr.Empty() {
			if err := w.flush(ownsand.ExecEventStderr); err != nil {
				return err
			}
		}
	}
	return writeJSON(w.out, w.a.jsonEvent(ev))
}

func (w *execJSONWriter) writeOutput(k ownsand.ExecEventKind, off int64, text, b64 *string) error {
	return writeJSON(w.out, execJSONEvent{Event: k.String(), ExecID: w.execID, Offset: &off, Data: text, DataBase64: b64})
}

// flush ends the contiguous span and writes any remaining replacement text.
func (w *execJSONWriter) flush(k ownsand.ExecEventKind) error {
	off, text, ok := w.stream(k).flush()
	if !ok {
		return nil
	}
	return w.writeOutput(k, off, &text, nil)
}

// flushAll flushes both streams when the output ends.
func (w *execJSONWriter) flushAll() error {
	if err := w.flush(ownsand.ExecEventStdout); err != nil {
		return err
	}
	return w.flush(ownsand.ExecEventStderr)
}

// utf8Stream decodes one output stream as UTF-8 text. The decoder holds
// an incomplete character at the end of a chunk until more contiguous
// bytes arrive or the span ends.
// Each run of invalid bytes within a contiguous span becomes one U+FFFD.
type utf8Stream struct {
	pending    []byte
	invalidRun bool
	// next is the offset after the last byte received.
	next    int64
	started bool
}

// decode returns the offset of the first byte that text represents and the
// text of the complete characters in the pending bytes and data.
func (u *utf8Stream) decode(off int64, data []byte) (int64, string) {
	start := off - int64(len(u.pending))
	buf := data
	if len(u.pending) > 0 {
		buf = make([]byte, 0, len(u.pending)+len(data))
		buf = append(append(buf, u.pending...), data...)
	}
	cut := incompleteRuneStart(buf)
	u.pending = append(u.pending[:0], buf[cut:]...)
	u.next, u.started = off+int64(len(data)), true
	buf = buf[:cut]
	if len(buf) > 0 && utf8.Valid(buf) {
		u.invalidRun = false
		return start, string(buf)
	}

	var text strings.Builder
	for i := 0; i < len(buf); {
		r, size := utf8.DecodeRune(buf[i:])
		invalid := r == utf8.RuneError && size == 1
		if !invalid || !u.invalidRun {
			if text.Len() == 0 {
				start += int64(i)
			}
			text.WriteRune(r)
		}
		u.invalidRun = invalid
		i += size
	}
	return start, text.String()
}

// flush treats held-back bytes as invalid and resets the stream state.
func (u *utf8Stream) flush() (int64, string, bool) {
	off := u.next - int64(len(u.pending))
	replace := len(u.pending) > 0 && !u.invalidRun
	*u = utf8Stream{}
	if !replace {
		return 0, "", false
	}
	return off, string(utf8.RuneError), true
}

// incompleteRuneStart returns the index of an incomplete but so far valid
// UTF-8 sequence at the end of b, or len(b) when b ends with a complete
// character or with invalid bytes.
func incompleteRuneStart(b []byte) int {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax+1; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				return i
			}
			break
		}
	}
	return len(b)
}

// jsonEvent converts an exec event other than an output chunk.
func (a *app) jsonEvent(ev ownsand.ExecEvent) execJSONEvent {
	out := execJSONEvent{Event: ev.Kind.String(), ExecID: ev.ExecID}
	switch ev.Kind {
	case ownsand.ExecEventOutputTruncated:
		if !ev.MissingStdout.Empty() {
			out.MissingStdout = &jsonRange{From: ev.MissingStdout.From, To: ev.MissingStdout.To}
		}
		if !ev.MissingStderr.Empty() {
			out.MissingStderr = &jsonRange{From: ev.MissingStderr.From, To: ev.MissingStderr.To}
		}
	}
	return out
}

func (a *app) jsonResult(res *ownsand.ExecResult) execJSONEvent {
	out := execJSONEvent{Event: res.Kind.String(), ExecID: res.ExecID, Transport: protoview.EnumName(res.Transport)}
	switch res.Kind {
	case ownsand.ExecResultExited:
		out.ExitCode, out.Signal = res.ExitCode, res.Signal
		t := res.TimedOut
		out.TimedOut = &t
	case ownsand.ExecResultFailed:
		out.Reason, out.Message = protoview.EnumName(res.FailureReason), res.FailureMessage
	case ownsand.ExecResultSandboxEnded:
		out.Reason = protoview.EnumName(res.EndReason)
	}
	return out
}

// execWriteError classifies a failed write of exec output made by the event
// callback. A write abandoned at the interrupt stays a plain error, so the
// interrupt status applies; any other failure is a local write error.
func execWriteError(err error) error {
	if errors.Is(err, errOutputAbandoned) {
		return err
	}
	return &localWriteError{err: err}
}

// execOutputInterrupted maps a write abandoned at the interrupt, after the exec
// stream has ended, to the interrupt status. Any other error is returned as is.
func execOutputInterrupted(err error) error {
	if errors.Is(err, errOutputAbandoned) {
		return &exitError{code: ExitInterrupted, msg: "interrupted; the output was not fully written"}
	}
	return err
}

// localWriteError identifies a failed local write of an exec event or guest output.
type localWriteError struct{ err error }

func (e *localWriteError) Error() string { return e.err.Error() }
func (e *localWriteError) Unwrap() error { return e.err }
