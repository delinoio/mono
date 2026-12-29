// SPDX-License-Identifier: Apache-2.0

// Package acp drives the installed agents that speak the Agent Client Protocol
// (https://agentclientprotocol.com) themselves: Grok Build, Google
// Antigravity CLI and OpenCode. One process serves all sessions of an agent.
package acp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/delinoio/mono/go/byoa/acp/wire"
	"github.com/delinoio/mono/go/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// authRequired is the ACP error code for a missing login.
const authRequired = -32000

// profile is what differs between the agents.
type profile struct {
	agent        byoav1.Agent
	name         string
	minimum      string
	arguments    []string
	loginMethods []byoav1.LoginMethod
	capabilities []byoav1.AgentCapability
	// askMode is the session mode that asks for permission. Empty when the
	// agent has no such mode.
	askMode string
	// askEnvironment returns the environment that makes a process of this
	// version ask for permission. When it is set, the automatic runs use a
	// second process without it.
	askEnvironment func(version string) ([]string, error)
	// sessionMeta is the `_meta` value of each session.
	sessionMeta map[string]any

	// account reads the login state. initialized is the reply of a new
	// process.
	account func(ctx context.Context, d *Driver, executable agent.Executable) (byoav1.LoginState, *byoav1.Account)
	login   func(ctx context.Context, d *Driver, path string, progress func(*byoav1.LoginProgress)) error
	logout  []string
}

// Driver implements agent.Driver.
type Driver struct {
	profile profile
	program *agent.Program
	log     *slog.Logger
	// ask and automatic are the same pool, unless askEnvironment is set.
	ask, automatic *agent.Pool[*client]
}

func newDriver(p profile, path string, log *slog.Logger) *Driver {
	d := &Driver{profile: p, log: log, program: &agent.Program{
		Agent: p.agent, Name: p.name, Minimum: p.minimum, Override: path, Log: log,
	}}
	d.automatic = agent.NewPool(d.program, d.start(nil))
	d.ask = d.automatic
	if p.askEnvironment != nil {
		d.ask = agent.NewPoolWithStartValidation(d.program, d.start(p.askEnvironment))
	}
	return d
}

func (d *Driver) Agent() byoav1.Agent { return d.profile.agent }

func (d *Driver) Close() {
	d.ask.Close()
	if d.automatic != d.ask {
		d.automatic.Close()
	}
}

func (d *Driver) retire() {
	d.ask.Retire()
	if d.automatic != d.ask {
		d.automatic.Retire()
	}
}

// client is the connection to one agent process.
type client struct {
	*agent.Conn
	initialized initializeResponse

	mu       sync.Mutex
	sessions map[string]*session
	// defaultModels has the model of a new session by directory, because a
	// project can have its own configuration.
	defaultModels map[string]string
}

// supported is an optional ACP method. Only an object marks support. A missing
// or null value, and any other value, does not.
type supported bool

func (s *supported) UnmarshalJSON(raw []byte) error {
	*s = len(raw) > 0 && raw[0] == '{'
	return nil
}

type initializeResponse struct {
	Capabilities struct {
		LoadSession bool `json:"loadSession"`
		Session     struct {
			Resume supported `json:"resume"`
			Close  supported `json:"close"`
		} `json:"sessionCapabilities"`
	} `json:"agentCapabilities"`
	Meta json.RawMessage `json:"_meta"`
}

