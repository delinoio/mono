// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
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

// InferenceRecorder persists hosted usage in the final settlement transaction.
type InferenceRecorder func(context.Context, pgx.Tx, string) error

// SetHostedInference routes Playground calls through the hosted key checks.
// Configure it before serving. The billing check runs outside the database
// transaction, once per new model call, and settlement records its usage.
func (m *Managed) SetHostedInference(infer http.HandlerFunc, allow func(context.Context, string) (bool, error), record InferenceRecorder) {
	m.g.playgroundInfer = infer
	m.g.allowInference = allow
	m.g.recordInference = record
}

// UseModelsDev selects the source of the daily models.dev download from the
// value of MODELS_DEV_URL. Without this call, only the embedded snapshot and
// the data that another replica stored are in use.
func (m *Managed) UseModelsDev(value string) error { return m.g.configureModelsDev(value) }

// UsePublicOrigin sets the origin that clients use to reach this gateway, for
// example https://gateway.example. Managed video responses build their links
// from it. Without this call, those links are relative paths.
func (m *Managed) UsePublicOrigin(value string) error { return m.g.configurePublicOrigin(value) }

func (m *Managed) Close()                                       { m.g.db.Close() }
func (m *Managed) Ping(ctx context.Context) error               { return m.g.db.Ping(ctx) }
func (m *Managed) RunWorkers(ctx context.Context)               { m.g.workers(ctx) }
func (m *Managed) Infer(w http.ResponseWriter, r *http.Request) { m.g.infer(w, r) }

func (m *Managed) InferMember(w http.ResponseWriter, r *http.Request, allowed func(identity.DirectoryMember) (bool, error)) {
	var member identity.DirectoryMember
	err := m.g.db.View(r.Context(), func(snapshot *state) error {
		access, err := snapshot.Keys.Authenticate(native.Token(r), r.Header.Get("X-Delino-Gateway-Run"), time.Now())
		if err != nil {
			return identity.ErrUnauthenticated
		}
		member, err = snapshot.Identity.KeyMember(access.Owner)
		return err
	})
	if errors.Is(err, identity.ErrUnauthenticated) || errors.Is(err, identity.ErrDenied) {
		native.Error(w, r, 401, "invalid_api_key", newID(), false)
		return
	}
	var ok bool
	if err == nil {
		ok, err = allowed(member)
	}
	if err != nil {
		native.Error(w, r, 503, "unavailable", newID(), true)
		return
	}
	if !ok {
		native.Error(w, r, 403, "permission_denied", newID(), false)
		return
	}
	m.g.infer(w, r)
}

// Serve runs handler on listener until ctx ends and then drains it as the
// standalone server does. Request contexts do not end with ctx. Requests in
// flight have window to finish, and inference that has not reached a provider
// answers 503. Serve returns nil when every request finishes within window.
// Otherwise it cancels the remaining requests, waits for them to record their
// outcome and returns the deadline error. Call it at most once, before Close.
func (m *Managed) Serve(ctx context.Context, listener net.Listener, handler http.Handler, window time.Duration) error {
	return m.g.serve(ctx, listener, handler, window)
}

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
	member         *identity.DirectoryMember
	approved       func(string) bool
}

func (m *Managed) ExecuteMember(ctx context.Context, member identity.DirectoryMember, token string, req *connect.Request[v1.ExecuteRequest]) (*connect.Response[v1.ExecuteResponse], error) {
	caller := &externalCaller{token: token, member: &member, approved: m.g.approved}
	if token == "" {
		caller.subject = member.Subject
	}
	return m.g.execute(ctx, req, caller)
}

func (m *Managed) ServiceMember(ctx context.Context, token string) (identity.DirectoryMember, error) {
	var member identity.DirectoryMember
	err := m.g.db.View(ctx, func(snapshot *state) error {
		var err error
		member, err = snapshot.Identity.ServiceMember(token, time.Now())
		return err
	})
	return member, err
}

