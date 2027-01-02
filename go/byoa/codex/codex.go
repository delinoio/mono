// SPDX-License-Identifier: Apache-2.0

// Package codex drives the installed OpenAI Codex through `codex app-server`.
// One process serves all sessions.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/delinoio/mono/go/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// minimumVersion is the oldest version that was tested with this driver.
const minimumVersion = "0.160.0"

// Driver implements agent.Driver.
type Driver struct {
	program *agent.Program
	pool    *agent.Pool[*client]
	log     *slog.Logger
	// startTimeout and cancelTimeout limit the wait for the ID of a new turn.
	startTimeout, cancelTimeout time.Duration
}

// New returns a driver. path is the executable that the user selected, or
// empty.
func New(path string, log *slog.Logger) *Driver {
	program := &agent.Program{
		Agent: byoav1.Agent_AGENT_CODEX, Name: "codex", Minimum: minimumVersion, Override: path, Log: log,
	}
	d := &Driver{program: program, log: log, startTimeout: agent.StartTimeout, cancelTimeout: agent.CancelTimeout}
	d.pool = agent.NewPool(program, d.start)
	return d
}

func (d *Driver) Agent() byoav1.Agent { return d.program.Agent }

func (d *Driver) Close() { d.pool.Close() }

// client is the connection to one app-server process.
type client struct {
	*agent.Conn
	log *slog.Logger

	mu sync.Mutex
	// turns has the active turn of each thread.
	turns map[string]*turn
	// parents maps the thread of a subagent to the thread that started it.
	parents map[string]string
	// started has the threads that a run of this process opened. A thread stays
	// here after its run ended, so that the driver can tell a subagent of an
	// ended run from a subagent of an earlier process.
	started map[string]struct{}
	// logins has the results by login ID. The result can arrive before the
	// driver waits for it.
	logins map[string]chan loginCompleted
}

func (d *Driver) start(ctx context.Context, executable agent.Executable) (*client, error) {
	version := d.program.Version(ctx, executable)
	ctx, cancel := context.WithTimeout(ctx, agent.StartTimeout)
	defer cancel()
	process, err := agent.StartProcess(agent.ProcessOptions{
		Agent: d.program.Agent, Executable: executable, Version: version, Arguments: []string{"app-server"}, Log: d.log,
	})
	if err != nil {
		return nil, agent.StartFailed(d.program)
	}
	c := &client{log: d.log, turns: map[string]*turn{}, parents: map[string]string{}, started: map[string]struct{}{}, logins: map[string]chan loginCompleted{}}
	ready := make(chan struct{})
	c.Conn = agent.NewConn(process, "", func(message agent.Incoming) {
		<-ready
		c.handle(message)
	})
	close(ready)
	params := map[string]any{
		"clientInfo":   map[string]string{"name": "byoa", "title": "BYOA by Delino", "version": agent.Version},
		"capabilities": map[string]bool{"experimentalApi": false, "requestAttestation": false},
	}
	if err := c.Call(ctx, "initialize", params, nil); err != nil {
		c.Stop(agent.StopStartFailed)
		return nil, agent.Failure("initialize", err)
	}
	if err := c.Notify("initialized", nil); err != nil {
		c.Stop(agent.StopStartFailed)
		return nil, agent.StartFailed(d.program)
	}
	return c, nil
}

// Status implements agent.Driver.
func (d *Driver) Status(ctx context.Context) *byoav1.AgentStatus {
	installation := d.program.Inspect(ctx)
	status := d.program.NewStatus(installation)
	if installation.State != byoav1.InstallState_INSTALL_STATE_INSTALLED {
		return status
	}
	status.LoginMethods = []byoav1.LoginMethod{
		byoav1.LoginMethod_LOGIN_METHOD_BROWSER, byoav1.LoginMethod_LOGIN_METHOD_DEVICE_CODE,
	}
	status.Capabilities = []byoav1.AgentCapability{
		byoav1.AgentCapability_AGENT_CAPABILITY_PERMISSION_REQUESTS,
		byoav1.AgentCapability_AGENT_CAPABILITY_RESUME_SESSION,
		byoav1.AgentCapability_AGENT_CAPABILITY_LOGOUT,
	}
	c, release, err := d.pool.Acquire(ctx, true)
	if err != nil {
		return status
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, agent.StartTimeout)
	defer cancel()
	var response struct {
		Account *struct {
			Type     string `json:"type"`
			Email    string `json:"email"`
			PlanType string `json:"planType"`
		} `json:"account"`
		RequiresOpenAIAuth bool `json:"requiresOpenaiAuth"`
	}
	if err := c.Call(ctx, "account/read", map[string]bool{"refreshToken": false}, &response); err != nil {
		return status
	}
	switch {
	case response.Account != nil:
		status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_IN
		status.Account = &byoav1.Account{Kind: byoav1.AccountKind_ACCOUNT_KIND_OTHER}
		switch response.Account.Type {
		case "chatgpt":
			status.Account.Kind = byoav1.AccountKind_ACCOUNT_KIND_SUBSCRIPTION
			status.Account.DisplayName = response.Account.Email
			if response.Account.PlanType != "unknown" {
				status.Account.PlanName = response.Account.PlanType
			}
		case "apiKey":
			status.Account.Kind = byoav1.AccountKind_ACCOUNT_KIND_API_KEY
		}
	case response.RequiresOpenAIAuth:
		status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_OUT
	default:
		// The user configured a model provider that needs no OpenAI login.
		status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_IN
		status.Account = &byoav1.Account{Kind: byoav1.AccountKind_ACCOUNT_KIND_OTHER}
	}
	return status
}

