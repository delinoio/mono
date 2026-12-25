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
)

// Managed exposes inference and externally authenticated management without
// registering the standalone login, public status or installation endpoints.
type Managed struct {
	g        *gateway
	approved func(string) bool
}

// OpenManaged uses a separate state row from the standalone installation.
// approved receives the complete base URL of a provider, including its path.
// The caller must keep the key and provider approval policy stable across replicas.
func OpenManaged(ctx context.Context, databaseURL string, key []byte, approved func(string) bool) (*Managed, error) {
	if approved == nil {
		return nil, errors.New("provider approval policy required")
	}
	g, err := openInstallation(ctx, databaseURL, "delino-gateway-managed", key)
	if err != nil {
		return nil, err
	}
	return &Managed{g, approved}, nil
}

// UseModelsDev selects the source of the daily models.dev download from the
// value of MODELS_DEV_URL. Without this call, only the embedded snapshot and
// the data that another replica stored are in use.
func (m *Managed) UseModelsDev(value string) error { return m.g.configureModelsDev(value) }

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
	switch action {
	case "identity.list", "team.create", "workspace.create":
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
	case "provider.list", "provider.delete", "credential.list", "credential.revoke",
		"alias.set", "alias.list", "alias.delete", "policy.set", "policy.get", "config.get", "cache.invalidate",
		"key.issue", "key.list", "key.rotate", "key.revoke", "key.derive", "key.update",
		"catalog.search", "model.list", "model.status", "model.set", "model.sync", "model.compare", "model.retirements", "model.review", "model.resolve",
		"usage.get", "usage.list", "usage.reconcile", "request.list", "request.get", "audit.list", "budget.alerts",
		"estimate", "simulate", "playground", "shadow.compare":
		return true
	}
	return false
}
