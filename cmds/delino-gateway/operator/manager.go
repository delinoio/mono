// SPDX-License-Identifier: Apache-2.0

package operator

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/delinoio/mono/cmds/delino-gateway/internal/connect"
	"github.com/delinoio/mono/cmds/delino-gateway/internal/login"
)

// manager runs management actions for a command that needs several of them. It
// resolves the login again for each call, because a Cloud token can expire
// while a person fills in a form. The first call fixes the server and the
// workspace, so a login that somebody saves meanwhile cannot redirect it.
type manager struct {
	mu                 sync.Mutex
	request            login.Request
	resolved           bool
	login              login.Resolver
	refreshInterrupted *login.RefreshInterrupted
}

func (o options) manager(cloud bool) *manager {
	request := o.flags
	if cloud {
		request.Kind = login.Cloud
	}
	return &manager{request: request}
}

// connection returns the current login with a workspace.
func (m *manager) connection(ctx context.Context) (login.Connection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, err := m.resolveLoginLocked(ctx, m.request)
	if err != nil {
		return c, err
	}
	if c.Token == "" {
		if m.request.Kind == login.Cloud {
			return c, errors.New("not signed in to Gateway Cloud. Run cloud login --save or set DELINO_GATEWAY_CLOUD_TOKEN")
		}
		return c, errors.New("not signed in to " + c.URL + ". Run login EMAIL --save or set DELINO_GATEWAY_TOKEN")
	}
	if c.Workspace == "" {
		if c.Workspace, err = onlyWorkspace(ctx, c); err != nil {
			return c, err
		}
	}
	if !m.resolved {
		m.request.URL, m.request.Workspace, m.resolved = c.URL, c.Workspace, true
	}
	return c, nil
}

func (m *manager) resolveLogin(ctx context.Context, request login.Request) (login.Connection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.resolveLoginLocked(ctx, request)
}

func (m *manager) resolveLoginLocked(ctx context.Context, request login.Request) (login.Connection, error) {
	// A tool already in the queue must not refresh again while MCP shuts down.
	if m.refreshInterrupted != nil {
		return login.Connection{}, m.refreshInterrupted
	}
	c, err := m.login.Resolve(ctx, request)
	if err != nil {
		errors.As(err, &m.refreshInterrupted)
	}
	return c, err
}

func (m *manager) interruptedRefresh() *login.RefreshInterrupted {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.refreshInterrupted
}

// onlyWorkspace selects the workspace of a caller who has exactly one.
func onlyWorkspace(ctx context.Context, c login.Connection) (string, error) {
	_, raw, err := options{url: c.URL, flags: login.Request{Kind: c.Kind}}.call(ctx, "identity.list", []byte("{}"), c.Token)
	if err != nil {
		return "", err
	}
	var directory struct{ Workspaces []struct{ ID string } }
	if json.Unmarshal(raw, &directory) != nil {
		return "", errors.New("the gateway returned an unexpected result for identity.list")
	}
	if len(directory.Workspaces) != 1 {
		return "", errors.New("select the workspace with --workspace")
	}
	return directory.Workspaces[0].ID, nil
}

// Call implements connect.Caller.
func (m *manager) Call(ctx context.Context, action string, input, result any) error {
	c, err := m.connection(ctx)
	if err != nil {
		return err
	}
	data, err := json.Marshal(input)
	if err != nil {
		return errors.New("could not encode the input of " + action)
	}
	_, raw, err := options{url: c.URL, workspace: c.Workspace, flags: login.Request{Kind: c.Kind}}.call(ctx, action, data, c.Token)
	var refused *rpcFailure
	if errors.As(err, &refused) {
		message := refused.message
		p := &connect.Problem{Code: refused.code, Message: message, Field: refused.field, Hint: refused.hint, RequestID: refused.requestID}
		switch {
		case message != "":
		case p.Refused():
			p.Message = "The gateway refused " + action + " (" + refused.code + "): " + refused.reason + "."
		default:
			// The gateway can have run the action before the answer failed.
			p.Message = "The gateway did not confirm " + action + " (" + refused.code + "). A change may have gone through, so check the current state before you repeat it."
		}
		return p
	}
	if err != nil {
		return err
	}
	if result != nil && json.Unmarshal(raw, result) != nil {
		return errors.New("the gateway returned an unexpected result for " + action)
	}
	return nil
}