type loginCompleted struct {
	LoginID string `json:"loginId"`
	Success bool   `json:"success"`
}

func (c *client) login(id string) chan loginCompleted {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.logins[id] == nil {
		c.logins[id] = make(chan loginCompleted, 1)
	}
	return c.logins[id]
}

// Login implements agent.Driver.
func (d *Driver) Login(ctx context.Context, method byoav1.LoginMethod, progress func(*byoav1.LoginProgress)) error {
	var kind string
	switch method {
	case byoav1.LoginMethod_LOGIN_METHOD_BROWSER:
		kind = "chatgpt"
	case byoav1.LoginMethod_LOGIN_METHOD_DEVICE_CODE:
		kind = "chatgptDeviceCode"
	default:
		return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "codex does not support this login method")
	}
	c, release, err := d.pool.Acquire(ctx, false)
	if err != nil {
		return err
	}
	defer release()
	var started struct {
		LoginID         string `json:"loginId"`
		AuthURL         string `json:"authUrl"`
		VerificationURL string `json:"verificationUrl"`
		UserCode        string `json:"userCode"`
	}
	// Codex keeps a login that it started, so a cancellation must not hide its ID.
	callContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), agent.StartTimeout)
	defer cancel()
	if err := c.Call(callContext, "account/login/start", map[string]string{"type": kind}, &started); err != nil {
		return agent.Failure("account/login/start", err)
	}
	completed := c.login(started.LoginID)
	defer func() {
		c.mu.Lock()
		delete(c.logins, started.LoginID)
		c.mu.Unlock()
	}()
	if ctx.Err() == nil {
		if kind == "chatgpt" {
			progress(&byoav1.LoginProgress{Step: &byoav1.LoginProgress_Browser{Browser: &byoav1.BrowserLogin{Url: started.AuthURL}}})
		} else {
			progress(&byoav1.LoginProgress{Step: &byoav1.LoginProgress_DeviceCode{DeviceCode: &byoav1.DeviceCodeLogin{
				VerificationUrl: started.VerificationURL, UserCode: started.UserCode,
			}}})
		}
	}
	select {
	case result := <-completed:
		if !result.Success {
			return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_FAILED, "codex did not complete the login")
		}
		return nil
	case <-ctx.Done():
		cancelContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), agent.CancelTimeout)
		defer cancel()
		_ = c.Call(cancelContext, "account/login/cancel", map[string]string{"loginId": started.LoginID}, nil)
		return ctx.Err()
	case <-c.Closed():
		return agent.Failure("account/login/start", agent.ErrConnectionClosed)
	}
}

// Logout implements agent.Driver.
func (d *Driver) Logout(ctx context.Context) error {
	c, release, err := d.pool.Acquire(ctx, false)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, agent.StartTimeout)
	defer cancel()
	return agent.Failure("account/logout", c.Call(ctx, "account/logout", nil, nil))
}

// handle gets the messages of the process in their order.
func (c *client) handle(message agent.Incoming) {
	if message.Method == "account/login/completed" {
		var result loginCompleted
		if json.Unmarshal(message.Params, &result) == nil && result.LoginID != "" {
			select {
			case c.login(result.LoginID) <- result:
			default:
			}
		}
		return
	}
	var target struct {
		ThreadID string `json:"threadId"`
		Thread   struct {
			ID       string `json:"id"`
			ParentID string `json:"parentThreadId"`
		} `json:"thread"`
	}
	_ = json.Unmarshal(message.Params, &target)
	if message.Method == "thread/started" && target.Thread.ParentID != "" {
		c.mu.Lock()
		c.parents[target.Thread.ID] = target.Thread.ParentID
		c.mu.Unlock()
		return
	}
	if message.ID != nil {
		// A subagent has its own thread. Its requests belong to the run that
		// started it.
		if t := c.turnOf(target.ThreadID, true); t != nil {
			t.request(message, target.ThreadID)
		} else {
			c.log.Warn("codex request has no run", "method", message.Method, "thread", target.ThreadID)
			c.ReplyError(message.ID, agent.RPCMethodNotFound, "no run is active for this request")
		}
		return
	}
	// Codex names the thread of the subagent also when it withdraws a request of
	// it. The other notifications of a subagent are not part of the run, but its
	// file-change items can describe a request that the run receives.
	t := c.turnOf(target.ThreadID, true)
	if t == nil {
		return
	}
	switch {
	case target.ThreadID == t.thread, message.Method == "serverRequest/resolved":
		t.notification(message)
	case message.Method == "item/started", message.Method == "item/completed":
		t.subagentItem(target.ThreadID, message)
	}
}

