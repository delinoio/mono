// SPDX-License-Identifier: Apache-2.0

// Package agent runs the vendor agent and gives the bridge one interface for
// it. The ACP implementation speaks ACP with the adapter over the stdio of a
// child process. A vendor without ACP gets a HeadlessAdapter that runs the
// vendor's headless CLI and converts its output to ACP-shaped session
// updates, so the bridge and the control plane know only one protocol. The
// owning contract is docs/cmds-sandcrew-bridge-foundation.md#vendors.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/acp"
	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/normalize"
	"github.com/delinoio/mono/internal/procgroup"
)

// ErrMalformedConfigOptionsReply means the reply did not confirm an option list.
var ErrMalformedConfigOptionsReply = errors.New("agent: session/set_config_option requires a valid configOptions array")

// Handler receives what the agent sends during a session.
type Handler interface {
	// SessionUpdate receives the `update` object of each ACP
	// `session/update`, in order.
	SessionUpdate(update json.RawMessage, sequence acp.Sequence)
	// AdmitPermissionRequest runs on the ACP reader goroutine when the
	// agent sends a `session/request_permission`, in message order and
	// before RequestPermission starts on its own goroutine. The context it
	// returns is the ctx of RequestPermission, so the handler can bind the
	// request to the turn that was active when the agent sent it. It must
	// not block for long.
	AdmitPermissionRequest(ctx context.Context) context.Context
	// RequestPermission answers an ACP `session/request_permission`. It
	// blocks until the bridge or the user answers or ctx ends.
	RequestPermission(ctx context.Context, request acp.RequestPermissionRequest) (acp.PermissionOutcome, error)
	// ProtocolError reports a malformed message or an unexpected request
	// of the agent. The session continues.
	ProtocolError(err error)
}

// Info is what the agent reports when its session starts.
type Info struct {
	SessionID     string
	LoadSession   bool
	ResumeSession bool
	AgentName     string
	AgentVersion  string
	Modes         *acp.SessionModeState
	ConfigOptions []json.RawMessage
	Sequence      acp.Sequence // position of the session/new reply
	// WrappedHeadless is true for a HeadlessAdapter.
	WrappedHeadless bool
}

// Exit is how the agent process ended.
type Exit struct {
	// Code is the exit code, or -1 when a signal ended the process.
	Code int
	// Signal names the signal that ended the process, or is empty.
	Signal string
}

// Agent is one running agent with one session.
type Agent interface {
	// Start initializes the agent and creates its session with cwd as the
	// working directory and no MCP servers.
	Start(ctx context.Context, cwd string) (Info, error)
	// Prompt starts one turn. It calls sent once the session/prompt request
	// is written (or cannot be), so a later Cancel follows the prompt.
	// written is true only when the request is known to have reached the
	// agent. It is false when the write failed or never started, and also
	// when a closure of the connection hides whether the write finished: the
	// agent may have received the prompt then. It then calls complete with the
	// stop reason or error. The callbacks must return promptly.
	Prompt(ctx context.Context, text string, sent func(written bool), complete func(stopReason string, err error))
	// Cancel asks the agent to end the current turn. It returns the
	// context error when ctx ends before the request is sent.
	Cancel(ctx context.Context) error
	// SetMode switches the agent mode.
	SetMode(ctx context.Context, modeID string) error
	// SetConfigOption sets a configuration option and returns the new
	// option list and its reply's position. value is an ID or a boolean.
	SetConfigOption(ctx context.Context, configID string, value any) ([]json.RawMessage, acp.Sequence, error)
	// InputClosed reports whether the agent can no longer handle input.
	InputClosed() bool
	// Done closes after the adapter exits and process group cleanup finishes.
	// It also waits for callbacks and the active prompt to drain or time out.
	Done() <-chan struct{}
	// Exit returns how the process ended, after Done is closed.
	Exit() Exit
	// Stop ends the agent process.
	Stop()
}

// HeadlessAdapter is the interface of a bridge adapter that wraps the
// headless CLI mode of a vendor without ACP (for example
// `claude -p --output-format stream-json`). It implements Agent: Start
// starts nothing until the first prompt, Prompt runs one CLI process per
// turn with the vendor's resume flag and sends each converted output record
// to Handler.SessionUpdate in ACP form, and Info.WrappedHeadless is true.
// The MVP vendors both use ACP, so the bridge has no implementation yet;
// the contract records the candidate commands.
type HeadlessAdapter interface {
	Agent
	// Command returns the CLI and arguments of one turn.
	Command(prompt string, resumeID string) (name string, args []string)
}

