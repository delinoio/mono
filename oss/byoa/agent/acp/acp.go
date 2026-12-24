// SPDX-License-Identifier: Apache-2.0

// Package acp is the driver for agents with an Agent Client Protocol (ACP)
// server in their own command. See https://agentclientprotocol.com/. A profile
// holds what is different between the agents.
package acp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/internal/install"
	"github.com/delinoio/mono/oss/byoa/internal/process"
	"github.com/delinoio/mono/oss/byoa/internal/rpc"
	"github.com/delinoio/mono/oss/byoa/internal/shared"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// protocolVersion is the major version of ACP that the driver uses.
const protocolVersion = 1

// The error codes of ACP agents.
const (
	codeAuthRequired = -32000
	codeNotFound     = -32002
	// Grok Build and OpenCode use this code for a usage limit.
	codeUsageLimit = -32003
)

const statusTimeout = 20 * time.Second

// closeTimeout limits the call that releases a session after a run.
const closeTimeout = 5 * time.Second

// profile describes one agent.
type profile struct {
	agent          byoav1.Agent
	command        string
	args           []string
	homeDirs       []string
	minimumVersion string
	loginMethods   []byoav1.LoginMethod
	logout         bool

	// askEnv returns additional environment values that make the agent ask for
	// permission. Nil means that the agent asks without them. An agent with
	// askEnv has one process for each permission mode.
	askEnv func() []string
	// sessionMeta is the `_meta` of the requests that open a session.
	sessionMeta map[string]any
	// opened runs after a session opened and before its prompt. It can be nil.
	opened func(c *client, session string)
	// account reads the login. It sets LoginState and Account.
	account func(ctx context.Context, c *client, status *byoav1.AgentStatus) error
	// login and signOut are nil when the user must use the agent itself.
	login   func(ctx context.Context, c *client, progress func(*byoav1.LoginProgress)) error
	signOut func(ctx context.Context, c *client) error
}

// Options configures a driver.
type Options struct {
	// Path is the program that the user selected. Empty searches for it.
	Path   string
	Logger *slog.Logger
}

// Driver implements agent.Driver.
type Driver struct {
	profile profile
	finder  *install.Finder
	// ask serves the runs that ask the user, the status and the login.
	ask *shared.Pool[*client]
	// auto serves the runs with automatic approval. It is the same pool as ask
	// when the profile has no askEnv.
	auto *shared.Pool[*client]
}

func newDriver(p profile, options Options) *Driver {
	finder := &install.Finder{Command: p.command, Selected: options.Path, HomeDirs: p.homeDirs, MinimumVersion: p.minimumVersion}
	pool := func(env func() []string) *shared.Pool[*client] {
		config := shared.Config[*client]{
			Finder:  finder,
			Args:    p.args,
			Connect: connect,
			Logger:  options.Logger.With("agent", agent.Name(p.agent)),
		}
		if env != nil {
			config.Env = env()
		}
		return shared.New(config)
	}
	d := &Driver{profile: p, finder: finder, ask: pool(p.askEnv)}
	d.auto = d.ask
	if p.askEnv != nil {
		d.auto = pool(nil)
	}
	return d
}

// Agent implements agent.Driver.
func (d *Driver) Agent() byoav1.Agent { return d.profile.agent }

// Close implements agent.Driver.
func (d *Driver) Close() {
	var group sync.WaitGroup
	group.Go(d.ask.Close)
	if d.auto != d.ask {
		group.Go(d.auto.Close)
	}
	group.Wait()
}

// Status implements agent.Driver.
func (d *Driver) Status(ctx context.Context) *byoav1.AgentStatus {
	status := d.finder.Status(ctx, d.profile.agent)
	status.LoginMethods = d.profile.loginMethods
	status.Capabilities = []byoav1.AgentCapability{
		byoav1.AgentCapability_AGENT_CAPABILITY_PERMISSION_REQUESTS,
		byoav1.AgentCapability_AGENT_CAPABILITY_RESUME_SESSION,
	}
	if d.profile.logout {
		status.Capabilities = append(status.Capabilities, byoav1.AgentCapability_AGENT_CAPABILITY_LOGOUT)
	}
	if status.GetInstallState() != byoav1.InstallState_INSTALL_STATE_INSTALLED {
		return status
	}
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	lease, err := d.ask.Acquire(ctx, true)
	if err != nil {
		return status
	}
	defer lease.Release()
	if err := d.profile.account(ctx, lease.Client, status); err != nil {
		status.LoginState = byoav1.LoginState_LOGIN_STATE_UNKNOWN
		status.Account = nil
	}
	return status
}

