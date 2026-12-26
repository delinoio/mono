// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// MaxWait is the longest wait of one tool call. OpenAI Codex stops an MCP
// tool call after 60 seconds by default, so 50 seconds leaves time for the
// response.
const MaxWait = 50 * time.Second

var errToolDeadline = errors.New("tool deadline exceeded")

// responseMargin leaves time for the MCP handler to serialize its response
// before the enclosing tool deadline expires.
const responseMargin = 10 * time.Millisecond

// waitDuration validates a wait_seconds argument: 0 to 50, default 50.
func (s *Server) waitDuration(v *int) (time.Duration, error) {
	if v == nil {
		return s.cfg.maxWait, nil
	}
	if *v < 0 || *v > int(MaxWait/time.Second) {
		return 0, invalid("wait_seconds must be between 0 and %d", int(MaxWait/time.Second))
	}
	return min(time.Duration(*v)*time.Second, s.cfg.maxWait), nil
}

// toolDeadlineKey stores the tool's absolute deadline.
type toolDeadlineKey struct{}

// toolDeadlineHandoffKey is the context key of a *toolDeadlineHandoff.
type toolDeadlineHandoffKey struct{}

// toolDeadlineHandoff is closed by a handler of withToolDeadline when the
// rest of the handler returns promptly at the tool deadline with its own
// outcome.
type toolDeadlineHandoff struct {
	ch   chan struct{}
	once sync.Once
	// caller is the context of the call without the tool deadline.
	caller context.Context
}

// handOffToolDeadline tells withToolDeadline that the handler no longer
// waits for work that ignores the context, such as a blocked local
// credential read. withToolDeadline then waits for the handler at the
// deadline and returns its outcome, for example an exec ID, transfer ID or
// unconfirmed exec start, in place of a bare deadline error. Call it
// before the handler checks the context after client setup.
func handOffToolDeadline(ctx context.Context) {
	if h, ok := ctx.Value(toolDeadlineHandoffKey{}).(*toolDeadlineHandoff); ok {
		h.once.Do(func() { close(h.ch) })
	}
}

// callerEnded reports the error of a caller context that ended before a
// handler completed at completed, or nil when the completed result is still
// timely. A caller deadline ends at its cutoff even when the timer has yet to
// publish the context error, so a handler that completes at or after the
// cutoff is late. A result that completed before the cutoff stays timely
// when the select runs after it. Cancellation has no known time, so a
// canceled caller always wins.
func callerEnded(caller context.Context, completed time.Time) error {
	err := caller.Err()
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if deadline, ok := caller.Deadline(); ok {
		if !completed.Before(deadline) {
			return context.DeadlineExceeded
		}
		return nil
	}
	return err
}

// toolCallerEnded applies callerEnded to the caller context of a handler of
// withToolDeadline, whose ctx adds the tool deadline to it. A handler that
// handed off the deadline uses it where the end of the caller must win over
// its own outcome. A handler without the wrapper has ctx as its caller
// context.
func toolCallerEnded(ctx context.Context, completed time.Time) error {
	if h, ok := ctx.Value(toolDeadlineHandoffKey{}).(*toolDeadlineHandoff); ok {
		return callerEnded(h.caller, completed)
	}
	return callerEnded(ctx, completed)
}

// toolOutcome is what a tool handler returned and when it returned.
type toolOutcome[Out any] struct {
	result    *mcp.CallToolResult
	output    Out
	err       error
	completed time.Time
}

// awaitToolOutcome waits for the outcome of a handler of withToolDeadline
// under ctx, which carries the tool deadline, and applies one result policy
// for every ordering of the handler's completion and the end of ctx, so the
// select order never changes it:
//   - A handler that handed off the deadline returns its own outcome, even
//     after the deadline. It applies the end of the caller to that outcome
//     itself where the caller must win (see runWithWait and
//     startedTransferResult).
//   - A completed result is returned, including one that completed at the
//     tool deadline, unless the caller's own context ended first. Then the
//     caller's error wins.
//   - A result that completed strictly after the tool deadline returns the
//     deadline error, because the call was still pending at the deadline.
//     The wrapper can receive such a result before it observes the end of
//     ctx.
//   - A call that is still pending when ctx ends returns the context error
//     at once.
func awaitToolOutcome[Out any](ctx, caller context.Context, done <-chan toolOutcome[Out], handoff *toolDeadlineHandoff) (*mcp.CallToolResult, Out, error) {
	var result toolOutcome[Out]
	select {
	case result = <-done:
	case <-ctx.Done():
		// Preserve an operation result that arrived at the deadline. In
		// particular, a started transfer returns its ID and progress here.
		select {
		case result = <-done:
		case <-handoff.ch:
			// The operation wait of the handler ends at the deadline too,
			// but a slow timer or scheduler can let this select run
			// first. The handler returns at once, so wait for its result.
			result = <-done
		default:
			var zero Out
			return nil, zero, toolError(ctx.Err())
		}
	}
	select {
	case <-handoff.ch:
		// The handler chose its outcome for the deadline itself. It closes
		// the handoff before it returns, so a result implies the closed
		// channel.
		return result.result, result.output, result.err
	default:
	}
	if err := callerEnded(caller, result.completed); err != nil {
		var zero Out
		return nil, zero, toolError(err)
	}
	// A handler that completed after the tool deadline was still pending at
	// the deadline, even when its result is ready before the select above
	// observes the end of ctx. A result at the deadline stays timely.
	if tool, ok := ctx.Value(toolDeadlineKey{}).(time.Time); ok && result.completed.After(tool) {
		var zero Out
		return nil, zero, toolError(context.DeadlineExceeded)
	}
	return result.result, result.output, result.err
}

