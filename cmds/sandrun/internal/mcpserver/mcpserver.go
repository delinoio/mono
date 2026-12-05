// SPDX-License-Identifier: Apache-2.0

// Package mcpserver implements the sandrun mcp MCP server: the dev session
// functions of the SandRun CLI as MCP tools for one coding agent, over
// standard input and output. The owning contract is the "MCP server"
// section of docs/cmds-sandrun-cli-foundation.md.
//
// The server never returns token, API key or --pass-env values in tool
// results, and its logs never contain them, command arguments,
// environment values, command output or file contents.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/delinoio/mono/cmds/sandrun/internal/syncpath"
	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// MaxWait is the longest wait of one tool call. OpenAI Codex stops an MCP
// tool call after 60 seconds by default, so 50 seconds leaves time for the
// response.
const MaxWait = 50 * time.Second

// Output windowing of exec results: the first 8 KiB and the last 24 KiB of
// the new output of each stream.
const (
	headBytes = 8 << 10
	tailBytes = 24 << 10
)

// confirmationGrace bounds the extra wait for the first exec or attach
// response before the tool can report the command as running.
const confirmationGrace = 10 * time.Second

const transferHistoryLimit = 64

// transferDrainTimeout bounds how long Run waits for canceled transfer
// workers at shutdown. A canceled sync or download releases its guest sync
// lock and removes its staging directory with a few cleanup RPCs on a
// context that outlives the cancellation, so the workers need a short grace
// period before the process exits. A worker that cannot finish (for example,
// the cleanup RPC hangs) never delays the exit beyond this bound.
const transferDrainTimeout = 10 * time.Second

var errToolDeadline = errors.New("tool deadline exceeded")

// responseMargin leaves time for the MCP handler to serialize its response
// before the enclosing tool deadline expires.
const responseMargin = 10 * time.Millisecond

// Config configures a Server.
type Config struct {
	// Client returns the SDK client. It returns an error when no credential
	// is usable. Use the context when waiting to initialize a shared client.
	Client func(context.Context) (*sandrun.Client, error)
	// OrganizationID is the organization of every tool.
	OrganizationID string
	// PassEnv names local environment variables that every exec receives.
	PassEnv []string
	// LookupEnv reads the server's own environment at exec time.
	LookupEnv func(string) (string, bool)
	// WorkDir is the server's working directory, the default sync path and
	// the base of relative local paths.
	WorkDir string
	// Version is the server version.
	Version string
	// Logger receives the server logs (standard error).
	Logger *slog.Logger
	// maxWait overrides MaxWait in tests.
	maxWait time.Duration
	// drainTimeout overrides transferDrainTimeout in tests.
	drainTimeout time.Duration
	// afterTransferWait runs in awaitTransfer right after the wait ends and
	// before any other post-wait work. Tests use it to stage the registry
	// state that the waiter observes when it resumes; production leaves it nil.
	afterTransferWait func()
}

// Server is the MCP server.
type Server struct {
	cfg    Config
	mcp    *mcp.Server
	ctx    context.Context
	cancel context.CancelFunc

	// transferWorkers counts the running transfer workers. startTransfer adds
	// to it under mu until closed is set, so the drain in Run never races an
	// Add with Wait.
	transferWorkers sync.WaitGroup
	// handlers counts the tool handlers that run behind withToolDeadline,
	// including those that outlive their tool deadline. Tests join on it.
	handlers sync.WaitGroup

	mu               sync.Mutex
	closed           bool
	transfers        map[string]*transfer
	completeIDs      [transferHistoryLimit]string
	nextCompleteSlot int
}