func (c *client) turnOf(threadID string, withParents bool) *turn {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t := c.turns[threadID]; t != nil || !withParents {
		return t
	}
	if _, ended := c.started[threadID]; ended {
		// The run of this thread ended. Another run must not get its requests.
		return nil
	}
	for range 32 {
		parent, found := c.parents[threadID]
		if !found {
			break
		}
		if t := c.turns[parent]; t != nil {
			return t
		}
		if _, ended := c.started[parent]; ended {
			return nil
		}
		threadID = parent
	}
	// A subagent of an earlier process is unknown here. Its request can belong
	// only to the active turn, when there is just one.
	if len(c.turns) == 1 {
		for _, t := range c.turns {
			return t
		}
	}
	return nil
}

// Run implements agent.Driver.
func (d *Driver) Run(ctx context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
	c, release, err := d.pool.Acquire(ctx, false)
	if err != nil {
		return 0, err
	}
	defer release()
	policy := policyOf(request.AutoApprove)
	threadID, model, err := c.open(ctx, request, policy)
	if err != nil {
		return 0, err
	}
	defer c.unsubscribe(ctx, threadID)
	sink.Started(threadID, model)

	t := newTurn(c, sink, threadID, request.AllowCodexPersistentRules)
	c.mu.Lock()
	c.turns[threadID] = t
	c.started[threadID] = struct{}{}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		// Keep the subagents of the thread, because a later turn can use them.
		delete(c.turns, threadID)
		c.mu.Unlock()
	}()

	params := map[string]any{
		"threadId":          threadID,
		"input":             []any{map[string]any{"type": "text", "text": request.Prompt, "text_elements": []any{}}},
		"cwd":               request.Directory,
		"approvalPolicy":    policy.approval,
		"approvalsReviewer": "user",
		"sandboxPolicy":     policy.turnSandbox,
	}
	if model != "" {
		params["model"] = model
	}
	var started struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	// A turn that Codex started must be interrupted by its ID, so do not leave
	// this call at once when ctx ends.
	callContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), d.startTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(d.cancelTimeout, cancel) })
	defer stop()
	if err := c.Call(callContext, "turn/start", params, &started); err != nil {
		if callContext.Err() != nil {
			// The turn can run without a known ID, so nothing else can stop it.
			c.Kill(agent.StopCancelFailed)
		}
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, agent.Failure("turn/start", err)
	}
	for ctx.Err() == nil {
		select {
		case result := <-t.completed:
			// An earlier turn of a resumed thread can still end.
			if result.ID == started.Turn.ID {
				return outcome(ctx, c, result)
			}
		case <-c.Closed():
			return 0, agent.Failure("the turn", agent.ErrConnectionClosed)
		case <-ctx.Done():
		}
	}
	interruptContext, cancelInterrupt := context.WithTimeout(context.WithoutCancel(ctx), agent.CancelTimeout)
	defer cancelInterrupt()
	// An agent that does not read its input must not delay the time limit.
	go func() {
		_ = c.Call(interruptContext, "turn/interrupt", map[string]string{"threadId": threadID, "turnId": started.Turn.ID}, nil)
	}()
	select {
	case <-t.completed:
	case <-c.Closed():
	case <-interruptContext.Done():
		c.Kill(agent.StopCancelFailed)
	}
	return 0, ctx.Err()
}

type policy struct {
	approval    string
	sandbox     string
	turnSandbox map[string]any
}

func policyOf(autoApprove bool) policy {
	if autoApprove {
		return policy{approval: "never", sandbox: "danger-full-access", turnSandbox: map[string]any{"type": "dangerFullAccess"}}
	}
	// "untrusted" asks before each command that is not a known read.
	return policy{approval: "untrusted", sandbox: "workspace-write", turnSandbox: map[string]any{
		"type": "workspaceWrite", "writableRoots": []string{}, "networkAccess": false,
		"excludeTmpdirEnvVar": false, "excludeSlashTmp": false,
	}}
}

