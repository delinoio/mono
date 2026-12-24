// SPDX-License-Identifier: Apache-2.0

// Package codex is the driver for OpenAI Codex. It uses the installed
// `codex app-server`. The message types follow the output of
// `codex app-server generate-ts`.
package codex

import (
	"context"
	"encoding/json"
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

// minimumVersion is the oldest version whose app-server has every method and
// field that the driver uses.
const minimumVersion = "0.172.0"

// statusTimeout limits the calls that read the account.
const statusTimeout = 20 * time.Second

// Options configures the driver.
type Options struct {
	// Path is the program that the user selected. Empty searches for it.
	Path   string
	Logger *slog.Logger
}

// Driver implements agent.Driver.
type Driver struct {
	finder *install.Finder
	pool   *shared.Pool[*client]
}

// New returns the driver. It starts no process.
func New(options Options) *Driver {
	finder := &install.Finder{Command: "codex", Selected: options.Path, MinimumVersion: minimumVersion}
	return &Driver{
		finder: finder,
		pool: shared.New(shared.Config[*client]{
			Finder:  finder,
			Args:    []string{"app-server"},
			Connect: connect,
			Logger:  options.Logger.With("agent", agent.Name(byoav1.Agent_AGENT_CODEX)),
		}),
	}
}

// Agent implements agent.Driver.
func (d *Driver) Agent() byoav1.Agent { return byoav1.Agent_AGENT_CODEX }

// Close implements agent.Driver.
func (d *Driver) Close() { d.pool.Close() }

// Status implements agent.Driver.
func (d *Driver) Status(ctx context.Context) *byoav1.AgentStatus {
	status := d.finder.Status(ctx, d.Agent())
	status.LoginMethods = []byoav1.LoginMethod{byoav1.LoginMethod_LOGIN_METHOD_BROWSER, byoav1.LoginMethod_LOGIN_METHOD_DEVICE_CODE}
	status.Capabilities = []byoav1.AgentCapability{
		byoav1.AgentCapability_AGENT_CAPABILITY_PERMISSION_REQUESTS,
		byoav1.AgentCapability_AGENT_CAPABILITY_RESUME_SESSION,
		byoav1.AgentCapability_AGENT_CAPABILITY_LOGOUT,
	}
	if status.GetInstallState() != byoav1.InstallState_INSTALL_STATE_INSTALLED {
		return status
	}
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	lease, err := d.pool.Acquire(ctx, true)
	if err != nil {
		return status
	}
	defer lease.Release()
	var response struct {
		Account *struct {
			Type          string `json:"type"`
			Email         string `json:"email"`
			PlanType      string `json:"planType"`
			WorkspaceName string `json:"workspaceName"`
		} `json:"account"`
		RequiresOpenaiAuth bool `json:"requiresOpenaiAuth"`
	}
	if err := lease.Client.conn.Call(ctx, "account/read", map[string]any{"refreshToken": false}, &response); err != nil {
		return status
	}
	if response.Account == nil {
		if response.RequiresOpenaiAuth {
			status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_OUT
			return status
		}
		// The user configured another model provider, which needs no login.
		status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_IN
		status.Account = &byoav1.Account{Kind: byoav1.AccountKind_ACCOUNT_KIND_OTHER}
		return status
	}
	status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_IN
	status.Account = &byoav1.Account{Kind: byoav1.AccountKind_ACCOUNT_KIND_OTHER, DisplayName: response.Account.Email}
	switch response.Account.Type {
	case "chatgpt":
		status.Account.Kind = byoav1.AccountKind_ACCOUNT_KIND_SUBSCRIPTION
		if response.Account.PlanType != "unknown" {
			status.Account.PlanName = response.Account.PlanType
		}
		if status.Account.DisplayName == "" {
			status.Account.DisplayName = response.Account.WorkspaceName
		}
	case "apiKey":
		status.Account.Kind = byoav1.AccountKind_ACCOUNT_KIND_API_KEY
	}
	return status
}

// Login implements agent.Driver.
func (d *Driver) Login(ctx context.Context, method byoav1.LoginMethod, progress func(*byoav1.LoginProgress)) error {
	var params map[string]any
	switch method {
	case byoav1.LoginMethod_LOGIN_METHOD_BROWSER:
		params = map[string]any{"type": "chatgpt"}
	case byoav1.LoginMethod_LOGIN_METHOD_DEVICE_CODE:
		params = map[string]any{"type": "chatgptDeviceCode"}
	default:
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "codex does not support the login method")
	}
	lease, err := d.pool.Acquire(ctx, false)
	if err != nil {
		return err
	}
	defer lease.Release()
	c := lease.Client

	var response struct {
		LoginID         string `json:"loginId"`
		AuthURL         string `json:"authUrl"`
		VerificationURL string `json:"verificationUrl"`
		UserCode        string `json:"userCode"`
	}
	var completed chan bool
	err = c.conn.CallThen(ctx, "account/login/start", params, func(raw json.RawMessage) error {
		if err := json.Unmarshal(raw, &response); err != nil {
			return err
		}
		completed = c.expectLogin(response.LoginID)
		return nil
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_FAILED, "codex did not start the login")
	}
	defer c.forgetLogin(response.LoginID)

	switch {
	case response.AuthURL != "":
		progress(&byoav1.LoginProgress{Step: &byoav1.LoginProgress_Browser{Browser: &byoav1.BrowserLogin{Url: response.AuthURL}}})
	case response.VerificationURL != "":
		progress(&byoav1.LoginProgress{Step: &byoav1.LoginProgress_DeviceCode{DeviceCode: &byoav1.DeviceCodeLogin{VerificationUrl: response.VerificationURL, UserCode: response.UserCode}}})
	}
	select {
	case success := <-completed:
		if !success {
			return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_FAILED, "OpenAI rejected the login or it expired")
		}
		return nil
	case <-c.conn.Done():
		return errEnded()
	case <-ctx.Done():
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), agent.CancelTimeout)
		defer cancel()
		_ = c.conn.Call(stop, "account/login/cancel", map[string]any{"loginId": response.LoginID}, nil)
		return ctx.Err()
	}
}