// New returns a server.
func New(cfg Config) *Server {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.maxWait == 0 {
		cfg.maxWait = MaxWait
	}
	if cfg.drainTimeout == 0 {
		cfg.drainTimeout = transferDrainTimeout
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{cfg: cfg, ctx: ctx, cancel: cancel, transfers: map[string]*transfer{}}
	s.mcp = mcp.NewServer(&mcp.Implementation{Name: "sandrun", Title: "SandRun dev sessions", Version: cfg.Version}, &mcp.ServerOptions{
		Instructions: "Dev sessions are sandboxes with another guest OS (Linux, macOS or Windows) on the team's SandRun device pool. " +
			"Call list_profiles, create_session and wait_session until the state is RUNNING, then sync the local working tree, " +
			"run builds and tests with exec, read more output with exec_output, and copy results back with download. " +
			"Tool calls wait at most 50 seconds; call wait_session, exec_output or transfer_status again while work continues. " +
			"Delete the session with delete_session when you are done.",
		Logger: cfg.Logger,
	})
	s.mcp.AddReceivingMiddleware(validateToolArguments)
	s.register()
	return s
}

// Run serves MCP on t until the client disconnects or ctx ends. Background
// transfers are canceled on either event. After the transport ends, Run
// waits up to the drain timeout for the canceled transfer workers, so a sync
// releases its guest lock and a download removes its staging directory
// before the caller exits the process. The wait never forces termination:
// when a worker does not finish in time, Run logs it and returns.
func (s *Server) Run(ctx context.Context, t mcp.Transport) error {
	defer s.cancel()
	// The SDK waits for active handlers during graceful shutdown.
	stop := context.AfterFunc(ctx, s.cancel)
	defer stop()
	err := s.mcp.Run(ctx, t)
	s.drainTransfers()
	return err
}

// drainTransfers cancels the transfers, rejects new ones and waits up to the
// drain timeout for the running workers to return.
func (s *Server) drainTransfers() {
	s.cancel()
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()

	drained := make(chan struct{})
	go func() {
		s.transferWorkers.Wait()
		close(drained)
	}()
	timer := time.NewTimer(s.cfg.drainTimeout)
	defer timer.Stop()
	select {
	case <-drained:
	case <-timer.C:
		s.cfg.Logger.Warn("sandrun mcp transfers did not stop before the shutdown drain ended", "drain_timeout", s.cfg.drainTimeout.String())
	}
}

// Connect connects the server to one transport without blocking (tests).
func (s *Server) Connect(ctx context.Context, t mcp.Transport) (*mcp.ServerSession, error) {
	return s.mcp.Connect(ctx, t, nil)
}

// Close stops the background transfers.
func (s *Server) Close() { s.cancel() }

// toolError formats an error for the agent: the Connect code and the
// message.
func toolError(err error) error {
	if err == nil {
		return nil
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return fmt.Errorf("%s: %s", ce.Code(), ce.Message())
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%s: %s", connect.CodeDeadlineExceeded, err)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: %s", connect.CodeCanceled, err)
	default:
		return fmt.Errorf("%s: %s", connect.CodeUnknown, err)
	}
}

func invalid(format string, args ...any) error {
	return toolError(connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, args...)))
}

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

func (s *Server) client(ctx context.Context) (*sandrun.Client, error) {
	c, err := s.cfg.Client(ctx)
	if err := ctx.Err(); err != nil {
		return nil, toolError(err)
	}
	if err != nil {
		return nil, toolError(connect.NewError(connect.CodeUnauthenticated, err))
	}
	return c, nil
}

func enumText(e interface{ String() string }, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(e.String(), prefix))
}

func tsText(t interface{ AsTime() time.Time }, set bool) string {
	if !set {
		return ""
	}
	return t.AsTime().UTC().Format(time.RFC3339)
}

// Results.

// Profile is one DEV_SESSION runner profile.
type Profile struct {
	Name          string `json:"name"`
	GuestOS       string `json:"guest_os"`
	VCPUCount     int32  `json:"vcpu_count"`
	MemoryMiB     int64  `json:"memory_mib"`
	DiskGiB       int64  `json:"disk_gib"`
	WorkspacePath string `json:"workspace_path"`
	IdleTTL       string `json:"idle_ttl"`
	MaxTTL        string `json:"max_ttl"`
	MaxQueueWait  string `json:"max_queue_wait"`
}

// Session is one dev session.
type Session struct {
	SessionID     string `json:"session_id"`
	Profile       string `json:"profile"`
	GuestOS       string `json:"guest_os"`
	State         string `json:"state"`
	EndReason     string `json:"end_reason,omitempty"`
	Label         string `json:"label,omitempty"`
	WorkspacePath string `json:"workspace_path"`
	QueuedAt      string `json:"queued_at,omitempty"`
	StartedAt     string `json:"started_at,omitempty"`
	EndedAt       string `json:"ended_at,omitempty"`
}

func sessionOf(d *sandrunv1.DevSession) Session {
	s := Session{
		SessionID: d.GetDevSessionId(), Profile: d.GetRunnerProfileName(),
		GuestOS: enumText(d.GetGuestOs(), "GUEST_OS_"), State: enumText(d.GetState(), "REQUEST_STATE_"),
		Label: d.GetLabel(), WorkspacePath: d.GetWorkspacePath(),
		QueuedAt: tsText(d.GetQueuedAt(), d.GetQueuedAt() != nil), StartedAt: tsText(d.GetStartedAt(), d.GetStartedAt() != nil),
		EndedAt: tsText(d.GetEndedAt(), d.GetEndedAt() != nil),
	}
	if d.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_UNSPECIFIED {
		s.EndReason = enumText(d.GetEndReason(), "REQUEST_END_REASON_")
	}
	return s
}

func durText(d interface{ AsDuration() time.Duration }, set bool) string {
	if !set {
		return ""
	}
	return d.AsDuration().String()
}

// Tool arguments and results.

type noArgs struct{}

type listProfilesResult struct {
	Profiles []Profile `json:"profiles"`
}

type createSessionArgs struct {
	Profile string `json:"profile" jsonschema:"the name of a dev session profile from list_profiles"`
	Label   string `json:"label,omitempty" jsonschema:"optional label for display, at most 100 characters"`
}

type sessionArgs struct {
	SessionID string `json:"session_id" jsonschema:"the dev session ID"`
}

type waitSessionArgs struct {
	SessionID   string `json:"session_id" jsonschema:"the dev session ID"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"seconds to wait, 0 to 50, default 50"`
}

type sessionResult struct {
	Session Session `json:"session"`
}