func (d *Driver) start(askEnvironment func(string) ([]string, error)) func(context.Context, agent.Executable) (*client, error) {
	return func(ctx context.Context, executable agent.Executable) (*client, error) {
		var (
			version     string
			environment []string
		)
		if askEnvironment != nil {
			version = d.program.RefreshVersion(ctx, executable)
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := d.program.CheckMinimum(version); err != nil {
				return nil, err
			}
			var err error
			if environment, err = askEnvironment(version); err != nil {
				return nil, err
			}
		} else {
			version = d.program.Version(ctx, executable)
		}
		ctx, cancel := context.WithTimeout(ctx, agent.StartTimeout)
		defer cancel()
		process, err := agent.StartProcess(agent.ProcessOptions{
			Agent: d.profile.agent, Executable: executable, Version: version, Arguments: d.profile.arguments,
			Environment: environment, Log: d.log,
		})
		if err != nil {
			return nil, agent.StartFailed(d.program)
		}
		c := &client{sessions: map[string]*session{}, defaultModels: map[string]string{}}
		ready := make(chan struct{})
		c.Conn = agent.NewConn(process, "2.0", func(message agent.Incoming) {
			<-ready
			c.handle(message)
		})
		close(ready)
		params := wire.InitializeRequest{
			ProtocolVersion: wire.ProtocolVersion,
			ClientInfo:      &wire.Implementation{Name: "byoa", Title: "BYOA by Delino", Version: agent.Version},
		}
		if err := c.Call(ctx, wire.MethodInitialize, params, &c.initialized); err != nil {
			go c.Stop(agent.StopStartFailed)
			return nil, agent.Failure("initialize", err)
		}
		return c, nil
	}
}

// Status implements agent.Driver.
func (d *Driver) Status(ctx context.Context) *byoav1.AgentStatus {
	installation := d.program.Inspect(ctx)
	status := d.program.NewStatus(installation)
	if installation.State != byoav1.InstallState_INSTALL_STATE_INSTALLED {
		return status
	}
	status.LoginMethods = d.profile.loginMethods
	status.Capabilities = d.profile.capabilities
	status.LoginState, status.Account = d.profile.account(ctx, d, installation.Executable)
	return status
}

// Login implements agent.Driver.
func (d *Driver) Login(ctx context.Context, method byoav1.LoginMethod, progress func(*byoav1.LoginProgress)) error {
	if len(d.profile.loginMethods) == 0 || d.profile.loginMethods[0] != method {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "%s does not support this login method", d.profile.name)
	}
	executable, err := d.program.Require(ctx)
	if err != nil {
		return err
	}
	// The login runs in another process, so the shared one has the old state.
	defer d.retire()
	err = d.profile.login(ctx, d, executable.Path, progress)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_FAILED, "%s did not complete the login", d.profile.name)
	}
	return nil
}

// Logout implements agent.Driver.
func (d *Driver) Logout(ctx context.Context) error {
	if len(d.profile.logout) == 0 {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "%s does not support a logout", d.profile.name)
	}
	executable, err := d.program.Require(ctx)
	if err != nil {
		return err
	}
	defer d.retire()
	if _, _, err := agent.Output(ctx, executable.Path, d.profile.logout...); err != nil {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "%s could not log out", d.profile.name)
	}
	return nil
}

// handle gets the messages of the process in their order.
func (c *client) handle(message agent.Incoming) {
	var target struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.Unmarshal(message.Params, &target)
	c.mu.Lock()
	s := c.sessions[target.SessionID]
	c.mu.Unlock()
	switch {
	case message.Method == wire.MethodSessionUpdate && s != nil:
		s.update(message.Params)
	case message.Method == wire.MethodRequestPermission && message.ID != nil:
		if s == nil {
			c.Reply(message.ID, cancelledOutcome())
			return
		}
		s.permission(message)
	case message.ID != nil:
		c.ReplyError(message.ID, agent.RPCMethodNotFound, "byoa does not support this request")
	}
}

func cancelledOutcome() map[string]any {
	return map[string]any{"outcome": map[string]any{"outcome": "cancelled"}}
}

// sessionState is the reply to the methods that open a session.
type sessionState struct {
	SessionID string `json:"sessionId"`
	Modes     *struct {
		Current string `json:"currentModeId"`
	} `json:"modes"`
	Options []configOption `json:"configOptions"`
}

type configOption struct {
	ID       string          `json:"id"`
	Category string          `json:"category"`
	Current  json.RawMessage `json:"currentValue"`
	Options  json.RawMessage `json:"options"`
}