// Logout implements agent.Driver.
func (d *Driver) Logout(ctx context.Context) error {
	lease, err := d.pool.Acquire(ctx, false)
	if err != nil {
		return err
	}
	defer lease.Release()
	if err := lease.Client.conn.Call(ctx, "account/logout", nil, nil); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "codex did not log out")
	}
	return nil
}

func errEnded() error {
	return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "codex ended unexpectedly")
}

// client is the connection to one app-server process.
type client struct {
	conn *rpc.Conn

	mu     sync.Mutex
	logins map[string]chan bool
	// turns holds the active run of each thread. The threads of the subagents
	// of a run point to the same run.
	turns map[string]*turn
}

func connect(ctx context.Context, p *process.Process) (*client, error) {
	c := &client{logins: map[string]chan bool{}, turns: map[string]*turn{}}
	c.conn = rpc.New(p.Stdout, p.Stdin, c)
	err := c.conn.Call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "byoa", "title": "BYOA by Delino", "version": "1"},
		"capabilities": nil,
	}, nil)
	if err != nil {
		return nil, err
	}
	c.conn.Notify("initialized", nil)
	return c, nil
}

// Done implements shared.Client.
func (c *client) Done() <-chan struct{} { return c.conn.Done() }

func (c *client) expectLogin(id string) chan bool {
	completed := make(chan bool, 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.logins[id] = completed
	return completed
}

func (c *client) forgetLogin(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.logins, id)
}

func (c *client) turn(thread string) *turn {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turns[thread]
}

func (c *client) follow(thread string, t *turn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.turns[thread] = t
}

func (c *client) unfollow(t *turn) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for thread, other := range c.turns {
		if other == t {
			delete(c.turns, thread)
		}
	}
}

// Notify implements rpc.Handler.
func (c *client) Notify(method string, params json.RawMessage) {
	switch method {
	case "account/login/completed":
		var completed struct {
			LoginID string `json:"loginId"`
			Success bool   `json:"success"`
		}
		if json.Unmarshal(params, &completed) != nil {
			return
		}
		c.mu.Lock()
		waiting := c.logins[completed.LoginID]
		delete(c.logins, completed.LoginID)
		c.mu.Unlock()
		if waiting != nil {
			waiting <- completed.Success
		}
	case "thread/started":
		var started struct {
			Thread struct {
				ID       string `json:"id"`
				ParentID string `json:"parentThreadId"`
			} `json:"thread"`
		}
		if json.Unmarshal(params, &started) != nil || started.Thread.ParentID == "" {
			return
		}
		if t := c.turn(started.Thread.ParentID); t != nil {
			c.follow(started.Thread.ID, t)
		}
	default:
		var scope struct {
			ThreadID string `json:"threadId"`
		}
		if json.Unmarshal(params, &scope) != nil || scope.ThreadID == "" {
			return
		}
		if t := c.turn(scope.ThreadID); t != nil {
			t.notify(scope.ThreadID, method, params)
		}
	}
}

// Request implements rpc.Handler.
func (c *client) Request(request *rpc.Request) {
	var scope struct {
		ThreadID string `json:"threadId"`
	}
	_ = json.Unmarshal(request.Params, &scope)
	answer := decline(request.Method)
	if t := c.turn(scope.ThreadID); t != nil {
		if ask := t.approval(request); ask != nil && t.ask(func() { request.Reply(ask()) }) {
			return
		}
	}
	if answer == nil {
		request.Fail(rpc.CodeMethodNotFound, "byoa does not support this request")
		return
	}
	request.Reply(answer)
}