// open starts or resumes a thread and returns its ID and model.
func (c *client) open(ctx context.Context, request agent.RunRequest, policy policy) (threadID, model string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 2*agent.StartTimeout)
	defer cancel()
	params := map[string]any{
		"cwd": request.Directory, "approvalPolicy": policy.approval,
		"approvalsReviewer": "user", "sandbox": policy.sandbox,
	}
	method := "thread/start"
	model = request.Model
	if request.SessionID != "" {
		method = "thread/resume"
		params["threadId"] = request.SessionID
		params["excludeTurns"] = true
		if model == "" {
			// A resumed thread keeps the model of its last turn, so name the
			// default model.
			model = c.defaultModel(ctx, request.Directory)
		}
	}
	if model != "" {
		params["model"] = model
	}
	var response struct {
		Model  string `json:"model"`
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	if err := c.Call(ctx, method, params, &response); err != nil {
		var rejected *agent.RPCError
		// Codex uses the code for an invalid request also for a missing thread.
		if request.SessionID != "" && errors.As(err, &rejected) && rejected.Code == agent.RPCInvalidRequest {
			return "", "", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_NOT_FOUND, "codex cannot open the session")
		}
		return "", "", agent.Failure(method, err)
	}
	if model == "" {
		model = response.Model
	}
	return response.Thread.ID, model, nil
}

// unsubscribe lets Codex unload the thread, which otherwise stays in memory as
// long as the process runs. A later run resumes the thread.
func (c *client) unsubscribe(ctx context.Context, threadID string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agent.StopTimeout)
	defer cancel()
	_ = c.Call(ctx, "thread/unsubscribe", map[string]string{"threadId": threadID}, nil)
}

// defaultModel returns the model that a new thread uses, or an empty string.
func (c *client) defaultModel(ctx context.Context, directory string) string {
	var config struct {
		Config struct {
			Model string `json:"model"`
		} `json:"config"`
	}
	if c.Call(ctx, "config/read", map[string]string{"cwd": directory}, &config) == nil && config.Config.Model != "" {
		return config.Config.Model
	}
	var models struct {
		Data []struct {
			Model     string `json:"model"`
			IsDefault bool   `json:"isDefault"`
		} `json:"data"`
	}
	if c.Call(ctx, "model/list", map[string]any{}, &models) == nil {
		for _, model := range models.Data {
			if model.IsDefault {
				return model.Model
			}
		}
	}
	return ""
}

// outcome converts the result of a turn.
func outcome(ctx context.Context, c *client, result turnResult) (byoav1.RunOutcome, error) {
	if result.Status == "completed" {
		return byoav1.RunOutcome_RUN_OUTCOME_COMPLETED, nil
	}
	if result.Status == "interrupted" {
		// The decision "cancel" ends the turn.
		return byoav1.RunOutcome_RUN_OUTCOME_REJECTED, nil
	}
	code := result.code()
	switch code {
	case "usageLimitExceeded", "apiKeySpendLimitExceeded", "projectSpendLimitExceeded",
		"organizationSpendLimitExceeded", "gatewaySpendLimitExceeded":
		return 0, &agent.Error{
			Code:      byoav1.ErrorCode_ERROR_CODE_USAGE_LIMIT_REACHED,
			Message:   "codex reached a usage limit",
			RetryTime: c.resetTime(ctx),
		}
	case "unauthorized":
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_REQUIRED, "codex needs a login")
	case "modelNotFound":
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "codex does not have this model")
	case "contextWindowExceeded", "sessionBudgetExceeded":
		return byoav1.RunOutcome_RUN_OUTCOME_LIMIT_REACHED, nil
	case "cyberPolicy", "bioPolicy", "misalignmentPolicyViolation":
		return byoav1.RunOutcome_RUN_OUTCOME_REFUSED, nil
	default:
		return 0, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "codex could not complete the turn")
	}
}

// resetTime returns when the used limits reset, or zero.
func (c *client) resetTime(ctx context.Context) time.Time {
	ctx, cancel := context.WithTimeout(ctx, agent.CancelTimeout)
	defer cancel()
	type window struct {
		UsedPercent float64 `json:"usedPercent"`
		ResetsAt    int64   `json:"resetsAt"`
	}
	var response struct {
		RateLimits struct {
			Primary   *window `json:"primary"`
			Secondary *window `json:"secondary"`
		} `json:"rateLimits"`
	}
	if c.Call(ctx, "account/rateLimits/read", nil, &response) != nil {
		return time.Time{}
	}
	var latest int64
	for _, limit := range []*window{response.RateLimits.Primary, response.RateLimits.Secondary} {
		if limit != nil && limit.UsedPercent >= 100 {
			latest = max(latest, limit.ResetsAt)
		}
	}
	if latest == 0 {
		return time.Time{}
	}
	return time.Unix(latest, 0)
}
