// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"connectrpc.com/connect"
	v1 "github.com/delinoio/mono/oss/gateway/proto/v1"
	"github.com/delinoio/mono/oss/gateway/schema"
)

// Managed exposes inference and externally authenticated management without
// registering the standalone login, public status or installation endpoints.
type Managed struct {
	g        *gateway
	approved func(string) bool
}

// OpenManaged uses a separate state row from the standalone installation.
// The caller must keep the key and provider approval policy stable across replicas.
func OpenManaged(ctx context.Context, databaseURL string, key []byte, approved func(string) bool) (*Managed, error) {
	if approved == nil {
		return nil, errors.New("provider approval policy required")
	}
	g, err := openInstallation(ctx, databaseURL, "delino-gateway-managed", key)
	if err != nil {
		return nil, err
	}
	g.managed = true
	return &Managed{g, approved}, nil
}

func (m *Managed) Close()                                       { m.g.db.Close() }
func (m *Managed) Ping(ctx context.Context) error               { return m.g.db.Ping(ctx) }
func (m *Managed) RunWorkers(ctx context.Context)               { m.g.workers(ctx) }
func (m *Managed) Infer(w http.ResponseWriter, r *http.Request) { m.g.infer(w, r) }

// ExecuteAs accepts only the subject verified by the embedding server.
// Request headers never select a management identity.
func (m *Managed) ExecuteAs(ctx context.Context, subject string, req *connect.Request[v1.ExecuteRequest]) (*connect.Response[v1.ExecuteResponse], error) {
	return m.g.execute(ctx, req, &externalCaller{subject, m.approved})
}

type externalCaller struct {
	subject  string
	approved func(string) bool
}

func (c externalCaller) permits(action, ws string, raw json.RawMessage) bool {
	if c.subject == "" {
		return false
	}
	if !managedAction(action) {
		return false
	}
	switch action {
	case "action.describe", "identity.list", "team.create", "workspace.create":
		return true
	}
	// Require a workspace even for actions with an installation-wide variant.
	if scope, _ := managementGrant(action); scope != workspaceAction || ws == "" {
		return false
	}
	switch action {
	case "provider.set":
		var p provider
		return json.Unmarshal(raw, &p) == nil && (p.Mock || (!p.Local && p.RequiresKey && strings.HasPrefix(p.BaseURL, "https://") && c.approved(p.BaseURL)))
	case "credential.set":
		var input struct{ Ref string }
		return json.Unmarshal(raw, &input) == nil && input.Ref == ""
	}
	return true
}

// managedAction lists the actions that a managed installation supports.
func managedAction(action string) bool {
	switch action {
	case "action.describe", "identity.list", "team.create", "workspace.create",
		"provider.set", "credential.set",
		"provider.list", "provider.delete", "credential.list", "credential.revoke",
		"alias.set", "alias.list", "alias.delete", "policy.set", "policy.get", "config.get", "cache.invalidate",
		"key.issue", "key.list", "key.rotate", "key.revoke", "key.derive", "key.update",
		"catalog.search", "model.list", "model.status", "model.set", "model.sync", "model.compare", "model.retirements",
		"usage.get", "usage.list", "usage.reconcile", "request.list", "request.get", "audit.list", "budget.alerts",
		"estimate", "simulate", "playground", "shadow.compare":
		return true
	}
	return false
}

// managedDenial explains a refusal of permits. It describes the deployment and
// never the state of the workspace.
func managedDenial(action, ws string, raw json.RawMessage) error {
	const describe = "Call action.describe and use an action with Available set to true."
	switch {
	case commands[action] == 0:
		return unknownActionError(errDenied, action)
	case !managedAction(action):
		return schema.New(errDenied, "", "This action is not available on this deployment.", describe)
	case ws == "":
		return errNoWorkspace
	}
	if err := inputNotes.Check(raw, actionDocs[action].object(), errDenied); err != nil {
		return err
	}
	switch action {
	case "provider.set":
		return schema.New(errDenied, "/BaseURL", "This deployment accepts a Mock provider, or a provider with RequiresKey set to true and an approved HTTPS base URL.", "")
	case "credential.set":
		return schema.New(errDenied, "/Ref", "This deployment does not support secret references.", "Send the provider key in Secret.")
	}
	return errDenied
}
