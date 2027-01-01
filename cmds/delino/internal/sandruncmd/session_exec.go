// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	"github.com/delinoio/mono/go/sandrun"
)

// Exec.

func (a *app) sessionExec(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	var envs multiFlag
	fs.Var(&envs, "env", "environment variable KEY=VALUE (repeatable)")
	cwd := fs.String("cwd", "", "working directory: an absolute guest path or a path relative to the workspace")
	timeout := fs.String("timeout", "", "stop the command after this long, for example 10m")
	rest, _, err := a.parseUntil(fs, args, 2)
	if err != nil {
		return err
	}
	if len(rest) > 1 && rest[1] == "--" {
		rest = append(rest[:1:1], rest[2:]...)
	}
	if len(rest) < 2 {
		return usageErr("usage: %s", commandUsage(name))
	}
	env := map[string]string{}
	for _, kv := range envs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return usageErr("--env must be KEY=VALUE")
		}
		env[k] = v
	}
	d, err := parseDuration("timeout", *timeout)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return execInterruptedBeforeStart(err)
		}
		return err
	}
	w := newExecWriter(ctx, a)
	res, err := c.Exec(ctx, sandrun.ExecParams{
		OrganizationID: org, DevSessionID: rest[0], Command: rest[1:], Env: env,
		WorkingDirectory: *cwd, Timeout: d, OnEvent: w.event,
	})
	return a.finishExec(ctx, rest[0], w, res, err)
}

