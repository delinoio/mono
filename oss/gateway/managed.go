// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss/gateway/identity"
	"github.com/delinoio/mono/oss/gateway/monitor"
	v1 "github.com/delinoio/mono/oss/gateway/proto/v1"
)

// Managed exposes inference and externally authenticated management without
// registering the standalone login, public status or installation endpoints.
type Managed struct{ g *gateway }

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
	g.approved = approved
	return &Managed{g}, nil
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
	return m.g.execute(ctx, req, &externalCaller{subject: subject, approved: m.g.approved})
}

// ExecuteService accepts only a service token that this installation issued.
// The embedding server must not expose any other interface to such a token.
func (m *Managed) ExecuteService(ctx context.Context, token string, req *connect.Request[v1.ExecuteRequest]) (*connect.Response[v1.ExecuteResponse], error) {
	// Reject an unknown token before the audited transaction. An anonymous
	// caller must not add audit entries to the state that all users share.
	err := m.g.db.View(ctx, func(s *state) error {
		_, err := s.Identity.AuthenticateService(token, time.Now())
		return err
	})
	if err != nil {
		id := newID()
		if !errors.Is(err, identity.ErrUnauthenticated) {
			err = errManagementStore
		}
		slog.WarnContext(ctx, "service authentication failed", "request_id", id, "outcome", managementError(id, err).Message())
		return nil, managementError(id, err)
	}
	return m.g.execute(ctx, req, &externalCaller{token: token, approved: m.g.approved})
}

// externalCaller is either a subject that the embedding server verified or the
// bearer of a service token. Both get the same provider, credential and alert
// restrictions. Only a subject can provision or manage identities.
type externalCaller struct {
	subject, token string
	approved       func(string) bool
}

// actor resolves the caller inside the management transaction.
func (c externalCaller) actor(s *state, action string, raw json.RawMessage, now time.Time) (string, error) {
	if c.token != "" {
		return s.Identity.AuthenticateService(c.token, now)
	}
	if action == "service.create" {
		// Keep hosted tokens narrower than the whole organization, which also
		// covers teams that do not exist yet.
		var in struct{ Scope string }
		if json.Unmarshal(raw, &in) != nil || s.Identity.Teams[in.Scope].ID == "" && s.Identity.Workspaces[in.Scope].ID == "" {
			return "", identity.ErrDenied
		}
	}
	return s.Identity.ExternalActor(c.subject, action == "identity.list", now)
}

func approvedProvider(p provider, approved func(string) bool) bool {
	return p.Mock || (!p.Local && p.RequiresKey && strings.HasPrefix(p.BaseURL, "https://") && approved(p.BaseURL))
}

// minManagedProbe keeps one workspace from filling the serial probe worker
// that all hosted workspaces share.
const minManagedProbe = time.Minute

// approvedSettings applies the provider.set approval to a complete document.
// A standalone installation has no approval policy.
func (g *gateway) approvedSettings(cfg settings) bool {
	if g.approved == nil {
		return true
	}
	for _, p := range cfg.Providers {
		if !approvedProvider(p, g.approved) {
			return false
		}
	}
	return cfg.Health.ProbeInterval <= 0 || cfg.Health.ProbeInterval >= minManagedProbe
}

func (c externalCaller) permits(action, ws string, raw json.RawMessage) bool {
	if (c.subject == "") == (c.token == "") {
		return false
	}
	switch action {
	case "identity.list":
		return true
	case "team.create", "workspace.create", "service.create", "service.revoke":
		return c.token == ""
	}
	// Require a workspace even for actions with an installation-wide variant.
	if scope, _ := managementGrant(action); scope != workspaceAction || ws == "" {
		return false
	}
	switch action {
	case "provider.set":
		var p provider
		return json.Unmarshal(raw, &p) == nil && approvedProvider(p, c.approved)
	case "credential.set":
		var input struct{ Ref string }
		return json.Unmarshal(raw, &input) == nil && input.Ref == ""
	case "monitor.configure":
		// The hosted service has no webhook registry and no public status page.
		var cfg monitor.Config
		return json.Unmarshal(raw, &cfg) == nil && len(cfg.Publish) == 0 &&
			!slices.ContainsFunc(cfg.Rules, func(r monitor.Rule) bool { return r.Destination != "" })
	case "provider.list", "provider.delete", "credential.list", "credential.revoke",
		"alias.set", "alias.list", "alias.delete", "policy.set", "policy.get", "config.get", "cache.invalidate",
		// These replace or propose a whole document. The transaction checks every
		// provider in it, including the document that a rollback restores.
		"config.preview", "config.apply", "config.history", "config.rollback", "config.import",
		"key.issue", "key.list", "key.rotate", "key.revoke", "key.derive", "key.update",
		"catalog.search", "model.list", "model.status", "model.set", "model.sync", "model.compare", "model.retirements", "model.review", "model.resolve",
		"usage.get", "usage.list", "usage.reconcile", "request.list", "request.get", "audit.list", "budget.alerts",
		"monitor.get", "status.get",
		"estimate", "simulate", "playground", "shadow.compare":
		return true
	}
	return false
}