type listSessionsArgs struct {
	IncludeEnded bool `json:"include_ended,omitempty" jsonschema:"also list ended dev sessions"`
}

type listSessionsResult struct {
	Sessions []Session `json:"sessions"`
}

func (s *Server) register() {
	addTool(s.mcp, &mcp.Tool{Name: "list_profiles", Description: "List the dev session profiles: name, guest OS, resources, workspace path, TTLs and maximum queue wait."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.listProfiles)))
	addTool(s.mcp, &mcp.Tool{Name: "create_session", Description: "Create a dev session of a profile. Returns at once with the session ID and state; a session without free capacity is QUEUED. Call wait_session until it is RUNNING."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.createSession)))
	addTool(s.mcp, &mcp.Tool{Name: "wait_session", Description: "Wait until a dev session is RUNNING or ended, or the wait passes, and return its state. Call it again while the state is QUEUED or STARTING."}, s.waitSession)
	addTool(s.mcp, &mcp.Tool{Name: "list_sessions", Description: "List your own dev sessions with ID, profile, guest OS, state, label and times."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.listSessions)))
	addTool(s.mcp, &mcp.Tool{Name: "get_session", Description: "Read one dev session."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.getSession)))
	addTool(s.mcp, &mcp.Tool{Name: "delete_session", Description: "Delete a dev session (cancel it when queued) and return its final state."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.deleteSession)))
	addTool(s.mcp, &mcp.Tool{Name: "exec", Description: "Run a command (an argument array, no shell unless you call one) in a running dev session. " +
		"When it ends within the wait: the exit code or signal, timed_out and the output. Otherwise: the exec_id, running true, the output so far and the next offsets for exec_output; the command keeps running. " +
		"Each stream returns at most the first 8 KiB and the last 24 KiB of new output, with the omitted byte range. Standard input is not supported."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.exec)))
	addTool(s.mcp, &mcp.Tool{Name: "exec_output", Description: "Read the output of an exec from the given offsets and its result when it ended within the wait. The guest keeps the last 8 MiB of each stream until 10 minutes after the command ends."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.execOutput)))
	addTool(s.mcp, &mcp.Tool{Name: "sync", Description: "Copy the local Git working tree (tracked and untracked files that are not ignored) into the workspace of a running dev session, incrementally. " +
		"When it ends within the wait: the uploaded, deleted and skipped file counts, the bytes sent and the warnings. Otherwise: a transfer_id for transfer_status."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.sync)))
	addTool(s.mcp, &mcp.Tool{Name: "download", Description: "Copy a guest file or directory to a local path; an existing local path is replaced. " +
		"When it ends within the wait: the local path, the file count and the bytes. Otherwise: a transfer_id for transfer_status."}, withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.download)))
	addTool(s.mcp, &mcp.Tool{Name: "transfer_status", Description: fmt.Sprintf("Return the progress or outcome of a sync or download in this server process. The process keeps all active transfers and the %d most recent outcomes, including failures. Older IDs return not_found. Active transfers stop when the process exits.", transferHistoryLimit)}, s.transferStatus)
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
//     after the deadline.
//   - A completed result is returned, including one that completed at the
//     tool deadline, unless the caller's own context ended first. Then the
//     caller's error wins.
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
		handoff := &toolDeadlineHandoff{ch: make(chan struct{})}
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

func (s *Server) listProfiles(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, listProfilesResult, error) {
	c, err := s.client(ctx)
	if err != nil {
		return nil, listProfilesResult{}, err
	}
	items, err := sandrun.Collect(c.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: s.cfg.OrganizationID, PageSize: 200}))
	if err != nil {
		return nil, listProfilesResult{}, toolError(err)
	}
	out := listProfilesResult{Profiles: []Profile{}}
	for _, p := range items {
		out.Profiles = append(out.Profiles, Profile{
			Name: p.GetName(), GuestOS: enumText(p.GetGuestOs(), "GUEST_OS_"),
			VCPUCount: p.GetResources().GetVcpuCount(), MemoryMiB: p.GetResources().GetMemoryMib(), DiskGiB: p.GetResources().GetDiskGib(),
			WorkspacePath: p.GetWorkspacePath(),
			IdleTTL:       durText(p.GetIdleTtl(), p.GetIdleTtl() != nil), MaxTTL: durText(p.GetMaxTtl(), p.GetMaxTtl() != nil),
			MaxQueueWait: durText(p.GetMaxQueueWait(), p.GetMaxQueueWait() != nil),
		})
	}
	return nil, out, nil
}