func (a *app) sessionAttach(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	so := fs.Int64("stdout-offset", 0, "next stdout byte offset")
	se := fs.Int64("stderr-offset", 0, "next stderr byte offset")
	rest, err := a.positional(fs, args)
	if err != nil {
		return err
	}
	// The API rejects a negative offset as invalid_argument, which the SDK would
	// report as a stream failure (exit 255). Reject it locally as a usage error.
	if *so < 0 {
		return usageErr("--stdout-offset must not be negative")
	}
	if *se < 0 {
		return usageErr("--stderr-offset must not be negative")
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	w := newExecWriter(ctx, a)
	res, err := c.AttachExec(ctx, sandrun.AttachParams{OrganizationID: org, DevSessionID: rest[0], ExecID: rest[1], StdoutOffset: *so, StderrOffset: *se, OnEvent: w.event})
	return a.finishExec(ctx, rest[0], w, res, err)
}

// errOutputAbandoned reports that a write to standard output or standard
// error was still blocked when the command context ended.
var errOutputAbandoned = errors.New("output write abandoned after interrupt")

// cancelableWriter writes to w but stops waiting when ctx ends. A write to a
// full pipe blocks until a reader drains it, so without this the first
// interrupt could not reach the exit handling of the exec and attach streams
// while the consumer of standard output is stalled.
//
// The abandoned write keeps running in its own goroutine until the process
// exits, and its outcome is unknown. Every later write fails immediately with
// errOutputAbandoned, so no later data can interleave with the unfinished one.
// The abandoned write reads a private copy of the input, so the caller may
// reuse its buffer as soon as Write returns, as io.Writer allows.
type cancelableWriter struct {
	ctx       context.Context
	w         io.Writer
	abandoned bool
}

func (c *cancelableWriter) Write(p []byte) (int, error) {
	if c.abandoned {
		return 0, errOutputAbandoned
	}
	type result struct {
		n   int
		err error
	}
	done := make(chan result, 1)
	// The goroutine can outlive this call, so it must not retain p.
	buf := append([]byte(nil), p...)
	go func() {
		n, err := c.w.Write(buf)
		done <- result{n, err}
	}()
	select {
	case r := <-done:
		return r.n, r.err
	case <-c.ctx.Done():
	}
	// Prefer a write that finished at the same time as the cancellation.
	select {
	case r := <-done:
		return r.n, r.err
	default:
	}
	c.abandoned = true
	return 0, errOutputAbandoned
}

// execWriter writes raw output in text mode and decodes each stream in JSON mode.
type execWriter struct {
	a              *app
	ctx            context.Context // Ends the wait for a blocked write; nil waits without limit.
	stdout, stderr utf8Stream
	// flushedStdout and flushedStderr report that, during the event in
	// progress, the replacement record of that stream was written completely.
	// They are reset at the start of every event.
	flushedStdout, flushedStderr bool
	writeErr                     error
	outW, errW                   io.Writer
}

func newExecWriter(ctx context.Context, a *app) *execWriter {
	return &execWriter{a: a, ctx: ctx}
}

// stdoutWriter returns the writer for standard output.
func (w *execWriter) stdoutWriter() io.Writer {
	if w.ctx == nil {
		return w.a.env.Stdout
	}
	if w.outW == nil {
		w.outW = &cancelableWriter{ctx: w.ctx, w: w.a.env.Stdout}
	}
	return w.outW
}

// stderrAbandoned reports whether an interrupt abandoned a write to standard
// error. That write may still be pending, so the CLI must not write to the
// same sink again.
func (w *execWriter) stderrAbandoned() bool {
	c, ok := w.errW.(*cancelableWriter)
	return ok && c.abandoned
}

// stderrWriter returns the writer for the standard error stream of the command.
func (w *execWriter) stderrWriter() io.Writer {
	if w.ctx == nil {
		return w.a.env.Stderr
	}
	if w.errW == nil {
		w.errW = &cancelableWriter{ctx: w.ctx, w: w.a.env.Stderr}
	}
	return w.errW
}

func (w *execWriter) event(ev sandrun.ExecEvent) error {
	stdout, stderr := w.stdout.snapshot(), w.stderr.snapshot()
	w.flushedStdout, w.flushedStderr = false, false
	err := w.writeEvent(ev)
	if errors.Is(err, errOutputAbandoned) {
		// The interrupt ended the wait for a blocked write. Do not record it as
		// a write failure, so finishExec reports the interrupt. The event was
		// not acknowledged: restore the decoder state so the resume offsets
		// stay at the last acknowledged byte. The SDK wraps the error in
		// ExecStreamError to retain its own offsets.
		//
		// A replacement record that the event wrote completely before the
		// abandoned write is delivered output. Its pending bytes stay cleared,
		// so the resume offset of that stream does not rewind over bytes that
		// the record already represents. The SDK keeps the offset of the last
		// acknowledged event, which is where the remaining bytes begin.
		if w.flushedStdout {
			stdout.clearFlushed()
		}
		if w.flushedStderr {
			stderr.clearFlushed()
		}
		w.stdout, w.stderr = stdout, stderr
		return err
	}
	// The SDK wraps a callback error in ExecStreamError to retain replay offsets.
	w.writeErr = err
	return w.writeErr
}

func (w *execWriter) writeEvent(ev sandrun.ExecEvent) error {
	a := w.a
	if a.fmt == FormatJSON {
		switch ev.Kind {
		case sandrun.ExecEventStdout, sandrun.ExecEventStderr:
			stream := w.stream(ev.Kind)
			if ev.Offset != stream.next {
				if err := w.flush(ev.Kind, ev.ExecID); err != nil {
					return err
				}
			}
			offset, data := stream.decode(ev.Offset, ev.Data)
			if data == "" {
				return nil
			}
			return w.writeOutput(ev.Kind, ev.ExecID, offset, data)
		case sandrun.ExecEventOutputTruncated:
			if !ev.MissingStdout.Empty() {
				if err := w.flush(sandrun.ExecEventStdout, ev.ExecID); err != nil {
					return err
				}
			}
			if !ev.MissingStderr.Empty() {
				if err := w.flush(sandrun.ExecEventStderr, ev.ExecID); err != nil {
					return err
				}
			}
			return writeJSON(w.stdoutWriter(), map[string]any{
				"event": ev.Kind.String(), "exec_id": ev.ExecID,
				"missing_stdout": ev.MissingStdout, "missing_stderr": ev.MissingStderr,
			})
		default:
			return writeJSON(w.stdoutWriter(), map[string]any{"event": ev.Kind.String(), "exec_id": ev.ExecID})
		}
	}
	switch ev.Kind {
	case sandrun.ExecEventStdout:
		_, err := w.stdoutWriter().Write(ev.Data)
		return err
	case sandrun.ExecEventStderr:
		_, err := w.stderrWriter().Write(ev.Data)
		return err
	case sandrun.ExecEventOutputTruncated:
		var parts []string
		if !ev.MissingStdout.Empty() {
			parts = append(parts, fmt.Sprintf("stdout bytes %d to %d", ev.MissingStdout.From, ev.MissingStdout.To))
		}
		if !ev.MissingStderr.Empty() {
			parts = append(parts, fmt.Sprintf("stderr bytes %d to %d", ev.MissingStderr.From, ev.MissingStderr.To))
		}
		// The warning goes through the cancelable stderr writer, like the
		// guest stderr: a blocked sink must not keep the SDK callback pending
		// after an interrupt. When the interrupt abandons this write, the
		// callback fails and the SDK keeps the last acknowledged offsets.
		_, err := w.stderrWriter().Write(a.warningLine("output was lost: %s", strings.Join(parts, " and ")))
		return err
	}
	return nil
}

func (w *execWriter) stream(kind sandrun.ExecEventKind) *utf8Stream {
	if kind == sandrun.ExecEventStderr {
		return &w.stderr
	}
	return &w.stdout
}

func (w *execWriter) writeOutput(kind sandrun.ExecEventKind, execID string, offset int64, data string) error {
	return writeJSON(w.stdoutWriter(), map[string]any{
		"event": kind.String(), "exec_id": execID, "offset": offset, "data": data,
	})
}

func (w *execWriter) flush(kind sandrun.ExecEventKind, execID string) error {
	stream := w.stream(kind)
	if len(stream.pending) == 0 {
		stream.invalidRun = false
		return nil
	}
	offset := stream.resumeOffset(stream.next)
	if err := w.writeOutput(kind, execID, offset, string(utf8.RuneError)); err != nil {
		return err
	}
	// Keep the pending bytes until the replacement record is delivered, so an
	// abandoned or failed write leaves the resume offset at the first pending
	// byte.
	stream.pending = stream.pending[:0]
	stream.invalidRun = false
	if kind == sandrun.ExecEventStderr {
		w.flushedStderr = true
	} else {
		w.flushedStdout = true
	}
	return nil
}

func (w *execWriter) flushAll(execID string) error {
	if err := w.flush(sandrun.ExecEventStdout, execID); err != nil {
		return err
	}
	return w.flush(sandrun.ExecEventStderr, execID)
}

// utf8Stream keeps the decoding state between contiguous chunks of one stream.
type utf8Stream struct {
	pending    []byte // Up to three bytes of an incomplete rune.
	next       int64  // Offset after the last byte received.
	invalidRun bool   // The current malformed run already emitted a replacement.
}

// snapshot returns a copy of the decoder state that decode and flush cannot
// change through shared storage.
func (u utf8Stream) snapshot() utf8Stream {
	u.pending = append([]byte(nil), u.pending...)
	return u
}

// clearFlushed drops the pending bytes and the malformed run that a completed
// replacement record already represents. It keeps next, so that the offsets of
// the stream stay those of the last acknowledged byte.
func (u *utf8Stream) clearFlushed() {
	u.pending = u.pending[:0]
	u.invalidRun = false
}

func (u *utf8Stream) decode(offset int64, data []byte) (int64, string) {
	start := offset - int64(len(u.pending))
	u.next = offset + int64(len(data))
	if len(u.pending) != 0 {
		data = append(u.pending, data...)
	}

	if len(data) != 0 && utf8.Valid(data) {
		u.pending = u.pending[:0]
		u.invalidRun = false
		return start, string(data)
	}

	var text strings.Builder
	i := 0
	for i < len(data) {
		r, size := utf8.DecodeRune(data[i:])
		malformed := r == utf8.RuneError && size == 1
		if malformed && !utf8.FullRune(data[i:]) {
			break
		}
		if !malformed || !u.invalidRun {
			if text.Len() == 0 {
				start += int64(i)
			}
			text.WriteRune(r)
		}
		u.invalidRun = malformed
		i += size
	}
	u.pending = append(u.pending[:0], data[i:]...)
	return start, text.String()
}

func (u *utf8Stream) resumeOffset(receivedOffset int64) int64 {
	if len(u.pending) != 0 {
		return u.next - int64(len(u.pending))
	}
	return receivedOffset
}

func execInterruptedBeforeStart(err error) error {
	return &exitError{code: ExitInterrupted, msg: "interrupted. The command did not start: " + describeError(err)}
}

// finishExec maps an exec result to the exit status of the ownsand sandbox
// exec rules.
func (a *app) finishExec(ctx context.Context, session string, w *execWriter, res *sandrun.ExecResult, err error) error {
	if w.writeErr != nil {
		return &exitError{code: ExitError, msg: w.writeErr.Error()}
	}
	jsonMode := a.fmt == FormatJSON
	if err != nil {
		if ctx.Err() != nil && w.stderrAbandoned() {
			// An interrupt abandoned a blocked write to standard error, and its
			// outcome is unknown. The interrupt diagnostic would go to the same
			// sink and block again, so exit with the interrupt status and no
			// message. Run prints only a non-empty message. Do not log here:
			// with --verbose the logger writes to the same standard error.
			return &exitError{code: ExitInterrupted}
		}
		var se *sandrun.ExecStreamError
		if !errors.As(err, &se) {
			// The command did not start: the SDK or the server rejected it, or
			// the credential lookup failed before the request.
			if ctx.Err() != nil {
				return execInterruptedBeforeStart(err)
			}
			return err
		}
		if ctx.Err() != nil {
			stdoutOffset, stderrOffset := se.StdoutOffset, se.StderrOffset
			if jsonMode {
				stdoutOffset = w.stdout.resumeOffset(stdoutOffset)
				stderrOffset = w.stderr.resumeOffset(stderrOffset)
			}
			hint := a.attachCommand(session, se.ExecID, stdoutOffset, stderrOffset)
			msg := "interrupted. The command start was not confirmed. Check with: "
			if se.Started {
				msg = "interrupted. Detached from the output stream after the command started. Continue with: "
			}
			return &exitError{code: ExitInterrupted, msg: msg + hint}
		}
		if jsonMode {
			if ferr := w.flushAll(se.ExecID); ferr != nil {
				return a.finishJSONWrite(session, w, se.ExecID, false, se.Started, se.StdoutOffset, se.StderrOffset, ferr)
			}
			obj := map[string]any{"event": "stream_error", "exec_id": se.ExecID, "message": describeError(se.Err), "stdout_offset": se.StdoutOffset, "stderr_offset": se.StderrOffset, "outcome_unknown": se.OutcomeUnknown}
			if werr := writeJSON(w.stdoutWriter(), obj); werr != nil {
				return a.finishJSONWrite(session, w, se.ExecID, false, se.Started, se.StdoutOffset, se.StderrOffset, werr)
			}
			return &exitError{code: ExitDataPath}
		}
		return &exitError{code: ExitDataPath, msg: "exec stream: " + describeError(err)}
	}
	a.logger.Debug("sandrun exec ended", "exec_id", res.ExecID, "result", res.Kind.String())
	if jsonMode {
		if ferr := w.flushAll(res.ExecID); ferr != nil {
			return a.finishJSONWrite(session, w, res.ExecID, true, true, res.StdoutOffset, res.StderrOffset, ferr)
		}
		obj := map[string]any{"event": res.Kind.String(), "exec_id": res.ExecID, "incomplete": res.Incomplete,
			"stdout_offset": res.StdoutOffset, "stderr_offset": res.StderrOffset}
		switch res.Kind {
		case sandrun.ExecResultExited:
			if res.ExitCode != nil {
				obj["exit_code"] = *res.ExitCode
			}
			if res.Signal != nil {
				obj["signal"] = *res.Signal
			}
			obj["timed_out"] = res.TimedOut
		case sandrun.ExecResultFailed:
			obj["reason"] = protoview.EnumName(res.FailureReason)
			obj["message"] = res.FailureMessage
		case sandrun.ExecResultSandboxEnded:
			obj["reason"] = res.SandboxEndReason
		}
		if werr := writeJSON(w.stdoutWriter(), obj); werr != nil {
			return a.finishJSONWrite(session, w, res.ExecID, true, true, res.StdoutOffset, res.StderrOffset, werr)
		}
		if res.Incomplete {
			return &exitError{code: ExitDataPath}
		}
		return nil
	}
	switch res.Kind {
	case sandrun.ExecResultSandboxEnded:
		a.errorf("the dev session ended before the command finished (%s)", res.SandboxEndReason)
	case sandrun.ExecResultFailed:
		a.errorf("the command could not start (%s): %s", protoview.EnumName(res.FailureReason), res.FailureMessage)
	default:
		if res.TimedOut {
			a.errorf("the exec timeout stopped the command")
		}
	}
	if res.Incomplete {
		a.warnf("the output is incomplete")
	}
	return &exitError{code: execExitStatus(res)}
}

// finishJSONWrite maps an error from a final JSON write. An interrupt that
// abandoned the write exits with 130 and a resume command that keeps the
// pending decoder bytes of each stream. A terminal result that already arrived
// reports an interruption of its local delivery; a stream error keeps the
// recorded start status. Any other write error is a local write failure.
func (a *app) finishJSONWrite(session string, w *execWriter, execID string, resultArrived, started bool, stdoutOffset, stderrOffset int64, writeErr error) error {
	if !errors.Is(writeErr, errOutputAbandoned) {
		return writeErr
	}
	stdoutOffset = w.stdout.resumeOffset(stdoutOffset)
	stderrOffset = w.stderr.resumeOffset(stderrOffset)
	hint := a.attachCommand(session, execID, stdoutOffset, stderrOffset)
	if resultArrived {
		return &exitError{code: ExitInterrupted, msg: "interrupted. The command result arrived, but the interrupt stopped its local delivery. Continue with: " + hint}
	}
	msg := "interrupted. The command start was not confirmed. Check with: "
	if started {
		msg = "interrupted. Detached from the output stream after the command started. Continue with: "
	}
	return &exitError{code: ExitInterrupted, msg: msg + hint}
}

func (a *app) attachCommand(sessionID, execID string, stdoutOffset, stderrOffset int64) string {
	windows := runtime.GOOS == "windows"
	args := []string{"delino", "sandrun", "session", "attach", quoteAttachArg(sessionID, windows), quoteAttachArg(execID, windows)}
	for _, option := range []struct {
		name  string
		value string
		set   bool
	}{
		{"org", a.g.org, a.g.orgSet},
		{"api-url", a.g.apiURL, a.g.apiURLSet},
		{"output", a.g.output, a.g.outputSet},
	} {
		if option.set {
			args = append(args, quoteAttachArg("--"+option.name+"="+option.value, windows))
		}
	}
	return strings.Join(args, " ") + fmt.Sprintf(" --stdout-offset %d --stderr-offset %d", stdoutOffset, stderrOffset)
}

// quoteAttachArg quotes one argument for a POSIX shell or, on Windows, PowerShell.
func quoteAttachArg(arg string, windows bool) string {
	if arg != "" && strings.IndexFunc(arg, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			strings.ContainsRune("-._:/=", c))
	}) == -1 {
		return arg
	}
	if windows {
		// PowerShell also treats the four typographic single quotes as delimiters.
		arg = strings.NewReplacer("'", "''", "‘", "‘‘", "’", "’’", "‚", "‚‚", "‛", "‛‛").Replace(arg)
	} else {
		arg = strings.ReplaceAll(arg, "'", "'\"'\"'")
	}
	return "'" + arg + "'"
}

// execExitStatus applies the first matching rule: lost output 255, sandbox
// ended 125, command could not start 127, timeout 124, signal 128+N, exit
// code (255 outside 0 to 255).
func execExitStatus(res *sandrun.ExecResult) int {
	switch {
	case res.Incomplete:
		return ExitDataPath
	case res.Kind == sandrun.ExecResultSandboxEnded:
		return ExitSandboxEnded
	case res.Kind == sandrun.ExecResultFailed:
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
