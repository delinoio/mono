// SPDX-License-Identifier: Apache-2.0

// Package claude drives the installed Claude Code through its print mode with
// JSON lines. Each run has its own process.
//
// The driver never starts a login and never reads a credential: Anthropic
// does not permit another application to offer the Claude login. See
// docs/project-byoa.md#agents.
package claude

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/delinoio/mono/go/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// minimumVersion is the oldest version that was tested with this driver.
const minimumVersion = "2.1.300"

// Driver implements agent.Driver.
type Driver struct {
	program *agent.Program
	log     *slog.Logger
	// cancelTimeout is the time that Claude Code has to end a cancelled turn.
	cancelTimeout time.Duration
}

// New returns a driver. path is the executable that the user selected, or
// empty.
func New(path string, log *slog.Logger) *Driver {
	return &Driver{log: log, cancelTimeout: agent.CancelTimeout, program: &agent.Program{
		Agent: byoav1.Agent_AGENT_CLAUDE_CODE, Name: "claude", Minimum: minimumVersion, Override: path, Log: log,
	}}
}

func (d *Driver) Agent() byoav1.Agent { return d.program.Agent }

// Close implements agent.Driver. Each run stops its own process.
func (d *Driver) Close() {}

// Status implements agent.Driver.
func (d *Driver) Status(ctx context.Context) *byoav1.AgentStatus {
	installation := d.program.Inspect(ctx)
	status := d.program.NewStatus(installation)
	if installation.State != byoav1.InstallState_INSTALL_STATE_INSTALLED {
		return status
	}
	status.Capabilities = []byoav1.AgentCapability{
		byoav1.AgentCapability_AGENT_CAPABILITY_PERMISSION_REQUESTS,
		byoav1.AgentCapability_AGENT_CAPABILITY_RESUME_SESSION,
	}
	// The command exits with 1 when the user is logged out, so read the output
	// also after an error.
	output, _, _ := agent.Output(ctx, installation.Executable.Path, "auth", "status", "--json")
	var account struct {
		LoggedIn         *bool  `json:"loggedIn"`
		AuthMethod       string `json:"authMethod"`
		APIProvider      string `json:"apiProvider"`
		Email            string `json:"email"`
		SubscriptionType string `json:"subscriptionType"`
	}
	if json.Unmarshal([]byte(output), &account) != nil || account.LoggedIn == nil {
		return status
	}
	if !*account.LoggedIn {
		status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_OUT
		return status
	}
	status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_IN
	status.Account = &byoav1.Account{
		Kind: byoav1.AccountKind_ACCOUNT_KIND_OTHER, DisplayName: account.Email, PlanName: account.SubscriptionType,
	}
	switch account.AuthMethod {
	case "claude.ai", "oauth_token":
		status.Account.Kind = byoav1.AccountKind_ACCOUNT_KIND_SUBSCRIPTION
	case "api_key", "api_key_helper":
		status.Account.Kind = byoav1.AccountKind_ACCOUNT_KIND_API_KEY
	}
	return status
}

// Login implements agent.Driver. The user logs in with Claude Code itself.
func (d *Driver) Login(context.Context, byoav1.LoginMethod, func(*byoav1.LoginProgress)) error {
	return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "log in with the claude command")
}

// Logout implements agent.Driver. The user logs out with Claude Code itself.
func (d *Driver) Logout(context.Context) error {
	return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "log out with the claude command")
}

// Run implements agent.Driver.
func (d *Driver) Run(ctx context.Context, request agent.RunRequest, sink agent.Sink) (byoav1.RunOutcome, error) {
	executable, err := d.program.Require(ctx)
	if err != nil {
		return 0, err
	}
	arguments := []string{
		"--print", "--verbose",
		"--input-format", "stream-json", "--output-format", "stream-json", "--include-partial-messages",
		// "stdio" sends the permission requests as control messages on stdout.
		"--permission-prompt-tool", "stdio",
		// Name the mode, so that a default in the settings of the user cannot
		// turn on automatic approval. Execution answers the requests of an
		// automatic run, and the deny rules of the user stay active.
		"--permission-mode", "default",
		// The protocol has no message for the questions of this tool.
		"--disallowedTools", "AskUserQuestion",
	}
	if request.Model != "" {
		arguments = append(arguments, "--model", request.Model)
	}
	if request.SessionID != "" {
		arguments = append(arguments, "--resume", request.SessionID)
	}
	version := d.program.Version(ctx, executable)
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	process, err := agent.StartProcess(agent.ProcessOptions{
		Agent: d.program.Agent, Executable: executable, Version: version,
		Arguments: arguments, Directory: request.Directory, Log: d.log,
	})
	if err != nil {
		return 0, agent.StartFailed(d.program)
	}
	defer process.Stop(agent.StopFinished)

	r := newRun(process, sink, request.SessionID != "")
	go r.read()
	// A large prompt blocks when Claude Code does not read it. That must not
	// delay a cancellation.
	go func() {
		err := r.write(map[string]any{
			"type": "control_request", "request_id": "initialize", "request": map[string]any{"subtype": "initialize"},
		})
		if err == nil {
			err = r.write(map[string]any{
				"type": "user", "session_id": "", "parent_tool_use_id": nil,
				"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": request.Prompt}}},
			})
		}
		if err != nil {
			// The process ended or does not read. The read loop then reports the
			// result, which can explain why the start failed.
			process.Stop(agent.StopStartFailed)
		}
	}()
	select {
	case result := <-r.finished:
		return result.outcome, result.err
	case <-ctx.Done():
	}
	// An agent that does not read its input must not delay the time limit.
	go func() {
		_ = r.write(map[string]any{
			"type": "control_request", "request_id": "interrupt", "request": map[string]any{"subtype": "interrupt"},
		})
	}()
	timer := time.NewTimer(d.cancelTimeout)
	defer timer.Stop()
	select {
	case <-r.finished:
	case <-timer.C:
		process.Kill(agent.StopCancelFailed)
	}
	return 0, ctx.Err()
}
