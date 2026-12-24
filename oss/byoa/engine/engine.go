// SPDX-License-Identifier: Apache-2.0

// Package engine applies the policy of the host application and runs the
// requests of a client with the agent drivers. It does not know the framing of
// the protocol, so a Go program can also use it directly.
package engine

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/delinoio/mono/oss/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// Policy is what the host application permits. No request can change it.
type Policy struct {
	// AllowedDirectories are the roots of the directory trees where a run can
	// start.
	AllowedDirectories []string
	// AllowAutoApprove permits PERMISSION_MODE_AUTO_APPROVE.
	AllowAutoApprove bool
}

// Engine runs requests. Its methods are safe for concurrent use.
type Engine struct {
	policy  Policy
	drivers []agent.Driver
	logger  *slog.Logger

	mu       sync.Mutex
	logins   map[byoav1.Agent]bool
	sessions map[sessionKey]bool
	runs     map[string]*run
}

type sessionKey struct {
	agent byoav1.Agent
	id    string
}

// New returns an engine for the enabled drivers. It resolves the allowed
// directories, which must exist.
func New(policy Policy, drivers []agent.Driver, logger *slog.Logger) (*Engine, error) {
	resolved := make([]string, 0, len(policy.AllowedDirectories))
	for _, dir := range policy.AllowedDirectories {
		path, err := resolveDirectory(dir)
		if err != nil {
			return nil, err
		}
		resolved = append(resolved, path)
	}
	policy.AllowedDirectories = resolved
	return &Engine{
		policy:   policy,
		drivers:  drivers,
		logger:   logger,
		logins:   map[byoav1.Agent]bool{},
		sessions: map[sessionKey]bool{},
		runs:     map[string]*run{},
	}, nil
}

// Close stops the agent processes.
func (e *Engine) Close() {
	var group sync.WaitGroup
	for _, driver := range e.drivers {
		group.Go(driver.Close)
	}
	group.Wait()
}

// ListAgents reads the status of each enabled agent.
func (e *Engine) ListAgents(ctx context.Context) (*byoav1.ListAgentsResponse, error) {
	statuses := make([]*byoav1.AgentStatus, len(e.drivers))
	var group sync.WaitGroup
	for i, driver := range e.drivers {
		group.Go(func() { statuses[i] = driver.Status(ctx) })
	}
	group.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &byoav1.ListAgentsResponse{Agents: statuses}, nil
}

func (e *Engine) driver(id byoav1.Agent) (agent.Driver, error) {
	if id == byoav1.Agent_AGENT_UNSPECIFIED {
		return nil, invalid("the request has no known agent")
	}
	for _, driver := range e.drivers {
		if driver.Agent() == id {
			return driver, nil
		}
	}
	return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_UNSUPPORTED_FEATURE, "the agent %s is not enabled", agent.Name(id))
}

// Login runs one login.
func (e *Engine) Login(ctx context.Context, request *byoav1.LoginRequest, progress func(*byoav1.LoginProgress)) (*byoav1.LoginResponse, error) {
	driver, err := e.driver(request.GetAgent())
	if err != nil {
		return nil, err
	}
	if request.GetMethod() == byoav1.LoginMethod_LOGIN_METHOD_UNSPECIFIED {
		return nil, invalid("the request has no known login method")
	}
	e.mu.Lock()
	if e.logins[request.GetAgent()] {
		e.mu.Unlock()
		return nil, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_LOGIN_IN_PROGRESS, "a login of this agent is in progress")
	}
	e.logins[request.GetAgent()] = true
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.logins, request.GetAgent())
		e.mu.Unlock()
	}()
	if err := driver.Login(ctx, request.GetMethod(), progress); err != nil {
		return nil, orCancelled(ctx, err)
	}
	return &byoav1.LoginResponse{Status: driver.Status(ctx)}, nil
}

// Logout removes the login of an agent.
func (e *Engine) Logout(ctx context.Context, request *byoav1.LogoutRequest) (*byoav1.LogoutResponse, error) {
	driver, err := e.driver(request.GetAgent())
	if err != nil {
		return nil, err
	}
	if err := driver.Logout(ctx); err != nil {
		return nil, orCancelled(ctx, err)
	}
	return &byoav1.LogoutResponse{Status: driver.Status(ctx)}, nil
}

// orCancelled hides the error that a driver returns because of the
// cancellation.
func orCancelled(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

func (e *Engine) checkDirectory(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", invalid("working_directory is not an absolute path")
	}
	resolved, err := resolveDirectory(path)
	if err != nil {
		return "", invalid("working_directory is not an existing directory")
	}
	for _, root := range e.policy.AllowedDirectories {
		if contains(root, resolved) {
			return resolved, nil
		}
	}
	return "", agent.Errorf(byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED, "the host application did not allow the working directory")
}

func resolveDirectory(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
	}
	return resolved, nil
}

func contains(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) && !filepath.IsAbs(relative)
}

func invalid(message string) error {
	return agent.Errorf(byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST, "%s", message)
}