// Process is the agent process that the ACP implementation talks to.
type Process interface {
	Stdin() io.WriteCloser
	Stdout() io.Reader
	// Wait waits for the exit of the process and returns how it ended.
	Wait() Exit
	// Kill starts process group shutdown, shared with the cleanup after a
	// process that exits on its own, and returns its completion signal.
	Kill() <-chan struct{}
}

// ExecProcess starts name with args as a child process in its own process
// group.
func ExecProcess(name string, args []string, dir string, env []string, stderr io.Writer) (Process, error) {
	cmd := newCommand(name, args, dir, env, stderr)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// The bridge owns the read end of stdout. Cmd.StdoutPipe would be
	// closed by Cmd.Wait at the exit of the process and drop the ACP
	// messages that the bridge has not read yet.
	stdout, stdoutWriter, err := os.Pipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	cmd.Stdout = stdoutWriter
	// The reap (Cmd.Wait) copies stderr until every holder closed it. A
	// tool that keeps the agent's stderr would otherwise delay the reap
	// without bound; the process group cleanup handles the tool.
	cmd.WaitDelay = waitDelay
	err = cmd.Start()
	stdoutWriter.Close()
	if err != nil {
		stdin.Close()
		stdout.Close()
		return nil, err
	}
	return &execHandle{
		execProcess: newExecProcess(newBackend(cmd)),
		stdin:       stdin,
		stdout:      stdout,
	}, nil
}

// newCommand builds the command of the adapter process, with its own process
// group.
func newCommand(name string, args []string, dir string, env []string, stderr io.Writer) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env
	// A nil writer and io.Discard both drop the stderr. Only a nil
	// Cmd.Stderr lets Go connect the child to the null device. Any other
	// writer, io.Discard included, makes Go copy the stderr through a pipe,
	// and Cmd.Wait then waits up to waitDelay for that copy when a child of
	// the adapter keeps the pipe open. The exit notification of the adapter
	// must not wait for a copy that nobody reads.
	if stderr != nil && stderr != io.Discard {
		cmd.Stderr = stderr
	}
	procgroup.Set(cmd)
	return cmd
}

// execHandle adds the standard streams to the lifecycle of the child.
type execHandle struct {
	*execProcess
	stdin  io.WriteCloser
	stdout *os.File
}

func (h *execHandle) Stdin() io.WriteCloser { return h.stdin }
func (h *execHandle) Stdout() io.Reader     { return h.stdout }

// killGrace is the time between SIGTERM and SIGKILL of the agent process
// group.
var killGrace = 5 * time.Second

// waitDelay bounds the stderr copy after the exit of the adapter.
const waitDelay = 2 * time.Second

// stdoutExitGrace lets a normal process exit reach Wait after stdout EOF.
// Include the time Cmd.Wait can spend draining stderr after reaping the adapter.
const stdoutExitGrace = waitDelay + 250*time.Millisecond

// groupPollInterval is the interval at which the cleanup checks whether the
// process group still has processes after the leader exited.
const groupPollInterval = 50 * time.Millisecond

// drainTimeout is the time to read buffered ACP messages after the process
// ends. The full shutdown drain gives callbacks up to twice this interval
// from process exit, even when a child keeps stdout open.
var drainTimeout = 2 * time.Second

// ACPAgent is the ACP implementation of Agent.
type ACPAgent struct {
	process Process
	conn    *acp.Conn
	handler Handler
	logger  *slog.Logger
	info    acp.Implementation
	// AuthMethodID is called with `authenticate` after `initialize` when
	// the agent offers it.
	authMethodID string

	mu         sync.Mutex
	sessionID  string
	promptDone <-chan struct{}

	// exited is closed when the adapter ends. done also waits for group
	// cleanup and the remaining output.
	exited chan struct{}
	done   chan struct{}
	exit   Exit

	stopOnce sync.Once
	stopping chan struct{}
	stopped  <-chan struct{}
}

// ACPOptions configure an ACPAgent.
type ACPOptions struct {
	Handler      Handler
	Logger       *slog.Logger
	ClientInfo   acp.Implementation
	AuthMethodID string
}