func (s *Server) createSession(ctx context.Context, _ *mcp.CallToolRequest, in createSessionArgs) (*mcp.CallToolResult, sessionResult, error) {
	if in.Profile == "" {
		return nil, sessionResult{}, invalid("profile is required")
	}
	c, err := s.client(ctx)
	if err != nil {
		return nil, sessionResult{}, err
	}
	var profileID string
	for p, err := range c.AllDevSessionProfiles(ctx, &sandrunv1.ListDevSessionProfilesRequest{OrganizationId: s.cfg.OrganizationID, PageSize: 200}) {
		if err != nil {
			return nil, sessionResult{}, toolError(err)
		}
		if p.GetName() == in.Profile {
			profileID = p.GetRunnerProfileId()
			break
		}
	}
	if profileID == "" {
		return nil, sessionResult{}, toolError(connect.NewError(connect.CodeNotFound, fmt.Errorf("no dev session profile is named %q; list_profiles lists them", in.Profile)))
	}
	res, err := c.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: s.cfg.OrganizationID, RunnerProfileId: profileID, Label: in.Label}))
	if err != nil {
		return nil, sessionResult{}, toolError(err)
	}
	s.cfg.Logger.InfoContext(ctx, "sandrun mcp created a dev session", "dev_session_id", res.Msg.GetDevSession().GetDevSessionId())
	return nil, sessionResult{Session: sessionOf(res.Msg.GetDevSession())}, nil
}

var errWaitSessionTimeout = errors.New("wait_session tool deadline")

func (s *Server) waitSession(ctx context.Context, _ *mcp.CallToolRequest, in waitSessionArgs) (*mcp.CallToolResult, sessionResult, error) {
	start := time.Now()
	wait, err := s.waitDuration(in.WaitSeconds)
	if err != nil {
		return nil, sessionResult{}, err
	}
	singleLookup := wait == 0
	if singleLookup {
		wait = s.cfg.maxWait
	}
	deadline := start.Add(wait)
	wctx, cancel := context.WithDeadlineCause(ctx, deadline, errWaitSessionTimeout)
	defer cancel()
	c, err := s.clientBeforeDeadline(wctx)
	if err != nil {
		return nil, sessionResult{}, err
	}
	if singleLookup {
		res, err := c.DevSessions().GetDevSession(wctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: s.cfg.OrganizationID, DevSessionId: in.SessionID}))
		// A lookup that finishes after the tool deadline or caller cancellation is stale: report the context error.
		if ctxErr := wctx.Err(); ctxErr != nil {
			return nil, sessionResult{}, toolError(ctxErr)
		}
		// The context timer can run after the effective deadline (the tool wait or
		// an earlier caller deadline) has passed, so wctx.Err() can still be nil
		// for a lookup that was handled at or after that deadline. Compare the
		// clock with the deadline, as the SDK wait loop does.
		if effective, ok := wctx.Deadline(); ok && !time.Now().Before(effective) {
			return nil, sessionResult{}, toolError(context.DeadlineExceeded)
		}
		if err != nil {
			return nil, sessionResult{}, toolError(err)
		}
		return nil, sessionResult{Session: sessionOf(res.Msg.GetDevSession())}, nil
	}
	d, err := c.WaitDevSession(wctx, sandrun.WaitDevSessionParams{OrganizationID: s.cfg.OrganizationID, DevSessionID: in.SessionID})
	if err != nil && (d == nil || !waitDeadlineReached(wctx, deadline, err)) {
		return nil, sessionResult{}, toolError(err)
	}
	return nil, sessionResult{Session: sessionOf(d)}, nil
}

// waitDeadlineReached reports whether err is the end of the wait_session wait
// at its own deadline, so that the last observed state is a valid result.
// It accepts three forms of that deadline:
//   - the local timer ran, and the wait deadline (not an earlier caller
//     deadline) caused it;
//   - the lookup saw the deadline pass before the local timer ran, so
//     WaitDevSession returned context.DeadlineExceeded while ctx.Err() is
//     still nil;
//   - the peer ended the lookup with deadline_exceeded within
//     peerDeadlineSlack of the deadline, because Connect rounds the
//     remaining time down to whole milliseconds.
//
// An earlier effective deadline, such as the caller's, and any other error
// are not the wait's own deadline.
func waitDeadlineReached(ctx context.Context, deadline time.Time, err error) bool {
	if !errors.Is(err, context.DeadlineExceeded) && connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		return false
	}
	if ctx.Err() != nil {
		return context.Cause(ctx) == errWaitSessionTimeout
	}
	// The peer uses the effective deadline. An earlier caller deadline can
	// fall within the same rounding window as the wait deadline.
	if effective, ok := ctx.Deadline(); ok && effective.Before(deadline) {
		return false
	}
	return time.Until(deadline) <= peerDeadlineSlack
}

// clientBeforeDeadline lets the caller leave while a local credential read is blocked.
func (s *Server) clientBeforeDeadline(ctx context.Context) (*sandrun.Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, toolError(err)
	}
	type result struct {
		client *sandrun.Client
		err    error
	}
	done := make(chan result, 1)
	go func() {
		client, err := s.client(ctx)
		done <- result{client: client, err: err}
	}()

	var acquired result
	select {
	case acquired = <-done:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		return nil, toolError(err)
	}
	return acquired.client, acquired.err
}