func (m *Managed) DeliverActivations(ctx context.Context, deliver func(context.Context, string, string) bool) error {
	var pending map[string]string
	if err := m.g.db.View(ctx, func(snapshot *state) error {
		pending = maps.Clone(snapshot.PendingActivations)
		return nil
	}); err != nil {
		return err
	}
	for membership, organization := range pending {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !deliver(ctx, organization, membership) {
			delete(pending, membership)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	return m.g.db.Update(ctx, func(snapshot *state) error {
		for membership := range pending {
			delete(snapshot.PendingActivations, membership)
		}
		return nil
	})
}

// actor resolves the caller inside the management transaction.
func (c externalCaller) actor(s *state, action string, now time.Time) (string, error) {
	if c.member != nil {
		if c.token != "" {
			owner, err := s.Identity.ServiceMember(c.token, now)
			if err != nil || owner.Membership != c.member.Membership || owner.Organization != c.member.Organization || owner.Subject != c.member.Subject {
				return "", identity.ErrDenied
			}
		}
		actor, err := s.Identity.DirectoryActor(*c.member)
		if err != nil || c.token == "" {
			return actor, err
		}
	}
	if c.token != "" {
		return s.Identity.AuthenticateService(c.token, now)
	}
	return s.Identity.ExternalActor(c.subject, action == "identity.list", now)
}

// managedService keeps hosted service tokens narrower than the whole
// organization, which also covers teams that do not exist yet. Call it only
// after the caller was allowed to create the service, because the reason
// confirms that the scope exists. The transaction then discards the service.
func managedService(s *state, issued identity.IssuedService) error {
	if s.Identity.Teams[issued.Scope].ID == "" {
		return schema.New(errDenied, "/Scope", "This deployment accepts only a team or a workspace as the scope of a service account.", "Call identity.list to find the ID of a team or a workspace.")
	}
	return nil
}

func approvedProvider(p provider, approved func(string) bool) bool {
	return p.Mock || (!p.Local && p.RequiresKey && strings.HasPrefix(p.BaseURL, "https://") && approved(p.BaseURL))
}

func unapprovedProvider(path string) error {
	return schema.New(errDenied, path+"/BaseURL", "This deployment accepts a Mock provider, or a provider with RequiresKey set to true and an approved HTTPS base URL.", "")
}

// minManagedProbe keeps one workspace from filling the serial probe worker
// that all hosted workspaces share.
const minManagedProbe = time.Minute

// approvedSettings applies the provider.set approval to a complete document.
// The error locates the first problem in the document. A standalone
// installation has no approval policy.
func (g *gateway) approvedSettings(cfg settings) error {
	if g.approved == nil {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Providers)) {
		if !approvedProvider(cfg.Providers[name], g.approved) {
			return unapprovedProvider(schema.Path("Providers", name))
		}
	}
	if cfg.Health.ProbeInterval > 0 && cfg.Health.ProbeInterval < minManagedProbe {
		return schema.New(errDenied, "/Health/ProbeInterval", "This deployment accepts zero or at least 60000000000 nanoseconds (1 minute).", "")
	}
	return nil
}

// managedAction lists the actions that a managed installation supports for a
// signed-in person. permits also refuses some of them to a service account.
func managedAction(action string) bool {
	switch action {
	case "action.describe", "identity.list", "team.create", "workspace.create", "service.create", "service.revoke",
		"provider.set", "provider.list", "provider.delete", "credential.set", "credential.list", "credential.revoke",
		"account.connect", "pool.set", "pool.list", "pool.delete", "account.usage",
		"alias.set", "alias.list", "alias.delete", "policy.set", "policy.get", "config.get", "cache.invalidate",
		// These replace or propose a whole document. The transaction checks every
		// provider in it, including the document that a rollback restores.
		"config.preview", "config.apply", "config.history", "config.rollback", "config.import",
		"key.issue", "key.list", "key.rotate", "key.revoke", "key.derive", "key.update",
		"catalog.search", "model.list", "model.status", "model.set", "model.sync", "model.compare", "model.retirements", "model.review", "model.resolve",
		"usage.get", "usage.list", "usage.reconcile", "request.list", "request.get", "audit.list", "budget.alerts",
		"monitor.get", "monitor.configure", "status.get",
		"estimate", "simulate", "playground", "shadow.compare":
		return true
	}
	return false
}

func (c externalCaller) permits(action, ws string, raw json.RawMessage) bool {
	if (c.subject == "") == (c.token == "") || !managedAction(action) {
		return false
	}
	switch action {
	case "action.describe", "identity.list":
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
	case "credential.set", "account.connect":
		var input struct{ Ref string }
		return json.Unmarshal(raw, &input) == nil && input.Ref == ""
	case "monitor.configure":
		// The hosted service has no webhook registry and no public status page.
		var cfg monitor.Config
		return json.Unmarshal(raw, &cfg) == nil && len(cfg.Publish) == 0 && !slices.ContainsFunc(cfg.Rules, delivers)
	}
	return true
}

func delivers(r monitor.Rule) bool { return r.Destination != "" }

// denial explains a refusal of permits. It describes the deployment, the kind
// of the caller and the input, and never the state of the installation.
func (c externalCaller) denial(action, ws string, raw json.RawMessage) error {
	const describe = "Call action.describe and use an action with Available set to true."
	scope, _ := managementGrant(action)
	switch {
	case (c.subject == "") == (c.token == ""):
		return errDenied
	case commands[action] == 0:
		return unknownActionError(errDenied, action)
	case !managedAction(action):
		return schema.New(errDenied, "", "This action is not available on this deployment.", describe)
	case scope == personalAction:
		return identity.ErrPersonRequired
	case ws == "":
		return errNoWorkspace
	}
	if action == "monitor.configure" {
		// Do not ask for a correction of an entry that this deployment refuses.
		var cfg monitor.Config
		if json.Unmarshal(raw, &cfg) == nil {
			if i := slices.IndexFunc(cfg.Rules, delivers); i >= 0 {
				return schema.New(errDenied, schema.Path("Rules", i, "Destination"), "This deployment does not support webhooks.", "Omit Destination and MaxAttempts. Then monitor.get returns the alerts of the rule in Alerts.")
			}
			return schema.New(errDenied, "/Publish", "This deployment has no public status page.", "Omit Publish. Call status.get to see the status of the workspace.")
		}
	}
	if err := inputNotes.Check(raw, actionDocs[action].object(), errDenied); err != nil {
		return err
	}
	switch action {
	case "provider.set":
		return unapprovedProvider("")
	case "credential.set", "account.connect":
		return schema.New(errDenied, "/Ref", "This deployment does not support secret references.", "Send the provider key in Secret.")
	}
	return errDenied
}