// NewACPAgent connects to process.
func NewACPAgent(process Process, opts ACPOptions) *ACPAgent {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	a := &ACPAgent{
		process:      process,
		handler:      opts.Handler,
		logger:       opts.Logger,
		info:         opts.ClientInfo,
		authMethodID: opts.AuthMethodID,
		exited:       make(chan struct{}),
		done:         make(chan struct{}),
		stopping:     make(chan struct{}),
	}
	a.conn = acp.NewConn(process.Stdout(), process.Stdin(), connHandler{a})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		a.watchConn()
	}()
	go func() {
		a.exit = process.Wait()
		if lost, ok := process.(interface{ observationLoss() error }); ok {
			if err := lost.observationLoss(); err != nil {
				a.logger.Error("lost the observation of the agent process; stopped signaling its process group", "error_kind", "AGENT_OBSERVATION_LOST", "error", err)
			}
		}
		close(a.exited)
		// Start cleanup even when the adapter exits on its own. Drain ACP
		// output while shutdown of any remaining tools is in progress.
		a.Stop()
		defer close(a.done)
		defer func() { <-a.stopped }()
		defer a.conn.Close()
		// Release the read end of stdout on every path once the reader is
		// finished or abandoned, so Done never leaves the descriptor open.
		var closeStdout sync.Once
		releaseStdout := func() {
			closeStdout.Do(func() {
				if closer, ok := process.Stdout().(io.Closer); ok {
					_ = closer.Close()
				}
			})
		}
		defer releaseStdout()
		deadline := time.NewTimer(2 * drainTimeout)
		defer deadline.Stop()
		select {
		case <-a.conn.ReadDone():
		case <-time.After(drainTimeout):
			a.logger.Warn("the agent output did not end after the agent exit")
			a.conn.Close()
			// Close promptly to unblock the reader.
			releaseStdout()
		}
		a.mu.Lock()
		promptDone := a.promptDone
		a.mu.Unlock()
		// A pending prompt result, request handlers and the connection
		// watcher can report after the reader stops.
		for _, done := range []<-chan struct{}{promptDone, a.conn.Drained(), watchDone} {
			if done == nil {
				continue
			}
			select {
			case <-done:
			case <-deadline.C:
				a.logger.Warn("ACP callbacks did not finish before the shutdown deadline")
				return
			}
		}
	}()
	return a
}

// watchConn stops a running agent when the ACP stream becomes unusable.
func (a *ACPAgent) watchConn() {
	select {
	case <-a.exited:
		return
	case <-a.conn.Done():
	}
	err := a.conn.Err()
	if errors.Is(err, io.EOF) {
		// Normal exit can close stdout before Wait returns. The bridge
		// stops admitting input as soon as the reader ends.
		timer := time.NewTimer(stdoutExitGrace)
		defer timer.Stop()
		select {
		case <-a.exited:
			return
		case <-a.stopping:
			return
		case <-timer.C:
		}
	}
	select {
	case <-a.exited:
		return
	case <-a.stopping:
		return
	default:
	}
	a.logger.Error("the ACP connection failed; stopping the agent", "error_kind", "ACP_PROTOCOL_ERROR", "error", err)
	a.handler.ProtocolError(fmt.Errorf("agent: the ACP connection failed: %w", err))
	a.Stop()
}

