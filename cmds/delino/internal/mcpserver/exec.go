// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// confirmationGrace bounds the extra wait for the first exec or attach
// response before the tool can report the command as running.
const confirmationGrace = 10 * time.Second

const maxExecTimeoutSeconds = math.MaxInt64 / int64(time.Second)

type execArgs struct {
	SessionID      string            `json:"session_id" jsonschema:"the dev session ID"`
	Command        []string          `json:"command" jsonschema:"the argument array; the first element is the program"`
	Cwd            string            `json:"cwd,omitempty" jsonschema:"working directory: an absolute guest path or a path relative to the workspace path"`
	Env            map[string]string `json:"env,omitempty" jsonschema:"environment variables for the command"`
	TimeoutSeconds int64             `json:"timeout_seconds,omitempty" jsonschema:"seconds before the command is stopped, 0 to 9223372036 inclusive; 0 means no timeout"`
	WaitSeconds    *int              `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for the command to end, 0 to 50, default 50"`
}

type execOutputArgs struct {
	SessionID    string                   `json:"session_id" jsonschema:"the dev session ID"`
	ExecID       string                   `json:"exec_id" jsonschema:"the exec_id of an exec result"`
	StdoutOffset execOutputOffsetArgument `json:"stdout_offset" jsonschema:"the next stdout byte offset (next_stdout_offset of the last result)"`
	StderrOffset execOutputOffsetArgument `json:"stderr_offset" jsonschema:"the next stderr byte offset (next_stderr_offset of the last result)"`
	WaitSeconds  *int                     `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for more output or the end, 0 to 50, default 50"`
}

// errExecUnconfirmed is returned by runWithWait when the wait and grace
// period end before a callback or a definite outcome.
var errExecUnconfirmed = errors.New("exec unconfirmed")

type execOutcome struct {
	res *sandrun.ExecResult
	err error
	// completed is when fn returned.
	completed time.Time
}

// runWithWait waits for fn to return. After wait, it allows up to
// confirmationGrace for the first callback or outcome, within MaxWait
// overall. It then cancels the stream without waiting for SDK cleanup.
// The command can keep running in the guest. Without confirmation,
// runWithWait returns errExecUnconfirmed.
//
// The wait ends only responseMargin before the tool deadline, so on a slow
// runner the tool deadline can expire first. Then fn can also fail with
// that deadline, and the peer can end the stream with its copy of the
// deadline just before the local timer runs (see peerDeadlineSlack). Each
// such case gives the same outcome as an expired wait: running after a
// confirmation, errExecUnconfirmed otherwise.
//
// An earlier caller deadline is different: an outcome that completes at or
// after it, including an ended wait, is context.DeadlineExceeded. An outcome
// of fn that completed before it stays eligible, even when runWithWait reads
// it later. The select order never changes this. The handlers hand off the
// tool deadline, so withToolDeadline does not apply this policy for them.
func (s *Server) runWithWait(ctx context.Context, wait time.Duration, col *collector, fn func(context.Context) (*sandrun.ExecResult, error)) (*sandrun.ExecResult, error) {
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	graceDeadline := time.Now().Add(min(wait+confirmationGrace, remainingWait(ctx, s.cfg.maxWait)))
	timer := time.NewTimer(wait)
	defer timer.Stop()
	// A worker that finishes after the tool returns can still send its outcome.
	done := make(chan execOutcome, 1)
	go func() {
		res, err := fn(sctx)
		done <- execOutcome{res: res, err: err, completed: time.Now()}
	}()
	// late reports whether an outcome that completed at completed missed an
	// earlier caller deadline, whether or not its timer has fired.
	late := func(completed time.Time) bool {
		cutoff, ok := callerCutoff(ctx)
		return ok && !completed.Before(cutoff)
	}
	waitEnded := func() (*sandrun.ExecResult, error) {
		if late(time.Now()) {
			return nil, context.DeadlineExceeded
		}
		if col.hasConfirmation() {
			return nil, nil // still running
		}
		return nil, errExecUnconfirmed
	}
	// finished handles an outcome of fn. An error that the tool deadline
	// caused through sctx is not a definite outcome of the exec.
	finished := func(o execOutcome) (*sandrun.ExecResult, error) {
		if late(o.completed) {
			return nil, context.DeadlineExceeded
		}
		if o.err != nil && toolDeadlineReached(ctx) &&
			(errors.Is(o.err, context.DeadlineExceeded) || connect.CodeOf(o.err) == connect.CodeDeadlineExceeded) {
			return waitEnded()
		}
		return o.res, o.err
	}
	// ended handles the end of the caller or tool context.
	ended := func() (*sandrun.ExecResult, error) {
		if toolDeadlineExpired(ctx) {
			return waitEnded()
		}
		if _, ok := callerCutoff(ctx); ok && errors.Is(ctx.Err(), context.DeadlineExceeded) {
			// The outcome can be ready together with the deadline.
			// finished keeps it only if it completed in time.
			select {
			case o := <-done:
				// The cancel call below can interrupt fn.
				if !errors.Is(o.err, context.Canceled) {
					return finished(o)
				}
			default:
			}
		}
		return nil, ctx.Err()
	}
	select {
	case o := <-done:
		return finished(o)
	case <-ctx.Done():
		return ended()
	case <-timer.C:
	}
	timer.Reset(time.Until(graceDeadline))
	select {
	case o := <-done:
		return finished(o)
	case <-ctx.Done():
		return ended()
	case <-col.confirmed:
	case <-timer.C:
	}
	cancel()
	if ctx.Err() != nil {
		return ended()
	}
	select {
	case o := <-done:
		// The tool's cancellation can interrupt credential acquisition or the stream.
		if !errors.Is(o.err, context.Canceled) {
			return finished(o)
		}
	default:
	}
	return waitEnded()
}