// model returns the model option of the session.
func (s sessionState) model() (option configOption, current string, found bool) {
	for _, option := range s.Options {
		if option.Category == "model" && json.Unmarshal(option.Current, &current) == nil {
			return option, current, true
		}
	}
	return configOption{}, "", false
}

// offers reports whether a value is in the options, which can have groups.
func (o configOption) offers(value string) bool {
	type entry struct {
		Value   string  `json:"value"`
		Options []entry `json:"options"`
	}
	var entries []entry
	if json.Unmarshal(o.Options, &entries) != nil {
		return false
	}
	for _, entry := range entries {
		if entry.Value == value {
			return true
		}
		for _, nested := range entry.Options {
			if nested.Value == value {
				return true
			}
		}
	}
	return false
}

// Run implements agent.Driver.
func (d *Driver) Run(ctx context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
	pool := d.ask
	if request.AutoApprove {
		pool = d.automatic
	}
	c, release, err := pool.Acquire(ctx, false)
	if err != nil {
		return 0, err
	}
	defer release()
	sessionID, model, err := d.open(ctx, c, request)
	if sessionID != "" {
		defer c.closeSession(ctx, sessionID)
	}
	if err != nil {
		return 0, d.failure("session/new", err)
	}
	sink.Started(sessionID, model)

	s := newSession(c, sink, request.Directory)
	c.mu.Lock()
	c.sessions[sessionID] = s
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.sessions, sessionID)
		c.mu.Unlock()
	}()

	type promptResult struct {
		reason string
		err    error
	}
	finished := make(chan promptResult, 1)
	callContext, cancelCall := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelCall()
	// Send the prompt here, so that a cancellation cannot arrive before it.
	wait := c.Send(wire.MethodSessionPrompt, wire.TextPrompt(sessionID, request.Prompt))
	go func() {
		var response wire.PromptResponse
		err := wait(callContext, &response)
		finished <- promptResult{reason: response.StopReason, err: err}
	}()
	select {
	case result := <-finished:
		if result.err != nil {
			return 0, d.failure("session/prompt", result.err)
		}
		return outcome(result.reason)
	case <-ctx.Done():
	}
	// An agent that does not read its input must not delay the time limit.
	go func() { _ = c.Notify(wire.MethodSessionCancel, wire.CancelNotification{SessionID: sessionID}) }()
	timer := time.NewTimer(agent.CancelTimeout)
	defer timer.Stop()
	select {
	case <-finished:
	case <-timer.C:
		c.Kill(agent.StopCancelFailed)
	}
	return 0, ctx.Err()
}

func outcome(reason string) (byoav1.RunOutcome, error) {
	switch reason {
	case "end_turn":
		return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
	case "refusal":
		return byoav1.RunOutcome_RUN_OUTCOME_REFUSED, nil
	case "max_tokens", "max_turn_requests":
		return byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED, nil
	case "cancelled":
		// Grok ends the turn after a rejected action.
		return byoav1.RunOutcome_RUN_OUTCOME_REJECTED, nil
	default:
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "the agent ended the turn without a known reason")
	}
}

// failure converts an error of the agent.
func (d *Driver) failure(method string, err error) error {
	var rejected *agent.RPCError
	if errors.As(err, &rejected) {
		// Grok reports a rejected credential as an internal error with the
		// status of the HTTP response.
		var data struct {
			Status int `json:"http_status"`
		}
		_ = json.Unmarshal(rejected.Data, &data)
		if rejected.Code == authRequired || data.Status == 401 {
			return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED, "%s needs a login", d.profile.name)
		}
	}
	return agent.Failure(method, err)
}