// Start implements Agent.
func (a *ACPAgent) Start(ctx context.Context, cwd string) (Info, error) {
	var initResp acp.InitializeResponse
	clientInfo := a.info
	if err := a.call(ctx, acp.MethodInitialize, acp.InitializeRequest{
		ProtocolVersion: acp.ProtocolVersion,
		ClientCapabilities: acp.ClientCapabilities{
			FS:       acp.FileSystemCapability{},
			Terminal: false,
		},
		ClientInfo: &clientInfo,
	}, &initResp); err != nil {
		return Info{}, fmt.Errorf("agent: initialize: %w", err)
	}
	if initResp.ProtocolVersion != acp.ProtocolVersion {
		return Info{}, fmt.Errorf("agent: initialize: unsupported ACP protocol version %d", initResp.ProtocolVersion)
	}
	if a.authMethodID != "" {
		offered := false
		for _, method := range initResp.AuthMethods {
			offered = offered || method.ID == a.authMethodID
		}
		if !offered {
			return Info{}, fmt.Errorf("agent: the agent does not offer the %s authentication method", a.authMethodID)
		}
		if err := a.call(ctx, acp.MethodAuthenticate, acp.AuthenticateRequest{MethodID: a.authMethodID}, nil); err != nil {
			return Info{}, fmt.Errorf("agent: authenticate: %w", err)
		}
	}
	var newResp acp.NewSessionResponse
	sequence, err := a.conn.CallWithSequence(ctx, acp.MethodSessionNew, acp.NewSessionRequest{CWD: cwd, MCPServers: []any{}}, &newResp)
	if err != nil {
		return Info{}, fmt.Errorf("agent: session/new: %w", a.wrapClosed(err))
	}
	if newResp.SessionID == "" {
		return Info{}, errors.New("agent: session/new returned no session ID")
	}
	a.mu.Lock()
	a.sessionID = newResp.SessionID
	a.mu.Unlock()
	info := Info{
		SessionID:     newResp.SessionID,
		LoadSession:   initResp.AgentCapabilities.LoadSession,
		ResumeSession: initResp.AgentCapabilities.SessionCapabilities.SupportsResume(),
		Modes:         newResp.Modes,
		ConfigOptions: newResp.ConfigOptions,
		Sequence:      sequence,
	}
	if initResp.AgentInfo != nil {
		info.AgentName = initResp.AgentInfo.Name
		info.AgentVersion = initResp.AgentInfo.Version
	}
	return info, nil
}

// Prompt implements Agent.
func (a *ACPAgent) Prompt(ctx context.Context, text string, sent func(written bool), complete func(string, error)) {
	done := make(chan struct{})
	a.mu.Lock()
	a.promptDone = done
	sessionID := a.sessionID
	a.mu.Unlock()
	req := acp.PromptRequest{
		SessionID: sessionID,
		Prompt:    []acp.ContentBlock{{Type: "text", Text: text}},
	}
	go func() {
		defer close(done)
		var resp acp.PromptResponse
		if err := a.conn.CallSent(ctx, acp.MethodSessionPrompt, req, &resp, sent); err != nil {
			complete("", err)
			return
		}
		if resp.StopReason == "" {
			complete("", errors.New("agent: session/prompt result has no stop reason"))
			return
		}
		complete(resp.StopReason, nil)
	}()
}

// Cancel implements Agent.
func (a *ACPAgent) Cancel(ctx context.Context) error {
	return a.conn.Notify(ctx, acp.MethodSessionCancel, acp.CancelNotification{SessionID: a.session()})
}

// SetMode implements Agent.
func (a *ACPAgent) SetMode(ctx context.Context, modeID string) error {
	return a.call(ctx, acp.MethodSessionSetMode, acp.SetModeRequest{SessionID: a.session(), ModeID: modeID}, nil)
}

// SetConfigOption implements Agent.
func (a *ACPAgent) SetConfigOption(ctx context.Context, configID string, value any) ([]json.RawMessage, acp.Sequence, error) {
	req := acp.SetConfigOptionRequest{SessionID: a.session(), ConfigID: configID, Value: value}
	if _, ok := value.(bool); ok {
		req.Type = "boolean"
	}
	var raw json.RawMessage
	sequence, err := a.conn.CallWithSequence(ctx, acp.MethodSessionSetConfig, req, &raw)
	if err != nil {
		return nil, 0, a.wrapClosed(err)
	}
	var resp acp.SetConfigOptionResponse
	if err := json.Unmarshal(raw, &resp); err != nil || resp.ConfigOptions == nil {
		return nil, 0, ErrMalformedConfigOptionsReply
	}
	return resp.ConfigOptions, sequence, nil
}

// InputClosed implements Agent.
func (a *ACPAgent) InputClosed() bool {
	select {
	case <-a.exited:
		return true
	case <-a.stopping:
		return true
	default:
		// The connection records the failure before it releases callers.
		return a.conn.Err() != nil
	}
}

// Done implements Agent.
func (a *ACPAgent) Done() <-chan struct{} { return a.done }

// Exit implements Agent.
func (a *ACPAgent) Exit() Exit {
	<-a.done
	return a.exit
}

// Stop implements Agent.
func (a *ACPAgent) Stop() {
	a.stopOnce.Do(func() {
		close(a.stopping)
		_ = a.process.Stdin().Close()
		a.stopped = a.process.Kill()
	})
}

func (a *ACPAgent) session() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessionID
}