// withToolDeadline passes one deadline through every RPC and lets the tool
// return on time even if a local credential read or write is still blocked.
// awaitToolOutcome owns the result policy.
func withToolDeadline[In, Out any](wait time.Duration, handler mcp.ToolHandlerFor[In, Out]) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		caller := ctx
		deadline := time.Now().Add(wait)
		ctx, cancel := context.WithDeadlineCause(ctx, deadline, errToolDeadline)
		defer cancel()
		ctx = context.WithValue(ctx, toolDeadlineKey{}, deadline)
		handoff := &toolDeadlineHandoff{ch: make(chan struct{}), caller: caller}
		ctx = context.WithValue(ctx, toolDeadlineHandoffKey{}, handoff)
		done := make(chan toolOutcome[Out], 1)
		go func() {
			result, output, err := handler(ctx, req, in)
			done <- toolOutcome[Out]{result: result, output: output, err: err, completed: time.Now()}
		}()
		return awaitToolOutcome(ctx, caller, done, handoff)
	}
}

// trackHandler counts the running calls of handler in wg. withToolDeadline
// returns at the deadline while its handler can still be running, so the
// count is the only signal that the handler has settled.
func trackHandler[In, Out any](wg *sync.WaitGroup, handler mcp.ToolHandlerFor[In, Out]) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		wg.Add(1)
		defer wg.Done()
		return handler(ctx, req, in)
	}
}

// remainingWait keeps a requested operation wait inside the absolute tool
// deadline, including time spent acquiring the SDK client.
func remainingWait(ctx context.Context, wait time.Duration) time.Duration {
	if deadline, ok := ctx.Deadline(); ok {
		return min(wait, max(time.Duration(0), time.Until(deadline)-responseMargin))
	}
	return wait
}

// toolDeadlineExpired reports whether the withToolDeadline deadline ended ctx.
func toolDeadlineExpired(ctx context.Context) bool {
	return ctx.Err() != nil && errors.Is(context.Cause(ctx), errToolDeadline)
}

// callerCutoff returns the caller's deadline and reports whether it ends a
// call of withToolDeadline before the tool deadline does.
func callerCutoff(ctx context.Context) (time.Time, bool) {
	tool, ok := ctx.Value(toolDeadlineKey{}).(time.Time)
	if !ok {
		return time.Time{}, false
	}
	effective, ok := ctx.Deadline()
	return effective, ok && effective.Before(tool)
}

// peerDeadlineSlack bounds how early the peer can end a stream with
// deadline_exceeded before the tool deadline. Connect sends the remaining
// time as whole milliseconds, rounded down, and the peer starts counting
// when the request arrives, so the peer's deadline is at most 1 ms before
// ours. On a slow runner the peer's error can reach fn before the local
// deadline timer runs.
const peerDeadlineSlack = time.Millisecond

// toolDeadlineReached reports whether the tool deadline ended ctx or is
// within peerDeadlineSlack, so that a deadline_exceeded error of the stream
// is the same deadline as seen by the peer. The caller must use it only
// for errors that a deadline can cause.
func toolDeadlineReached(ctx context.Context) bool {
	if ctx.Err() != nil {
		return toolDeadlineExpired(ctx)
	}
	deadline, ok := ctx.Value(toolDeadlineKey{}).(time.Time)
	if !ok {
		return false
	}
	// The peer uses the effective deadline. An earlier caller deadline can
	// fall within the same rounding window as the tool deadline.
	if _, earlier := callerCutoff(ctx); earlier {
		return false
	}
	return time.Until(deadline) <= peerDeadlineSlack
}