func (s *Server) exec(ctx context.Context, _ *mcp.CallToolRequest, in execArgs) (*mcp.CallToolResult, execResult, error) {
	wait, err := s.waitDuration(in.WaitSeconds)
	if err != nil {
		return nil, execResult{}, err
	}
	if len(in.Command) == 0 {
		return nil, execResult{}, invalid("command must have at least one element")
	}
	if in.TimeoutSeconds < 0 {
		return nil, execResult{}, invalid("timeout_seconds must not be negative")
	}
	if in.TimeoutSeconds > maxExecTimeoutSeconds {
		return nil, execResult{}, invalid("timeout_seconds must be between 0 and %d", maxExecTimeoutSeconds)
	}
	c, err := s.client(ctx)
	if err != nil {
		return nil, execResult{}, err
	}
	handOffToolDeadline(ctx)
	if err := ctx.Err(); err != nil {
		return nil, execResult{}, toolError(err)
	}
	wait = remainingWait(ctx, wait)
	env, missing, aliases := s.execEnvironment(in.Env)
	execID, err := uuidv7.NewString()
	if err != nil {
		return nil, execResult{}, toolError(err)
	}
	col := newCollector(0, 0)
	var guestOSResolved atomic.Bool
	res, err := s.runWithWait(ctx, wait, col, func(sctx context.Context) (*sandrun.ExecResult, error) {
		if len(aliases) != 0 {
			session, err := c.DevSessions().GetDevSession(sctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{
				OrganizationId: s.cfg.OrganizationID, DevSessionId: in.SessionID,
			}))
			if err != nil {
				return nil, err
			}
			switch session.Msg.GetDevSession().GetGuestOs() {
			case sandrunv1.GuestOs_GUEST_OS_WINDOWS:
				for _, name := range aliases {
					delete(env, name)
				}
			case sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS:
			default:
				return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("cannot determine the dev session guest OS for environment precedence"))
			}
			guestOSResolved.Store(true)
		}
		if err := sctx.Err(); err != nil {
			return nil, err
		}
		s.cfg.Logger.InfoContext(sctx, "delino sandrun mcp exec", "dev_session_id", in.SessionID, "exec_id", execID)
		return c.Exec(sctx, sandrun.ExecParams{
			OrganizationID: s.cfg.OrganizationID, DevSessionID: in.SessionID, ExecID: execID,
			Command: in.Command, Env: env, WorkingDirectory: in.Cwd,
			Timeout: time.Duration(in.TimeoutSeconds) * time.Second, OnEvent: col.on,
		})
	})
	if errors.Is(err, errExecUnconfirmed) {
		if len(aliases) != 0 && !guestOSResolved.Load() {
			return nil, execResult{}, toolError(connect.NewError(connect.CodeDeadlineExceeded,
				errors.New("the dev session guest OS lookup did not finish before the exec wait expired")))
		}
		s.cfg.Logger.WarnContext(ctx, "delino sandrun mcp exec start unconfirmed", "dev_session_id", in.SessionID, "exec_id", execID)
		return nil, execResult{}, toolError(connect.NewError(connect.CodeDeadlineExceeded, fmt.Errorf(
			"exec %s did not confirm its start before the wait expired, so it may or may not have started; exec_output with this exec_id returns not_found if it did not start", execID)))
	}
	if err != nil {
		var streamErr *sandrun.ExecStreamError
		var status *connect.Error
		if errors.As(err, &streamErr) && errors.As(streamErr, &status) {
			message := fmt.Sprintf("%s\nExec result unavailable for exec_id %s.", toolError(status), streamErr.ExecID)
			if streamErr.OutcomeUnknown {
				message += " The command outcome is unknown."
			}
			return nil, execResult{}, errors.New(message +
				" Call exec_output with the same session_id and exec_id, stdout_offset 0, and stderr_offset 0 to read retained output and the result.")
		}
		return nil, execResult{}, toolError(err)
	}
	out := col.result(execID, res)
	out.MissingEnv = missing
	return nil, out, nil
}