func (s *Server) listSessions(ctx context.Context, _ *mcp.CallToolRequest, in listSessionsArgs) (*mcp.CallToolResult, listSessionsResult, error) {
	c, err := s.client(ctx)
	if err != nil {
		return nil, listSessionsResult{}, err
	}
	items, err := sandrun.Collect(c.AllDevSessions(ctx, &sandrunv1.ListDevSessionsRequest{
		OrganizationId: s.cfg.OrganizationID, PageSize: 200, IncludeEnded: in.IncludeEnded,
		Owner: &sandrunv1.ListDevSessionsRequest_OwnedByCaller{OwnedByCaller: true},
	}))
	if err != nil {
		return nil, listSessionsResult{}, toolError(err)
	}
	out := listSessionsResult{Sessions: []Session{}}
	for _, d := range items {
		out.Sessions = append(out.Sessions, sessionOf(d))
	}
	return nil, out, nil
}

func (s *Server) getSession(ctx context.Context, _ *mcp.CallToolRequest, in sessionArgs) (*mcp.CallToolResult, sessionResult, error) {
	c, err := s.client(ctx)
	if err != nil {
		return nil, sessionResult{}, err
	}
	res, err := c.DevSessions().GetDevSession(ctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: s.cfg.OrganizationID, DevSessionId: in.SessionID}))
	if err != nil {
		return nil, sessionResult{}, toolError(err)
	}
	return nil, sessionResult{Session: sessionOf(res.Msg.GetDevSession())}, nil
}

func (s *Server) deleteSession(ctx context.Context, _ *mcp.CallToolRequest, in sessionArgs) (*mcp.CallToolResult, sessionResult, error) {
	c, err := s.client(ctx)
	if err != nil {
		return nil, sessionResult{}, err
	}
	res, err := c.DevSessions().DeleteDevSession(ctx, connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{OrganizationId: s.cfg.OrganizationID, DevSessionId: in.SessionID}))
	if err != nil {
		return nil, sessionResult{}, toolError(err)
	}
	s.cfg.Logger.InfoContext(ctx, "sandrun mcp deleted a dev session", "dev_session_id", in.SessionID)
	return nil, sessionResult{Session: sessionOf(res.Msg.GetDevSession())}, nil
}

// Exec.

const maxExecTimeoutSeconds = math.MaxInt64 / int64(time.Second)

type execArgs struct {
	SessionID      string            `json:"session_id" jsonschema:"the dev session ID"`
	Command        []string          `json:"command" jsonschema:"the argument array; the first element is the program"`
	Cwd            string            `json:"cwd,omitempty" jsonschema:"working directory: an absolute guest path or a path relative to the workspace path"`
	Env            map[string]string `json:"env,omitempty" jsonschema:"environment variables for the command"`
	TimeoutSeconds int64             `json:"timeout_seconds,omitempty" jsonschema:"seconds before stopping the command, 0 to 9223372036 inclusive, 0 means no timeout"`
	WaitSeconds    *int              `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for the command to end, 0 to 50, default 50"`
}

type execOutputArgs struct {
	SessionID    string                   `json:"session_id" jsonschema:"the dev session ID"`
	ExecID       string                   `json:"exec_id" jsonschema:"the exec_id of an exec result"`
	StdoutOffset execOutputOffsetArgument `json:"stdout_offset" jsonschema:"the next stdout byte offset (next_stdout_offset of the last result)"`
	StderrOffset execOutputOffsetArgument `json:"stderr_offset" jsonschema:"the next stderr byte offset (next_stderr_offset of the last result)"`
	WaitSeconds  *int                     `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for more output or the end, 0 to 50, default 50"`
}

// Output is the new output of one stream.
type Output struct {
	// Text is the returned output, decoded as UTF-8 with invalid bytes
	// replaced.
	Text string `json:"text"`
	// From and To are the byte range of the new output in the stream.
	From int64 `json:"from"`
	To   int64 `json:"to"`
	// Omitted is the byte range that Text leaves out, if any. Read it with
	// exec_output while the guest keeps it.
	Omitted *sandrun.ByteRange `json:"omitted,omitempty"`
}

// Truncated reports output that the guest no longer keeps.
type Truncated struct {
	MissingStdout *sandrun.ByteRange `json:"missing_stdout,omitempty"`
	MissingStderr *sandrun.ByteRange `json:"missing_stderr,omitempty"`
}

type execResult struct {
	ExecID           string      `json:"exec_id"`
	Running          bool        `json:"running"`
	ExitCode         *int64      `json:"exit_code,omitempty"`
	Signal           *int32      `json:"signal,omitempty"`
	TimedOut         bool        `json:"timed_out,omitempty"`
	FailureReason    string      `json:"failure_reason,omitempty"`
	FailureMessage   string      `json:"failure_message,omitempty"`
	SandboxEnded     string      `json:"sandbox_ended,omitempty"`
	Stdout           Output      `json:"stdout"`
	Stderr           Output      `json:"stderr"`
	NextStdoutOffset int64       `json:"next_stdout_offset"`
	NextStderrOffset int64       `json:"next_stderr_offset"`
	OutputTruncated  []Truncated `json:"output_truncated,omitempty"`
	// MissingEnv names --pass-env variables that were not set; their
	// values are never returned.
	MissingEnv []string `json:"missing_env,omitempty"`
}

// window keeps the first headBytes and up to tailBytes after the last gap.
type window struct {
	from       int64
	next       int64
	head       []byte
	headBreaks []int // Index of the first byte after each gap within head.
	headEnd    int64
	tail       []byte
	total      int64
}

