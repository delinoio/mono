// SPDX-License-Identifier: Apache-2.0

package openproxy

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
	v1 "github.com/delinoio/openproxy/protos/openproxy/v1"
	"github.com/delinoio/openproxy/servers/openproxy/catalog"
	"github.com/delinoio/openproxy/servers/openproxy/config"
	"github.com/delinoio/openproxy/servers/openproxy/identity"
	"github.com/delinoio/openproxy/servers/openproxy/keys"
	"github.com/delinoio/openproxy/servers/openproxy/ledger"
	"github.com/delinoio/openproxy/servers/openproxy/metering"
	"github.com/delinoio/openproxy/servers/openproxy/resources"
	"github.com/delinoio/openproxy/servers/openproxy/secrets"
	"github.com/google/uuid"
)

type managementScope uint8

const (
	unknownAction managementScope = iota
	publicAction
	personalAction
	installationAction
	workspaceAction
)

// Keep the allowlist independent of the action's spelling. A new handler
// requires an explicit grant before any client can reach it.
func managementGrant(action string) (managementScope, identity.Permission) {
	switch action {
	case "login", "accept", "reset", "oidc.login":
		return publicAction, ""
	case "oidc.link", "identity.list", "organization.create", "team.create", "workspace.create", "invite", "recover", "role.bind", "role.remove", "team.transfer", "service.create", "service.revoke", "session.list", "session.revoke":
		// The identity package checks the actual organization or team in the input.
		return personalAction, ""
	case "hybrid.status", "hybrid.replay":
		return installationAction, ""
	case "provider.list", "credential.list", "alias.list", "policy.get", "config.get", "config.history", "request.get", "request.list", "key.list", "run.list", "run.get", "usage.get", "usage.list", "billing.get", "catalog.search", "model.list", "model.status", "model.compare", "model.retirements", "monitor.get", "status.get", "budget.alerts", "shadow.compare":
		return workspaceAction, identity.View
	case "playground", "simulate", "estimate", "run.start", "tool.record":
		return workspaceAction, identity.Use
	case "provider.set", "provider.delete", "credential.set", "credential.revoke", "config.apply", "config.rollback", "backup.create", "backup.restore", "model.sync":
		return workspaceAction, identity.ManageKeys
	case "key.issue", "key.update", "key.derive", "key.rotate", "key.schedule", "key.cancel", "key.revoke", "alias.set", "alias.delete", "policy.set", "config.preview", "config.import", "cache.invalidate", "billing.set", "model.set", "monitor.configure", "monitor.replay", "usage.reconcile", "video.cancel", "run.stop", "run.confirm", "audit.list":
		return workspaceAction, identity.Manage
	default:
		return unknownAction, ""
	}
}

func managementError(id string, err error) *connect.Error {
	code, name, retry := connect.CodeInvalidArgument, "invalid_input", false
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		code, name = connect.CodeUnauthenticated, "authentication_required"
	case errors.Is(err, errDenied), errors.Is(err, identity.ErrDenied), errors.Is(err, keys.ErrDenied):
		code, name = connect.CodePermissionDenied, "permission_denied"
	case errors.Is(err, identity.ErrConflict), errors.Is(err, keys.ErrConflict), errors.Is(err, metering.ErrConflict):
		code, name = connect.CodeAlreadyExists, "conflict"
	case errors.Is(err, config.ErrConfirmation):
		code, name = connect.CodeFailedPrecondition, "preview_required"
	case errors.Is(err, resources.ErrUnavailable):
		code, name = connect.CodeNotFound, "resource_unavailable"
	case errors.Is(err, catalog.ErrUnavailable):
		code, name, retry = connect.CodeUnavailable, "provider_unavailable", true
	case errors.Is(err, context.DeadlineExceeded):
		code, name = connect.CodeDeadlineExceeded, "deadline_exceeded"
	case errors.Is(err, context.Canceled):
		code, name = connect.CodeCanceled, "cancelled"
	case errors.Is(err, errManagementStore):
		// Commit status may be unknown. Do not advise automatic mutation replay.
		code, name = connect.CodeUnavailable, "state_unavailable"
	}
	rpc := connect.NewError(code, errors.New(name))
	rpc.Meta().Set("X-Request-ID", id)
	rpc.Meta().Set("Cache-Control", "no-store")
	detail, e := connect.NewErrorDetail(&v1.Failure{RequestId: id, Code: name, Retryable: retry})
	if e == nil {
		rpc.AddDetail(detail)
	}
	return rpc
}