// open starts or resumes a session and applies the settings of the run. It
// returns the session ID also with an error, when the session is open.
func (d *Driver) open(ctx context.Context, c *client, request agent.RunRequest) (sessionID, model string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 2*agent.StartTimeout)
	defer cancel()
	wanted := request.Model
	if request.SessionID != "" && wanted == "" {
		// A resumed session keeps the model of its last run, so select the
		// default model.
		if wanted, err = d.modelOfNewSession(ctx, c, request.Directory); err != nil {
			return "", "", err
		}
	}
	params := d.sessionParams(request.Directory)
	method := "session/new"
	if request.SessionID != "" {
		params["sessionId"] = request.SessionID
		method = "session/load"
		if c.initialized.Capabilities.Session.Resume {
			// Unlike a load, a resume does not send the earlier messages again.
			method = "session/resume"
		}
	}
	var state sessionState
	if err := c.Call(ctx, method, params, &state); err != nil {
		var rejected *agent.RPCError
		if request.SessionID != "" && errors.As(err, &rejected) && isMissingSession(rejected.Code) {
			return "", "", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "%s cannot open the session", d.profile.name)
		}
		return "", "", err
	}
	if request.SessionID != "" {
		state.SessionID = request.SessionID
	}
	option, current, found := state.model()
	if request.SessionID == "" && found {
		c.mu.Lock()
		c.defaultModels[request.Directory] = current
		c.mu.Unlock()
	}
	if wanted != "" && wanted != current {
		if !found || !option.offers(wanted) {
			return state.SessionID, "", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "%s does not have this model", d.profile.name)
		}
		if err := c.Call(ctx, wire.MethodSessionSetConfig, wire.SetConfigOptionRequest{
			SessionID: state.SessionID, ConfigID: option.ID, Value: wanted,
		}, nil); err != nil {
			return state.SessionID, "", err
		}
		current = wanted
	}
	if d.profile.askMode != "" && state.Modes != nil && state.Modes.Current != d.profile.askMode {
		// The settings of the user can start a session in a mode that acts
		// without a request. An automatic run also uses this mode, because
		// Execution answers its requests.
		if err := c.Call(ctx, wire.MethodSessionSetMode, wire.SetModeRequest{
			SessionID: state.SessionID, ModeID: d.profile.askMode,
		}, nil); err != nil {
			return state.SessionID, "", err
		}
	}
	return state.SessionID, current, nil
}

// isMissingSession reports whether a failed resume means that the agent does
// not have the session. ACP has the code -32002 for it, but Grok, Antigravity
// and OpenCode 1 reply with an internal error, and OpenCode 2 with invalid
// params.
func isMissingSession(code int) bool {
	switch code {
	case -32002, agent.RPCInvalidParams, agent.RPCInternalError:
		return true
	default:
		return false
	}
}

func (d *Driver) sessionParams(directory string) map[string]any {
	params := map[string]any{"cwd": directory, "mcpServers": []any{}}
	if d.profile.sessionMeta != nil {
		params["_meta"] = d.profile.sessionMeta
	}
	return params
}

// modelOfNewSession returns the default model. ACP reports it only in a
// session, so the first call for a directory can open an empty one.
func (d *Driver) modelOfNewSession(ctx context.Context, c *client, directory string) (string, error) {
	c.mu.Lock()
	known := c.defaultModels[directory]
	c.mu.Unlock()
	if known != "" {
		return known, nil
	}
	var state sessionState
	if err := c.Call(ctx, "session/new", d.sessionParams(directory), &state); err != nil {
		return "", err
	}
	c.closeSession(ctx, state.SessionID)
	_, current, _ := state.model()
	c.mu.Lock()
	c.defaultModels[directory] = current
	c.mu.Unlock()
	return current, nil
}

// closeSession frees the memory of a session. The agent keeps its record, so a
// later run can resume it.
func (c *client) closeSession(ctx context.Context, sessionID string) {
	if !c.initialized.Capabilities.Session.Close {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agent.StopTimeout)
	defer cancel()
	_ = c.Call(ctx, "session/close", map[string]string{"sessionId": sessionID}, nil)
}