// execEnvironment overlays configured values and reports tool keys that
// match a configured key only after Windows case folding.
func (s *Server) execEnvironment(toolEnv map[string]string) (env map[string]string, missing, aliases []string) {
	env = make(map[string]string, len(toolEnv))
	for name, value := range toolEnv {
		env[name] = value
	}

	configured := map[string]struct{}{}
	folded := map[string]struct{}{}
	for _, name := range s.cfg.PassEnv {
		if value, ok := s.cfg.LookupEnv(name); ok {
			env[name] = value
			configured[name] = struct{}{}
			// Match OwnSand's Windows guest helper and os/exec.
			folded[strings.ToLower(name)] = struct{}{}
		} else {
			delete(env, name)
			missing = append(missing, name)
		}
	}
	sort.Strings(missing)
	if len(folded) != 0 {
		for name := range env {
			if _, exact := configured[name]; exact {
				continue
			}
			if _, collision := folded[strings.ToLower(name)]; collision {
				aliases = append(aliases, name)
			}
		}
	}
	return env, missing, aliases
}

func (s *Server) execOutput(ctx context.Context, req *mcp.CallToolRequest, in execOutputArgs) (*mcp.CallToolResult, execResult, error) {
	wait, err := s.waitDuration(in.WaitSeconds)
	if err != nil {
		return nil, execResult{}, err
	}
	if in.ExecID == "" {
		return nil, execResult{}, invalid("exec_id is required")
	}
	stdoutOffset, stderrOffset, err := execOutputOffsets(req.Params.Arguments)
	if err != nil {
		return nil, execResult{}, err
	}
	c, err := s.client(ctx)
	if err != nil {
		return nil, execResult{}, err
	}
	handOffToolDeadline(ctx)
	if err := ctx.Err(); err != nil {
		return nil, execResult{}, toolError(err)
	}
	wait = remainingWait(ctx, wait)
	col := newCollector(stdoutOffset, stderrOffset)
	res, err := s.runWithWait(ctx, wait, col, func(sctx context.Context) (*sandrun.ExecResult, error) {
		return c.AttachExec(sctx, sandrun.AttachParams{
			OrganizationID: s.cfg.OrganizationID, DevSessionID: in.SessionID, ExecID: in.ExecID,
			StdoutOffset: stdoutOffset, StderrOffset: stderrOffset, OnEvent: col.on,
		})
	})
	if errors.Is(err, errExecUnconfirmed) {
		return nil, execResult{}, toolError(connect.NewError(connect.CodeDeadlineExceeded, fmt.Errorf(
			"exec_output did not confirm exec %s before the wait expired. Retry with the same exec_id, stdout_offset %d, and stderr_offset %d.",
			in.ExecID, stdoutOffset, stderrOffset)))
	}
	if err != nil {
		return nil, execResult{}, toolError(err)
	}
	return nil, col.result(in.ExecID, res), nil
}