// Login implements agent.Driver.
func (d *Driver) Login(ctx context.Context, method byoav1.LoginMethod, progress func(*byoav1.LoginProgress)) error {
	if d.profile.login == nil || method != byoav1.LoginMethod_LOGIN_METHOD_BROWSER {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "%s does not support the login method", d.profile.command)
	}
	lease, err := d.ask.Acquire(ctx, false)
	if err != nil {
		return err
	}
	defer lease.Release()
	return d.profile.login(ctx, lease.Client, progress)
}

// Logout implements agent.Driver.
func (d *Driver) Logout(ctx context.Context) error {
	if d.profile.signOut == nil {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "%s does not support a logout by byoa", d.profile.command)
	}
	lease, err := d.ask.Acquire(ctx, false)
	if err != nil {
		return err
	}
	defer lease.Release()
	return d.profile.signOut(ctx, lease.Client)
}

// convertError converts the error of a call. fallback says what failed.
func (d *Driver) convertError(ctx context.Context, err error, fallback string) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var known *agent.Error
	if errors.As(err, &known) {
		return known
	}
	if errors.Is(err, rpc.ErrClosed) {
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "%s ended unexpectedly", d.profile.command)
	}
	var refused *rpc.Error
	if errors.As(err, &refused) {
		switch refused.Code {
		case codeAuthRequired:
			return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED, "%s needs a login", d.profile.command)
		case codeUsageLimit:
			limit := agent.Errorf(byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED, "the usage limit is reached")
			var data struct {
				RetryAfterMs int64 `json:"retryAfterMs"`
			}
			if json.Unmarshal(refused.Data, &data) == nil && data.RetryAfterMs > 0 {
				limit.RetryTime = time.Now().Add(time.Duration(data.RetryAfterMs) * time.Millisecond)
			}
			return limit
		}
	}
	return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "%s %s", d.profile.command, fallback)
}

// client is the connection to one ACP server.
type client struct {
	conn       *rpc.Conn
	initialize initializeResult

	mu    sync.Mutex
	turns map[string]*turn
}

type initializeResult struct {
	ProtocolVersion int `json:"protocolVersion"`
	Capabilities    struct {
		LoadSession bool `json:"loadSession"`
		Session     struct {
			Resume *struct{} `json:"resume"`
			Close  *struct{} `json:"close"`
		} `json:"sessionCapabilities"`
	} `json:"agentCapabilities"`
	AuthMethods []struct {
		ID string `json:"id"`
	} `json:"authMethods"`
	// Meta has extensions of Grok Build.
	Meta struct {
		DefaultAuthMethodID string `json:"defaultAuthMethodId"`
		ModelState          struct {
			CurrentModelID string `json:"currentModelId"`
		} `json:"modelState"`
	} `json:"_meta"`
}

func connect(ctx context.Context, p *process.Process) (*client, error) {
	c := &client{turns: map[string]*turn{}}
	c.conn = rpc.New(p.Stdout, p.Stdin, c)
	// The agent uses its own tools, so the client offers no file system and no
	// terminal.
	err := c.conn.Call(ctx, "initialize", map[string]any{
		"protocolVersion":    protocolVersion,
		"clientCapabilities": map[string]any{"fs": map[string]any{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		"clientInfo":         map[string]any{"name": "byoa", "title": "BYOA by Delino", "version": "1"},
	}, &c.initialize)
	if err != nil {
		return nil, err
	}
	if c.initialize.ProtocolVersion != protocolVersion {
		return nil, fmt.Errorf("acp: protocol version %d", c.initialize.ProtocolVersion)
	}
	return c, nil
}

// Done implements shared.Client.
func (c *client) Done() <-chan struct{} { return c.conn.Done() }

func (c *client) turn(session string) *turn {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turns[session]
}

func (c *client) follow(session string, t *turn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.turns[session] = t
}

func (c *client) unfollow(session string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.turns, session)
}

// Notify implements rpc.Handler.
func (c *client) Notify(method string, params json.RawMessage) {
	if method != "session/update" {
		return
	}
	var notification struct {
		SessionID string `json:"sessionId"`
		Update    update `json:"update"`
	}
	if json.Unmarshal(params, &notification) != nil {
		return
	}
	if t := c.turn(notification.SessionID); t != nil {
		t.update(notification.Update)
	}
}

// Request implements rpc.Handler.
func (c *client) Request(request *rpc.Request) {
	if request.Method != "session/request_permission" {
		// Forms and questions of the agent have no counterpart in the protocol.
		request.Fail(rpc.CodeMethodNotFound, "byoa does not support this request")
		return
	}
	var params permissionParams
	if err := json.Unmarshal(request.Params, &params); err != nil || len(params.Options) == 0 {
		request.Fail(rpc.CodeInvalidParams, "invalid permission request")
		return
	}
	t := c.turn(params.SessionID)
	if t == nil || !t.askPermission(request, params) {
		request.Reply(cancelledOutcome)
	}
}