var errManagementStore = errors.New("management state unavailable")

// Never copy untrusted action names, arbitrary identifiers, email addresses
// or credential material into the audit trail.
func managementTarget(raw json.RawMessage, fallback string) string {
	var in struct{ KeyID, RunID, ID, User, Scope, Team, Organization, Key string }
	if json.Unmarshal(raw, &in) == nil {
		for _, id := range []string{in.RunID, in.KeyID, in.ID, in.User, in.Scope, in.Team, in.Organization, in.Key} {
			if parsed, err := uuid.Parse(id); err == nil && parsed.Version() == 7 {
				return parsed.String()
			}
		}
	}
	return fallback
}

func managementActor(s *state, h http.Header, now time.Time) (string, error) {
	headers := h.Values("Authorization")
	if len(headers) != 1 {
		return "", identity.ErrUnauthenticated
	}
	scheme, token, ok := strings.Cut(headers[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
		return "", identity.ErrUnauthenticated
	}
	return s.Identity.Authenticate(token, now)
}

func (g *gateway) Execute(ctx context.Context, req *connect.Request[v1.ExecuteRequest]) (*connect.Response[v1.ExecuteResponse], error) {
	m := req.Msg
	action, ws := m.Action, m.Workspace
	scope, permission := managementGrant(action)
	if action == "audit.list" && ws == "" {
		scope = installationAction
	}
	entry := audit{ID: newID(), Action: action, Outcome: "success"}
	if scope == unknownAction {
		entry.Action = "unknown"
	}
	raw := json.RawMessage(m.InputJson)
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	var verified identity.Verified
	var verifyErr error
	if action == "oidc.login" || action == "oidc.link" {
		var input struct{ Token string }
		if verifyErr = decode(raw, &input); verifyErr == nil {
			verified, verifyErr = g.oidc.Verify(ctx, input.Token)
		}
	}
	var result []byte
	var rejected error
	external := action == "playground" || action == "model.sync"
	err := g.db.Update(ctx, func(s *state) error {
		now := time.Now().UTC()
		entry.At = now
		if scope == workspaceAction {
			// Retain a denied target only in the installation audit. Someone
			// with an unrelated workspace grant cannot see its actor.
			if id, e := uuid.Parse(ws); e == nil && id.Version() == 7 {
				entry.Target = id.String()
			}
		}
		if scope != publicAction {
			entry.Actor, rejected = managementActor(s, req.Header(), now)
			if rejected != nil {
				return rejected
			}
		}
		switch scope {
		case unknownAction:
			rejected = errInvalid
		case installationAction:
			if s.Identity.Owner != entry.Actor {
				rejected = errDenied
			}
		case workspaceAction:
			// Restoring or replacing an entire configuration affects both
			// provider credentials and workspace policy.
			replacesPolicy := action == "config.apply" || action == "config.rollback" || action == "backup.restore"
			if !s.Identity.Authorize(entry.Actor, ws, permission) || (replacesPolicy && !s.Identity.Authorize(entry.Actor, ws, identity.Manage)) {
				rejected = errDenied
			} else {
				entry.Workspace = ws
			}
		}
		if rejected != nil {
			return rejected
		}
		if verifyErr != nil {
			rejected = verifyErr
			return rejected
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil || obj == nil {
			rejected = errInvalid
			return rejected
		}
		entry.Target = managementTarget(raw, entry.Workspace)
		if external {
			// The durable intent precedes every external side effect, including
			// inference. A crash in this interval leaves the outcome pending.
			entry.Outcome = "pending"
		} else {
			value, e := g.dispatchManagement(s, entry.Actor, ws, action, raw, verified, now)
			if e != nil {
				rejected = e
				return e
			}
			if session, ok := value.(identity.Session); ok {
				entry.Actor = session.Actor
				entry.Target = session.ID
			}
			result, e = json.Marshal(value)
			if e != nil {
				return e
			}
			if entry.Target == entry.Workspace {
				entry.Target = managementTarget(result, entry.Target)
			}
		}
		s.Audit = append(s.Audit, entry)
		return nil
	})
	if err != nil && rejected == nil {
		return nil, managementError(entry.ID, errManagementStore)
	}
	if err == nil && external {
		value, e := g.operation(withOperationPeer(ctx, req.Peer().Addr), entry.Actor, ws, action, raw)
		rejected = e
		if e == nil {
			result, rejected = json.Marshal(value)
		}
	}
	if rejected != nil || external {
		// Failed domain mutations roll back before we write their audit outcome.
		// A caller disconnect must not prevent recording a completed operation.
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		pending := entry.Outcome == "pending"
		entry.Outcome = "success"
		if rejected != nil {
			entry.Outcome = managementError(entry.ID, rejected).Message()
		}
		if err := g.db.Update(finish, func(s *state) error {
			if pending {
				for i := len(s.Audit) - 1; i >= 0; i-- {
					if s.Audit[i].ID == entry.ID {
						s.Audit[i] = entry
						return nil
					}
				}
			}
			s.Audit = append(s.Audit, entry)
			return nil
		}); err != nil {
			return nil, managementError(entry.ID, errManagementStore)
		}
	}
	slog.InfoContext(ctx, "management action", "request_id", entry.ID, "action", entry.Action, "outcome", entry.Outcome)
	if rejected != nil {
		return nil, managementError(entry.ID, rejected)
	}
	response := connect.NewResponse(&v1.ExecuteResponse{RequestId: entry.ID, ResultJson: string(result)})
	response.Header().Set("X-Request-ID", entry.ID)
	response.Header().Set("Cache-Control", "no-store")
	return response, nil
}

func (g *gateway) dispatchManagement(s *state, actor, ws, action string, raw json.RawMessage, verified identity.Verified, now time.Time) (any, error) {
	switch action {
	case "oidc.login", "oidc.link":
		return s.Identity.OIDC(actor, verified, now)
	case "hybrid.status":
		return s.Hybrid.Status(now), nil
	case "hybrid.replay":
		var in struct{ ID string }
		if decode(raw, &in) != nil {
			return nil, errInvalid
		}
		return struct{}{}, s.Hybrid.Replay(in.ID)
	case "request.get":
		var in struct{ ID string }
		if decode(raw, &in) != nil {
			return nil, errInvalid
		}
		tr := s.Requests[in.ID]
		if tr == nil || tr.Workspace != ws {
			return nil, resources.ErrUnavailable
		}
		return tr, nil
	case "request.list":
		out := []*trace{}
		for _, tr := range s.Requests {
			if tr.Workspace == ws {
				out = append(out, tr)
			}
		}
		slices.SortFunc(out, func(a, b *trace) int { return b.At.Compare(a.At) })
		return out, nil
	case "audit.list":
		out := []audit{}
		for _, entry := range s.Audit {
			if ws == "" || entry.Workspace == ws {
				out = append(out, entry)
			}
		}
		return out, nil
	case "shadow.compare":
		return s.compareShadow(ws, raw)
	case "budget.alerts":
		alerts := slices.Clone(s.Ledger.Alerts)
		return slices.DeleteFunc(alerts, func(a ledger.Alert) bool { return a.Workspace != ws }), nil
	case "video.cancel":
		var in struct{ ID, Key, RunID string }
		if decode(raw, &in) != nil {
			return nil, errInvalid
		}
		a, err := s.Keys.Inspect(ws, in.Key, in.RunID, now)
		if err != nil || !s.Identity.Authorize(a.Owner, ws, identity.Use) {
			return nil, errDenied
		}
		return s.Resources.CancelVideo(resources.Grant{Workspace: ws, Key: in.Key}, in.ID, now)
	case "monitor.get", "status.get", "monitor.configure", "monitor.replay":
		return s.Monitor.Execute(ws, action, raw, now)
	case "catalog.search", "model.list", "model.status", "model.set", "model.compare", "model.retirements":
		result, err := s.Catalog.Execute(ws, action, raw, now)
		if err == nil && action == "model.set" {
			s.Privacy.Invalidate(ws)
		}
		return result, err
	case "usage.get", "usage.list", "billing.get", "billing.set":
		return s.Usage.Execute(ws, action, raw, now)
	case "usage.reconcile":
		return g.reconcile(s, ws, raw, now)
	case "estimate", "simulate":
		return g.simulate(s, ws, action, raw, now)
	case "provider.set", "provider.delete", "alias.set", "alias.delete", "policy.set", "config.apply", "config.rollback", "backup.restore":
		if g.cloud != nil {
			return nil, errDenied
		}
		fallthrough
	case "credential.set", "credential.revoke", "provider.list", "credential.list", "alias.list", "policy.get", "config.get", "config.preview", "config.import", "config.history", "backup.create", "cache.invalidate":
		return g.configure(s, actor, ws, action, raw, now)
	case "key.issue", "key.list", "key.rotate", "key.update", "key.schedule", "key.derive", "key.cancel", "key.revoke", "run.list", "run.start", "run.stop", "run.get", "run.confirm", "tool.record":
		return g.manageKeys(s, actor, ws, action, raw, now)
	default:
		return s.Identity.Execute(actor, action, raw, now)
	}
}

func (g *gateway) manageKeys(s *state, actor, ws, action string, raw json.RawMessage, now time.Time) (any, error) {
	var in struct{ Owner, Destination, KeyID, RunID string }
	if json.Unmarshal(raw, &in) != nil {
		return nil, errInvalid
	}
	switch action {
	case "key.issue", "key.rotate", "key.derive", "key.schedule":
		// A service granted administration alone must not mint itself a bearer
		// token under a more privileged owner.
		if !s.Identity.Authorize(actor, ws, identity.Use) {
			return nil, errDenied
		}
	}
	switch action {
	case "key.issue":
		if in.Owner == "" {
			in.Owner = actor
		}
		if !s.Identity.Authorize(in.Owner, ws, identity.Use) {
			return nil, errDenied
		}
	case "key.schedule":
		if secrets.ValidateDelivery(ws, in.Destination) != nil {
			return nil, errInvalid
		}
	case "run.start", "tool.record":
		if action == "tool.record" {
			r := s.Keys.Runs[in.RunID]
			if r == nil || r.Workspace != ws {
				return nil, errDenied
			}
			in.KeyID = r.KeyID
		}
		k := s.Keys.Keys[in.KeyID]
		if k == nil || k.Workspace != ws || (k.Owner != actor && !s.Identity.Authorize(actor, ws, identity.Manage)) {
			return nil, errDenied
		}
	}
	result, err := s.Keys.Execute(actor, ws, action, raw, now)
	if err != nil {
		return nil, err
	}
	stop, ok := result.(keys.Stop)
	if !ok {
		return result, nil
	}
	// Losing a webhook destination must not restore a stopped run's access.
	var failed []string
	for i, id := range stop.RunIDs {
		if endpoint := stop.Runtimes[i]; endpoint != "" && s.Monitor.Stop(ws, endpoint, id, g.stopAttempts, now) != nil {
			failed = append(failed, id)
		}
	}
	for _, tr := range s.Requests {
		if tr.Workspace == ws && tr.Status == "queued" && slices.Contains(stop.RunIDs, tr.Run) {
			s.Ledger.Cancel(tr.ID)
			tr.Status = "cancelled"
			if err := s.Privacy.Recover(ws, tr.ID, true, g.idempotencyTTL, now); err != nil {
				return nil, err
			}
		}
	}
	return struct {
		keys.Stop
		NotificationFailures []string
	}{stop, failed}, nil
}