func (w *window) add(offset int64, data []byte) {
	w.next = offset + int64(len(data))
	w.total += int64(len(data))
	if n := min(headBytes-len(w.head), len(data)); n > 0 {
		if len(w.head) > 0 && w.headEnd != offset {
			w.headBreaks = append(w.headBreaks, len(w.head))
		}
		w.head = append(w.head, data[:n]...)
		w.headEnd = offset + int64(n)
		data = data[n:]
	}
	w.tail = append(w.tail, data...)
	if len(w.tail) > tailBytes {
		w.tail = append([]byte(nil), w.tail[len(w.tail)-tailBytes:]...)
	}
}

func (w *window) skipTo(offset int64) {
	if offset > w.next {
		w.next = offset
		// Keep the tail contiguous so its start is next minus its size.
		w.tail = w.tail[:0]
	}
}

func (w *window) output() Output {
	o := Output{From: w.from, To: w.next}
	tailStart := w.next - int64(len(w.tail))
	kept := int64(len(w.head) + len(w.tail))
	if w.total > kept {
		o.Omitted = &sandrun.ByteRange{From: w.headEnd, To: tailStart}
	}

	var text strings.Builder
	start := 0
	for _, end := range w.headBreaks {
		text.WriteString(strings.ToValidUTF8(string(w.head[start:end]), "�"))
		start = end
	}
	lastHead := string(w.head[start:])
	if o.Omitted == nil && w.headEnd == tailStart {
		text.WriteString(strings.ToValidUTF8(lastHead+string(w.tail), "�"))
	} else {
		text.WriteString(strings.ToValidUTF8(lastHead, "�"))
		if o.Omitted != nil {
			text.WriteString("\n[... output omitted ...]\n")
		}
		text.WriteString(strings.ToValidUTF8(string(w.tail), "�"))
	}
	o.Text = text.String()
	return o
}

// collector gathers the events of one tool call.
type collector struct {
	mu        sync.Mutex
	execID    string
	out, err  window
	truncated []Truncated
	confirmed chan struct{}
	once      sync.Once
}

func newCollector(so, se int64) *collector {
	return &collector{out: window{from: so, next: so}, err: window{from: se, next: se}, confirmed: make(chan struct{})}
}

// hasConfirmation reports whether the SDK delivered a callback. For an
// attach, the SDK delivers output or truncation and skips keepalives.
func (c *collector) hasConfirmation() bool {
	select {
	case <-c.confirmed:
		return true
	default:
		return false
	}
}

func (c *collector) on(ev sandrun.ExecEvent) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.execID = ev.ExecID
	c.once.Do(func() { close(c.confirmed) })
	switch ev.Kind {
	case sandrun.ExecEventStdout:
		c.out.add(ev.Offset, ev.Data)
	case sandrun.ExecEventStderr:
		c.err.add(ev.Offset, ev.Data)
	case sandrun.ExecEventOutputTruncated:
		t := Truncated{}
		if !ev.MissingStdout.Empty() {
			r := ev.MissingStdout
			t.MissingStdout = &r
			c.out.skipTo(r.To)
		}
		if !ev.MissingStderr.Empty() {
			r := ev.MissingStderr
			t.MissingStderr = &r
			c.err.skipTo(r.To)
		}
		c.truncated = append(c.truncated, t)
	}
	return nil
}

func (c *collector) result(execID string, res *sandrun.ExecResult) execResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := execResult{
		ExecID: execID, Stdout: c.out.output(), Stderr: c.err.output(),
		NextStdoutOffset: c.out.next, NextStderrOffset: c.err.next, OutputTruncated: slices.Clone(c.truncated),
	}
	if res == nil {
		r.Running = true
		return r
	}
	switch res.Kind {
	case sandrun.ExecResultExited:
		r.ExitCode, r.Signal, r.TimedOut = res.ExitCode, res.Signal, res.TimedOut
	case sandrun.ExecResultFailed:
		r.FailureReason = enumText(res.FailureReason, "EXEC_FAILURE_REASON_")
		r.FailureMessage = res.FailureMessage
	case sandrun.ExecResultSandboxEnded:
		r.SandboxEnded = res.SandboxEndReason
	}
	return r
}

// errExecUnconfirmed is returned by runWithWait when the wait and grace
// period end before a callback or a definite outcome.
var errExecUnconfirmed = errors.New("exec unconfirmed")

