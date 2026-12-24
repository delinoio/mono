// SPDX-License-Identifier: Apache-2.0

// Package claudecode is the driver for Claude Code. It runs the installed
// `claude --print` with JSON messages on stdio, one process for each run. See
// https://code.claude.com/docs/en/headless. The driver is off by default; the
// reason is in docs/project-byoa.md.
package claudecode

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/internal/install"
	"github.com/delinoio/mono/oss/byoa/internal/process"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// minimumVersion is the version that the driver was tested with.
const minimumVersion = "2.1.352"

const (
	statusTimeout   = 20 * time.Second
	maxStatusOutput = 64 << 10
)

// Options configures the driver.
type Options struct {
	// Path is the program that the user selected. Empty searches for it.
	Path   string
	Logger *slog.Logger
}

// Driver implements agent.Driver.
type Driver struct {
	finder *install.Finder
	logger *slog.Logger

	mu        sync.Mutex
	closed    bool
	processes map[*process.Process]bool
}

// New returns the driver. It starts no process.
func New(options Options) *Driver {
	return &Driver{
		finder: &install.Finder{
			Command:        "claude",
			Selected:       options.Path,
			HomeDirs:       []string{".claude/local"},
			MinimumVersion: minimumVersion,
		},
		logger:    options.Logger.With("agent", agent.Name(byoav1.Agent_AGENT_CLAUDE_CODE)),
		processes: map[*process.Process]bool{},
	}
}

// Agent implements agent.Driver.
func (d *Driver) Agent() byoav1.Agent { return byoav1.Agent_AGENT_CLAUDE_CODE }

// environment returns the environment for claude. byoa can itself run in a
// Claude Code session, whose variables describe that session.
func environment(path string) []string {
	return slices.DeleteFunc(install.Env(path), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return name == "CLAUDECODE" || name == "CLAUDE_CODE_ENTRYPOINT"
	})
}

// Status implements agent.Driver.
func (d *Driver) Status(ctx context.Context) *byoav1.AgentStatus {
	status := d.finder.Status(ctx, d.Agent())
	status.Capabilities = []byoav1.AgentCapability{
		byoav1.AgentCapability_AGENT_CAPABILITY_PERMISSION_REQUESTS,
		byoav1.AgentCapability_AGENT_CAPABILITY_RESUME_SESSION,
	}
	if status.GetInstallState() != byoav1.InstallState_INSTALL_STATE_INSTALLED {
		return status
	}
	found, err := d.finder.Find(ctx)
	if err != nil {
		return status
	}
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	output, err := process.Output(ctx, process.Options{Path: found.Path, Args: []string{"auth", "status", "--json"}, Env: environment(found.Path)}, maxStatusOutput)
	// The command fails when no login exists, and it still prints the state.
	var failed *exec.ExitError
	if err != nil && !errors.As(err, &failed) {
		return status
	}
	var auth struct {
		LoggedIn         *bool  `json:"loggedIn"`
		AuthMethod       string `json:"authMethod"`
		APIProvider      string `json:"apiProvider"`
		Email            string `json:"email"`
		SubscriptionType string `json:"subscriptionType"`
	}
	if json.Unmarshal(output, &auth) != nil || auth.LoggedIn == nil {
		return status
	}
	if !*auth.LoggedIn {
		status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_OUT
		return status
	}
	status.LoginState = byoav1.LoginState_LOGIN_STATE_LOGGED_IN
	status.Account = &byoav1.Account{Kind: byoav1.AccountKind_ACCOUNT_KIND_OTHER, DisplayName: auth.Email, PlanName: auth.SubscriptionType}
	switch {
	case auth.SubscriptionType != "" || auth.AuthMethod == "claude.ai":
		status.Account.Kind = byoav1.AccountKind_ACCOUNT_KIND_SUBSCRIPTION
	case strings.Contains(strings.ToLower(auth.AuthMethod), "api_key"):
		status.Account.Kind = byoav1.AccountKind_ACCOUNT_KIND_API_KEY
	}
	return status
}

// Login implements agent.Driver. Anthropic does not permit other applications
// to offer the login.
func (d *Driver) Login(context.Context, byoav1.LoginMethod, func(*byoav1.LoginProgress)) error {
	return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "log in with the command claude auth login")
}

// Logout implements agent.Driver.
func (d *Driver) Logout(context.Context) error {
	return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "log out with the command claude auth logout")
}

// Close implements agent.Driver.
func (d *Driver) Close() {
	d.mu.Lock()
	d.closed = true
	var group sync.WaitGroup
	for p := range d.processes {
		group.Go(func() { p.Stop(process.StopShutdown) })
	}
	d.mu.Unlock()
	group.Wait()
}

func (d *Driver) start(options process.Options) (*process.Process, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_CANCELLED, "byoa is shutting down")
	}
	p, err := process.Start(options)
	if err != nil {
		return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_FAILED, "claude did not start")
	}
	d.processes[p] = true
	return p, nil
}

func (d *Driver) stop(p *process.Process, reason process.StopReason) {
	p.Stop(reason)
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.processes, p)
}
