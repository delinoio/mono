// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/cmds/sandrun/internal/syncpath"
	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func sessionRow(s *sandrunv1.DevSession) []string {
	return []string{s.GetDevSessionId(), s.GetRunnerProfileName(), enumName(s.GetGuestOs()), enumName(s.GetState()), s.GetLabel(), ts(s.GetQueuedAt())}
}

var sessionHeaders = []string{"id", "profile", "os", "state", "label", "queued"}

func (a *app) sessionProfiles(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	items, err := sandrun.Collect(c.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org, PageSize: 200}))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, p := range items {
		r := p.GetResources()
		rows = append(rows, []string{p.GetName(), enumName(p.GetGuestOs()), fmt.Sprintf("%d vCPU, %d MiB, %d GiB", r.GetVcpuCount(), r.GetMemoryMib(), r.GetDiskGib()),
			p.GetWorkspacePath(), dur(p.GetIdleTtl()), dur(p.GetMaxTtl()), dur(p.GetMaxQueueWait())})
	}
	return a.printList(&sandrunv1.ListDevSessionProfilesResponse{Profiles: items}, []string{"name", "os", "resources", "workspace", "idle ttl", "max ttl", "max queue wait"}, rows)
}

// resolveProfile returns the DEV_SESSION profile with the name.
func resolveProfile(ctx context.Context, c *sandrun.Client, org, name string) (*sandrunv1.DevSessionProfile, error) {
	for p, err := range c.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: org, PageSize: 200}) {
		if err != nil {
			return nil, err
		}
		if p.GetName() == name {
			return p, nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no dev session profile is named %q; 'sandrun session profiles' lists them", name))
}

func (a *app) sessionCreate(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	label := fs.String("label", "", "label for display (at most 100 characters)")
	var wait stringFlag
	fs.Var(&wait, "wait", "positive duration to wait for the session to run or end, for example 10m")
	rest, err := a.positional(fs, args, "profile-name")
	if err != nil {
		return err
	}
	d, err := parseSessionWaitBound("wait", wait)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	prof, err := resolveProfile(ctx, c, org, rest[0])
	if err != nil {
		return err
	}
	res, err := c.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: prof.GetRunnerProfileId(), Label: *label}))
	if err != nil {
		return err
	}
	s := res.Msg.GetDevSession()
	if d == 0 {
		return a.printMessage(s)
	}
	return a.waitAndPrint(ctx, c, org, s.GetDevSessionId(), d, s)
}

func parseSessionWaitBound(name string, bound stringFlag) (time.Duration, error) {
	if !bound.set {
		return 0, nil
	}
	d, err := parseDuration(name, bound.v)
	if err != nil {
		return 0, err
	}
	if d == 0 {
		return 0, usageErr("--%s: duration must be positive", name)
	}
	return d, nil
}

// waitAndPrint reports the outcome of a dev session wait. For create, it
// prints the latest session even on failure and falls back to the created
// session if polling did not read one.
func (a *app) waitAndPrint(ctx context.Context, c *sandrun.Client, org, id string, d time.Duration, created *sandrunv1.DevSession) error {
	wctx := ctx
	if d > 0 {
		var cancel context.CancelFunc
		wctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	s, err := c.WaitDevSession(wctx, sandrun.WaitDevSessionParams{OrganizationID: org, DevSessionID: id})
	if s == nil {
		s = created
	}
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil && s != nil {
		err = nil
	}
	if err != nil && created == nil {
		return err
	}
	printErr := a.printMessage(s)
	if err != nil {
		return err
	}
	if printErr != nil {
		return printErr
	}
	switch {
	case s.GetState() == sandrunv1.RequestState_REQUEST_STATE_RUNNING:
		return nil
	case sandrun.IsTerminalState(s.GetState()):
		return &exitError{code: ExitError, msg: fmt.Sprintf("the dev session ended: %s (%s)", enumName(s.GetState()), enumName(s.GetEndReason()))}
	}
	return &exitError{code: ExitError, msg: fmt.Sprintf("the dev session is still %s after %s", enumName(s.GetState()), d)}
}

func (a *app) sessionWait(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	var timeout stringFlag
	fs.Var(&timeout, "timeout", "positive duration after which to stop waiting (default: no limit)")
	rest, err := a.positional(fs, args, "session-id")
	if err != nil {
		return err
	}
	d, err := parseSessionWaitBound("timeout", timeout)
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	return a.waitAndPrint(ctx, c, org, rest[0], d, nil)
}

func (a *app) sessionList(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	all := fs.Bool("all", false, "list the dev sessions of every member, not only the caller's")
	ended := fs.Bool("include-ended", false, "include ended dev sessions")
	if _, err := a.positional(fs, args); err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	req := &sandrunv1.ListDevSessionsRequest{OrganizationId: org, PageSize: 200, IncludeEnded: *ended}
	if !*all {
		req.Owner = &sandrunv1.ListDevSessionsRequest_OwnedByCaller{OwnedByCaller: true}
	}
	items, err := sandrun.Collect(c.AllDevSessions(ctx, req))
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(items))
	for _, s := range items {
		rows = append(rows, sessionRow(s))
	}
	return a.printList(&sandrunv1.ListDevSessionsResponse{DevSessions: items}, sessionHeaders, rows)
}