// forActiveSession reports whether an incoming message belongs to the ACP
// session that session/new established. The bridge runs one session, and ACP
// names the session of an update or a permission request in the outer
// sessionId, so a message with a missing, empty or different ID is dropped
// with a warning instead of reaching the transcript or the active turn. The
// warning is not a protocol error event, because that event would add an item
// to the transcript that the dropped message must leave unchanged. Before
// session/new returns, no session exists and the bridge accepts every
// message, as startup ordering requires. The log never repeats the ID or other
// agent content.
func (a *ACPAgent) forActiveSession(method, sessionID string) bool {
	active := a.session()
	if active == "" || sessionID == active {
		return true
	}
	a.logger.Warn("dropping an ACP message for another session",
		"error_kind", "ACP_SESSION_MISMATCH", "method", method, "session_id_missing", sessionID == "")
	return false
}

func (a *ACPAgent) call(ctx context.Context, method string, params, result any) error {
	return a.wrapClosed(a.conn.Call(ctx, method, params, result))
}

// wrapClosed names the ended agent process in a closed-connection error.
func (a *ACPAgent) wrapClosed(err error) error {
	if errors.Is(err, acp.ErrClosed) {
		select {
		case <-a.done:
			return fmt.Errorf("agent: the agent process ended: %w", err)
		default:
		}
	}
	return err
}

// connHandler adapts the ACP connection to Handler.
type connHandler struct{ a *ACPAgent }

func (h connHandler) HandleNotification(method string, params json.RawMessage, sequence acp.Sequence) {
	if method != acp.MethodSessionUpdate {
		h.a.logger.Debug("ignoring ACP notification", "method", method)
		return
	}
	var notification acp.SessionNotification
	if err := json.Unmarshal(params, &notification); err != nil || len(notification.Update) == 0 {
		h.a.handler.ProtocolError(fmt.Errorf("agent: malformed session/update"))
		return
	}
	if !h.a.forActiveSession(method, notification.SessionID) {
		return
	}
	h.a.handler.SessionUpdate(notification.Update, sequence)
}

// AdmitRequest implements acp.RequestAdmitter.
func (h connHandler) AdmitRequest(ctx context.Context, method string) context.Context {
	if method != acp.MethodRequestPermission {
		return ctx
	}
	return h.a.handler.AdmitPermissionRequest(ctx)
}

func (h connHandler) HandleRequest(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if method != acp.MethodRequestPermission {
		// The bridge offers no file system or terminal capability.
		h.a.handler.ProtocolError(fmt.Errorf("agent: unsupported client method %s", method))
		return nil, &acp.RPCError{Code: acp.CodeMethodNotFound, Message: "method not found: " + method}
	}
	var request acp.RequestPermissionRequest
	if err := json.Unmarshal(params, &request); err != nil {
		h.a.handler.ProtocolError(fmt.Errorf("agent: malformed session/request_permission"))
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid params"}
	}
	// A request for another session, or for none, cannot belong to the
	// active turn. Answering it with an outcome would act on a session that
	// the bridge does not run, so it fails with invalid params instead.
	if !h.a.forActiveSession(method, request.SessionID) {
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid params"}
	}
	// A request that names no valid tool call or offers no option cannot be
	// shown or answered: the user would wait on a request with no selectable
	// answer, and answerPermission rejects every option of it. Reject it
	// here, before the handler records a pending request or an event.
	if err := validatePermissionRequest(request); err != nil {
		h.a.handler.ProtocolError(err)
		return nil, &acp.RPCError{Code: acp.CodeInvalidParams, Message: "invalid params"}
	}
	outcome, err := h.a.handler.RequestPermission(ctx, request)
	if err != nil {
		return nil, err
	}
	return acp.RequestPermissionResponse{Outcome: outcome}, nil
}

// validatePermissionRequest checks the params that the bridge needs to show a
// permission request and to answer it: a tool call with an ID and at least one
// option. The error text never repeats agent content.
func validatePermissionRequest(request acp.RequestPermissionRequest) error {
	if len(request.ToolCall) == 0 {
		return errors.New("agent: session/request_permission without a tool call")
	}
	if _, err := normalize.ToolCallUpdate(request.ToolCall); err != nil {
		return fmt.Errorf("agent: session/request_permission with an invalid tool call: %w", err)
	}
	if len(request.Options) == 0 {
		return errors.New("agent: session/request_permission without options")
	}
	return nil
}

func (h connHandler) HandleMalformed(err error) {
	h.a.handler.ProtocolError(err)
}