type execOutcome struct {
	res *sandrun.ExecResult
	err error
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
		done <- execOutcome{res, err}
	}()
	waitEnded := func() (*sandrun.ExecResult, error) {
		if col.hasConfirmation() {
			return nil, nil // still running
		}
		return nil, errExecUnconfirmed
	}
	// ended handles the end of the caller or tool context.
	ended := func() (*sandrun.ExecResult, error) {
		if toolDeadlineExpired(ctx) {
			return waitEnded()
		}
		return nil, ctx.Err()
	}
	// finished handles an outcome of fn. An error that the tool deadline
	// caused through sctx is not a definite outcome of the exec.
	finished := func(o execOutcome) (*sandrun.ExecResult, error) {
		if o.err != nil && toolDeadlineReached(ctx) &&
			(errors.Is(o.err, context.DeadlineExceeded) || connect.CodeOf(o.err) == connect.CodeDeadlineExceeded) {
			return waitEnded()
		}
		return o.res, o.err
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

// toolDeadlineExpired reports whether the withToolDeadline deadline ended ctx.
func toolDeadlineExpired(ctx context.Context) bool {
	return ctx.Err() != nil && errors.Is(context.Cause(ctx), errToolDeadline)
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
	if effective, ok := ctx.Deadline(); ok && effective.Before(deadline) {
		return false
	}
	return time.Until(deadline) <= peerDeadlineSlack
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
		s.cfg.Logger.InfoContext(sctx, "sandrun mcp exec", "dev_session_id", in.SessionID, "exec_id", execID)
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
		s.cfg.Logger.WarnContext(ctx, "sandrun mcp exec start unconfirmed", "dev_session_id", in.SessionID, "exec_id", execID)
		return nil, execResult{}, toolError(connect.NewError(connect.CodeDeadlineExceeded, fmt.Errorf(
			"exec %s did not confirm its start before the wait passed, so it may not run; exec_output with this exec_id returns not_found if it did not start", execID)))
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

// Transfers.

type syncArgs struct {
	SessionID   string `json:"session_id" jsonschema:"the dev session ID"`
	LocalPath   string `json:"local_path,omitempty" jsonschema:"local directory in a Git working tree; default: the server's working directory"`
	Force       bool   `json:"force,omitempty" jsonschema:"remove a sync lock that a stopped sync left"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for the end, 0 to 50, default 50"`
}

type downloadArgs struct {
	SessionID   string `json:"session_id" jsonschema:"the dev session ID"`
	GuestPath   string `json:"guest_path" jsonschema:"guest file or directory: absolute, or relative to the workspace path"`
	LocalPath   string `json:"local_path" jsonschema:"local destination; relative paths start at the server's working directory"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for the end, 0 to 50, default 50"`
}

type transferStatusArgs struct {
	TransferID  string `json:"transfer_id" jsonschema:"the transfer_id of a sync or download result"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"seconds to wait for the end, 0 to 50, default 50"`
}

// Progress is the progress of a running transfer.
type Progress struct {
	Phase      string `json:"phase"`
	BytesDone  int64  `json:"bytes_done"`
	BytesTotal int64  `json:"bytes_total,omitempty"`
}

type transferResult struct {
	TransferID string                  `json:"transfer_id"`
	Kind       string                  `json:"kind"`
	Running    bool                    `json:"running"`
	Progress   *Progress               `json:"progress,omitempty"`
	Sync       *sandrun.SyncResult     `json:"sync,omitempty"`
	Download   *sandrun.DownloadResult `json:"download,omitempty"`
}

// transfer is one sync or download that runs in the server process.
type transfer struct {
	id       string
	kind     string
	done     chan struct{}
	mu       sync.Mutex
	progress sandrun.TransferProgress
	sync     *sandrun.SyncResult
	download *sandrun.DownloadResult
	err      error
}

func (t *transfer) onProgress(p sandrun.TransferProgress) {
	t.mu.Lock()
	t.progress = p
	t.mu.Unlock()
}

func (s *Server) startTransfer(kind string, run func(ctx context.Context, t *transfer)) (*transfer, error) {
	id, err := uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	t := &transfer{id: id, kind: kind, done: make(chan struct{})}
	s.mu.Lock()
	if s.closed || s.ctx.Err() != nil {
		s.mu.Unlock()
		// Shutdown cancels the context before it closes admission.
		return nil, context.Canceled
	}
	s.transfers[id] = t
	s.transferWorkers.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.transferWorkers.Done()
		defer s.finishTransfer(t)
		// The transfer runs on the server context, not the tool call, so
		// it continues after the call returns.
		run(s.ctx, t)
	}()
	return t, nil
}

// finishTransfer records the outcome and signals waiters under the same
// lock as registry lookups. A waiter that already has t can still use it.
func (s *Server) finishTransfer(t *transfer) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if oldest := s.completeIDs[s.nextCompleteSlot]; oldest != "" {
		delete(s.transfers, oldest)
	}
	s.completeIDs[s.nextCompleteSlot] = t.id
	s.nextCompleteSlot = (s.nextCompleteSlot + 1) % transferHistoryLimit
	close(t.done)
}