func (a *app) sessionGet(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args, "session-id")
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.DevSessions().GetDevSession(ctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetDevSession())
}

func (a *app) sessionDelete(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args, "session-id")
	if err != nil {
		return err
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.DevSessions().DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: org, DevSessionId: rest[0]}))
	if err != nil {
		return err
	}
	return a.printMessage(res.Msg.GetDevSession())
}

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
		return usageErr("usage: %s", commandUsage(name, nil))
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
	rest, err := a.positional(fs, args, "session-id", "exec-id")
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
// The goroutine writes a copy of the data, so the caller can reuse its buffer as
// soon as Write returns.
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
	// The abandoned write keeps reading its buffer after Write returns, while
	// the caller may already reuse p. Write a private copy; n and err still
	// describe len(p).
	buf := append([]byte(nil), p...)
	done := make(chan result, 1)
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
	writeErr       error
	outW, errW     *cancelableWriter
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

// stderrAbandoned reports whether an interrupt abandoned a write to the standard
// error stream of the command. The stream may still be blocked, so the CLI must
// not write its own diagnostic to standard error.
func (w *execWriter) stderrAbandoned() bool {
	return w.errW != nil && w.errW.abandoned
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
	err := w.writeEvent(ev)
	if errors.Is(err, errOutputAbandoned) {
		// The interrupt ended the wait for a blocked write. Do not record it as
		// a write failure, so finishExec reports the interrupt. The event was
		// not acknowledged: restore the decoder state so the resume offsets
		// stay at the last acknowledged byte. The SDK wraps the error in
		// ExecStreamError to retain its own offsets.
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
		return a.warnf("output was lost: %s", strings.Join(parts, " and "))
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
	// Keep the pending bytes until the write succeeds: an interrupt that
	// abandons it must leave them for the resume offsets.
	if err := w.writeOutput(kind, execID, offset, string(utf8.RuneError)); err != nil {
		return err
	}
	stream.invalidRun = false
	stream.pending = stream.pending[:0]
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

// finishExec maps an exec result to the exit status of the ownsand sandbox
// exec rules.
func (a *app) finishExec(ctx context.Context, session string, w *execWriter, res *sandrun.ExecResult, err error) error {
	if w.writeErr != nil {
		return &exitError{code: ExitError, msg: w.writeErr.Error()}
	}
	jsonMode := a.fmt == FormatJSON
	if err != nil {
		var se *sandrun.ExecStreamError
		if !errors.As(err, &se) {
			// The server rejected the exec before it ran.
			return err
		}
		if ctx.Err() != nil {
			msg := "interrupted. Command start is unconfirmed. Check with: "
			if se.Started {
				msg = "interrupted. Detached from the output stream after the command started. Continue with: "
			}
			return a.interruptedExit(session, w, se.ExecID, se.StdoutOffset, se.StderrOffset, msg)
		}
		if jsonMode {
			if err := w.flushAll(se.ExecID); err != nil {
				return a.finalWriteError(session, w, se.ExecID, se.StdoutOffset, se.StderrOffset, err)
			}
			obj := map[string]any{"event": "stream_error", "exec_id": se.ExecID, "message": describeError(se.Err), "stdout_offset": se.StdoutOffset, "stderr_offset": se.StderrOffset, "outcome_unknown": se.OutcomeUnknown}
			if werr := writeJSON(w.stdoutWriter(), obj); werr != nil {
				return a.finalWriteError(session, w, se.ExecID, se.StdoutOffset, se.StderrOffset, werr)
			}
			return &exitError{code: ExitDataPath}
		}
		return &exitError{code: ExitDataPath, msg: "exec stream: " + describeError(err)}
	}
	a.logger.Debug("sandrun exec ended", "exec_id", res.ExecID, "result", res.Kind.String())
	if jsonMode {
		if err := w.flushAll(res.ExecID); err != nil {
			return a.finalWriteError(session, w, res.ExecID, res.StdoutOffset, res.StderrOffset, err)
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
			obj["reason"] = enumName(res.FailureReason)
			obj["message"] = res.FailureMessage
		case sandrun.ExecResultSandboxEnded:
			obj["reason"] = res.SandboxEndReason
		}
		if err := writeJSON(w.stdoutWriter(), obj); err != nil {
			return a.finalWriteError(session, w, res.ExecID, res.StdoutOffset, res.StderrOffset, err)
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
		a.errorf("the command could not start (%s): %s", enumName(res.FailureReason), res.FailureMessage)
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

// interruptedExit returns the exit of an interrupt with a resume command for
// the exec. In JSON mode, bytes that the decoder still holds are not
// acknowledged, so the offsets start at their first byte. When the interrupt
// abandoned a write to the standard error stream of the command, that stream
// can still be blocked: the exit then carries no message, so the CLI writes
// nothing more to it.
func (a *app) interruptedExit(session string, w *execWriter, execID string, stdoutOffset, stderrOffset int64, msg string) error {
	if w.stderrAbandoned() {
		return &exitError{code: ExitInterrupted}
	}
	if a.fmt == FormatJSON {
		stdoutOffset = w.stdout.resumeOffset(stdoutOffset)
		stderrOffset = w.stderr.resumeOffset(stderrOffset)
	}
	return &exitError{code: ExitInterrupted, msg: msg + a.attachCommand(session, execID, stdoutOffset, stderrOffset)}
}

// finalWriteError maps the failure of a final JSON write. A write that the
// interrupt abandoned exits with the interrupt status and a resume command;
// every other failure is a local write failure and keeps its own error.
func (a *app) finalWriteError(session string, w *execWriter, execID string, stdoutOffset, stderrOffset int64, err error) error {
	if !errors.Is(err, errOutputAbandoned) {
		return err
	}
	return a.interruptedExit(session, w, execID, stdoutOffset, stderrOffset,
		"interrupted. The final output was not delivered. Continue with: ")
}

func (a *app) attachCommand(sessionID, execID string, stdoutOffset, stderrOffset int64) string {
	windows := runtime.GOOS == "windows"
	args := []string{"sandrun", "session", "attach", quoteAttachArg(sessionID, windows), quoteAttachArg(execID, windows)}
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

// Transfers.

func (a *app) progress(prefix string) func(sandrun.TransferProgress) {
	if a.fmt == FormatJSON {
		return nil
	}
	last := sandrun.TransferPhase(0)
	return func(p sandrun.TransferProgress) {
		if p.Phase != last && p.Phase != sandrun.TransferDone {
			last = p.Phase
			fmt.Fprintf(a.env.Stderr, "%s: %s\n", prefix, p.Phase)
		}
	}
}

func (a *app) sessionSync(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	force := fs.Bool("force", false, "remove a sync lock that a stopped sync left")
	rest, err := a.parse(fs, args)
	if err != nil {
		return err
	}
	if len(rest) < 1 || len(rest) > 2 {
		return usageErr("usage: sandrun session sync [flags] <session-id> [<local-dir>]")
	}
	var dir string
	if len(rest) == 2 {
		dir = rest[1]
	}
	if !filepath.IsAbs(dir) {
		wd, err := a.env.Getwd()
		if err != nil {
			return err
		}
		dir = syncpath.FromWorkDir(wd, dir)
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Sync(ctx, sandrun.SyncParams{OrganizationID: org, DevSessionID: rest[0], LocalDir: dir, Force: *force, Progress: a.progress("sync")})
	if err != nil {
		return err
	}
	if a.fmt == FormatJSON {
		return writeJSON(a.env.Stdout, res)
	}
	for _, w := range res.Warnings {
		a.warnf("%s", w)
	}
	for _, s := range res.Submodules {
		a.warnf("skipped the submodule or nested repository %s", s)
	}
	_, err = fmt.Fprintf(a.env.Stdout, "Uploaded %d, deleted %d and skipped %d files; sent %s bytes.\n", res.Uploaded, res.Deleted, res.Skipped, strconv.FormatInt(res.BytesSent, 10))
	return err
}

func (a *app) sessionDownload(ctx context.Context, name string, args []string) error {
	fs := a.newFlags(name)
	rest, err := a.positional(fs, args, sessionDownloadOperands...)
	if err != nil {
		return err
	}
	local := rest[2]
	if local == "" {
		return usageErr("local-path must not be empty")
	}
	if !filepath.IsAbs(local) {
		wd, err := a.env.Getwd()
		if err != nil {
			return err
		}
		local = syncpath.FromWorkDir(wd, local)
	}
	org, c, err := a.orgSetup()
	if err != nil {
		return err
	}
	res, err := c.Download(ctx, sandrun.DownloadParams{OrganizationID: org, DevSessionID: rest[0], GuestPath: rest[1], LocalPath: local, Progress: a.progress("download")})
	if err != nil {
		return err
	}
	if a.fmt == FormatJSON {
		return writeJSON(a.env.Stdout, res)
	}
	for _, w := range res.Warnings {
		a.warnf("%s", w)
	}
	_, err = fmt.Fprintf(a.env.Stdout, "Downloaded %d files (%d bytes) to %s.\n", res.Files, res.Bytes, safeText(res.LocalPath))
	return err
}