// awaitTransfer waits up to wait and returns the result or the progress.
func (s *Server) awaitTransfer(ctx context.Context, t *transfer, wait time.Duration) (transferResult, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-t.done:
	case <-timer.C:
	case <-ctx.Done():
	case <-s.ctx.Done():
	}
	if s.cfg.afterTransferWait != nil {
		s.cfg.afterTransferWait()
	}
	if err := s.ctx.Err(); err != nil {
		return transferResult{}, toolError(err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	r := transferResult{TransferID: t.id, Kind: t.kind}
	select {
	case <-t.done:
		if t.err != nil {
			return r, toolError(t.err)
		}
		r.Sync, r.Download = t.sync, t.download
	default:
		r.Running = true
		r.Progress = &Progress{Phase: t.progress.Phase.String(), BytesDone: t.progress.BytesDone, BytesTotal: t.progress.BytesTotal}
		if t.progress.Phase == 0 {
			r.Progress.Phase = sandrun.TransferPreparing.String()
		}
	}
	return r, nil
}

func (s *Server) sync(ctx context.Context, _ *mcp.CallToolRequest, in syncArgs) (*mcp.CallToolResult, transferResult, error) {
	wait, err := s.waitDuration(in.WaitSeconds)
	if err != nil {
		return nil, transferResult{}, err
	}
	c, err := s.client(ctx)
	if err != nil {
		return nil, transferResult{}, err
	}
	handOffToolDeadline(ctx)
	if err := ctx.Err(); err != nil {
		return nil, transferResult{}, toolError(err)
	}
	wait = remainingWait(ctx, wait)
	dir := syncpath.FromWorkDir(s.cfg.WorkDir, in.LocalPath)
	t, err := s.startTransfer("sync", func(tctx context.Context, t *transfer) {
		res, err := c.Sync(tctx, sandrun.SyncParams{OrganizationID: s.cfg.OrganizationID, DevSessionID: in.SessionID, LocalDir: dir, Force: in.Force, Progress: t.onProgress})
		t.mu.Lock()
		t.sync, t.err = res, err
		t.mu.Unlock()
		s.cfg.Logger.Info("sandrun mcp sync ended", "transfer_id", t.id, "dev_session_id", in.SessionID, "code", codeText(err))
	})
	if err != nil {
		return nil, transferResult{}, toolError(err)
	}
	r, err := s.awaitTransfer(ctx, t, wait)
	return nil, r, err
}

func (s *Server) download(ctx context.Context, _ *mcp.CallToolRequest, in downloadArgs) (*mcp.CallToolResult, transferResult, error) {
	wait, err := s.waitDuration(in.WaitSeconds)
	if err != nil {
		return nil, transferResult{}, err
	}
	if in.GuestPath == "" || in.LocalPath == "" {
		return nil, transferResult{}, invalid("guest_path and local_path are required")
	}
	c, err := s.client(ctx)
	if err != nil {
		return nil, transferResult{}, err
	}
	handOffToolDeadline(ctx)
	if err := ctx.Err(); err != nil {
		return nil, transferResult{}, toolError(err)
	}
	wait = remainingWait(ctx, wait)
	local := syncpath.FromWorkDir(s.cfg.WorkDir, in.LocalPath)
	t, err := s.startTransfer("download", func(tctx context.Context, t *transfer) {
		res, err := c.Download(tctx, sandrun.DownloadParams{OrganizationID: s.cfg.OrganizationID, DevSessionID: in.SessionID, GuestPath: in.GuestPath, LocalPath: local, Progress: t.onProgress})
		t.mu.Lock()
		t.download, t.err = res, err
		t.mu.Unlock()
		s.cfg.Logger.Info("sandrun mcp download ended", "transfer_id", t.id, "dev_session_id", in.SessionID, "code", codeText(err))
	})
	if err != nil {
		return nil, transferResult{}, toolError(err)
	}
	r, err := s.awaitTransfer(ctx, t, wait)
	return nil, r, err
}

func (s *Server) transferStatus(ctx context.Context, _ *mcp.CallToolRequest, in transferStatusArgs) (*mcp.CallToolResult, transferResult, error) {
	wait, err := s.waitDuration(in.WaitSeconds)
	if err != nil {
		return nil, transferResult{}, err
	}
	s.mu.Lock()
	t := s.transfers[in.TransferID]
	s.mu.Unlock()
	if t == nil {
		// wait_seconds controls polling. The local credential check uses the tool cap.
		return withToolDeadline(s.cfg.maxWait, trackHandler(&s.handlers, s.missingTransferStatus))(ctx, nil, noArgs{})
	}
	r, err := s.awaitTransfer(ctx, t, wait)
	if err != nil {
		return nil, r, err
	}
	// awaitTransfer also wakes when the caller ends. Unlike sync and download,
	// whose tool deadline hands the started transfer back as a snapshot, a
	// status poll has no transfer to hand off: report the caller's end, even
	// with a zero wait. The transfer stays pollable with a fresh context.
	if err := ctx.Err(); err != nil {
		return nil, transferResult{}, toolError(err)
	}
	return nil, r, nil
}

func (s *Server) missingTransferStatus(ctx context.Context, _ *mcp.CallToolRequest, _ noArgs) (*mcp.CallToolResult, transferResult, error) {
	if _, err := s.client(ctx); err != nil {
		return nil, transferResult{}, err
	}
	return nil, transferResult{}, toolError(connect.NewError(connect.CodeNotFound, fmt.Errorf("no transfer with this transfer_id is available in this server process. The process keeps only the %d most recent sync or download outcomes, including failures", transferHistoryLimit)))
}

func codeText(err error) string {
	if err == nil {
		return "ok"
	}
	return connect.CodeOf(err).String()
}
