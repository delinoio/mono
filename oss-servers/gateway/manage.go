// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/config"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/metering"
	"github.com/delinoio/mono/oss-servers/gateway/resources"
	"github.com/delinoio/mono/oss-servers/gateway/schema"
	"github.com/delinoio/mono/oss-servers/gateway/secrets"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

type managementScope uint8

const (
	unknownAction managementScope = iota
	publicAction
	personalAction
	installationAction
	workspaceAction
)

// Unannotated and unknown actions fail closed. The same descriptor supplies
// both the CLI command names and the grants for typed Protobuf clients.
var commands = func() map[string]v1.Grant {
	table := map[string]v1.Grant{}
	for _, spec := range actionSpecs {
		if _, ok := table[spec.Name]; ok || spec.Name == "" {
			panic("duplicate or empty action name")
		}
		table[spec.Name] = spec.Grant
	}
	return table
}()

var actionSpecs = func() map[v1.ManagementAction]*v1.ActionSpec {
	values := v1.ManagementAction(0).Descriptor().Values()
	specs := make(map[v1.ManagementAction]*v1.ActionSpec)
	for i := 0; i < values.Len(); i++ {
		v := values.Get(i)
		if spec, ok := proto.GetExtension(v.Options(), v1.E_ActionSpec).(*v1.ActionSpec); ok && spec != nil {
			specs[v1.ManagementAction(v.Number())] = spec
		}
	}
	return specs
}()

func managementGrant(action string) (managementScope, identity.Permission) {
	switch commands[action] {
	case v1.Grant_GRANT_PUBLIC:
		return publicAction, ""
	case v1.Grant_GRANT_PERSONAL:
		return personalAction, ""
	case v1.Grant_GRANT_INSTALLATION:
		return installationAction, ""
	case v1.Grant_GRANT_VIEW:
		return workspaceAction, identity.View
	case v1.Grant_GRANT_USE:
		return workspaceAction, identity.Use
	case v1.Grant_GRANT_MANAGE_KEYS:
		return workspaceAction, identity.ManageKeys
	case v1.Grant_GRANT_MANAGE:
		return workspaceAction, identity.Manage
	default:
		return unknownAction, ""
	}
}

func failureCode(err error) (code connect.Code, name string, retry bool) {
	code, name = connect.CodeInvalidArgument, "invalid_input"
	switch {
	case errors.Is(err, identity.ErrUnauthenticated):
		code, name = connect.CodeUnauthenticated, "authentication_required"
	case errors.Is(err, errDenied), errors.Is(err, identity.ErrDenied), errors.Is(err, keys.ErrDenied):
		code, name = connect.CodePermissionDenied, "permission_denied"
	case errors.Is(err, errProviderExists), errors.Is(err, identity.ErrConflict), errors.Is(err, keys.ErrConflict), errors.Is(err, metering.ErrConflict), errors.Is(err, catalog.ErrReviewChanged):
		code, name = connect.CodeAlreadyExists, "conflict"
	case errors.Is(err, errPasswordRateLimited):
		code, name, retry = connect.CodeResourceExhausted, "rate_limited", true
	case errors.Is(err, errRequestTooLarge):
		code, name = connect.CodeResourceExhausted, "request_too_large"
	case errors.Is(err, errArchiveTooLarge):
		code, name = connect.CodeResourceExhausted, "archive_too_large"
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
	return code, name, retry
}

func managementError(id string, err error) *connect.Error {
	code, name, retry := failureCode(err)
	rpc := connect.NewError(code, errors.New(name))
	rpc.Meta().Set("X-Request-ID", id)
	rpc.Meta().Set("Cache-Control", "no-store")
	failure := &v1.Failure{RequestId: id, Code: name, Retryable: retry}
	var problem *schema.Error
	if errors.As(err, &problem) {
		failure.Message, failure.Field, failure.Hint = problem.Message, problem.Field, problem.Hint
	}
	detail, e := connect.NewErrorDetail(failure)
	if e == nil {
		rpc.AddDetail(detail)
	}
	return rpc
}

var (
	errManagementStore     = errors.New("management state unavailable")
	errPasswordRateLimited = errors.New("too many password attempts")
)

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

const consoleHeader = "X-Delino-Gateway-Console"

// Only the embedded console opts into cookie authentication. Require the
// browser's fetch metadata as well as the tab's explicit session selector.
func consoleRequest(h http.Header) bool {
	return len(h.Values(consoleHeader)) == 1 && h.Get("Sec-Fetch-Site") == "same-origin" && len(h.Values("Authorization")) == 0
}

func consoleCookie(h http.Header, session identity.Session) *http.Cookie {
	// Use the browser origin so TLS termination at a proxy keeps Secure.
	secure := true
	if origin, err := url.Parse(h.Get("Origin")); err == nil && origin.Scheme == "http" {
		switch origin.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			secure = false
		}
	}
	return &http.Cookie{
		Name: "delino_gateway_" + session.ID, Value: session.Token,
		Path: gatewayv1connect.ManagementServiceExecuteProcedure, Expires: session.Expires,
		Secure: secure, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	}
}

func managementActor(s *state, h http.Header, now time.Time) (string, error) {
	if id := h.Get(consoleHeader); id != "" {
		if !consoleRequest(h) {
			return "", identity.ErrUnauthenticated
		}
		cookies := (&http.Request{Header: h}).CookiesNamed("delino_gateway_" + id)
		if len(cookies) != 1 {
			return "", identity.ErrUnauthenticated
		}
		return s.Identity.AuthenticateSession(id, cookies[0].Value, now)
	}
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

// managementCaller authenticates the caller of an action that is not public.
func managementCaller(s *state, caller *externalCaller, h http.Header, action string, now time.Time) (string, error) {
	if caller != nil {
		return caller.actor(s, action, now)
	}
	return managementActor(s, h, now)
}

// authorizeManagement checks the grant of an actor for an action. Its error is
// the refusal of the call.
func authorizeManagement(s *state, actor, ws, action string) error {
	scope, permission := managementScopeOf(action, ws)
	switch scope {
	case unknownAction:
		return unknownActionError(errInvalid, action)
	case installationAction:
		if s.Identity.Owner != actor {
			return errDenied
		}
	case workspaceAction:
		// Restoring or replacing an entire configuration affects both
		// provider credentials and workspace policy.
		replacesPolicy := action == "config.apply" || action == "config.rollback" || action == "backup.restore"
		if ws == "" {
			return errNoWorkspace
		}
		if !s.Identity.Authorize(actor, ws, permission) || (replacesPolicy && !s.Identity.Authorize(actor, ws, identity.Manage)) {
			return errDenied
		}
		if action == "backup.create" && !s.Identity.Authorize(actor, ws, identity.View) {
			return errDenied
		}
	}
	return nil
}

// managementScopeOf is managementGrant for one request: audit.list without a
// workspace reads the whole installation.
func managementScopeOf(action, ws string) (managementScope, identity.Permission) {
	scope, permission := managementGrant(action)
	if action == "audit.list" && ws == "" {
		scope = installationAction
	}
	return scope, permission
}

func (g *gateway) Execute(ctx context.Context, req *connect.Request[v1.ExecuteRequest]) (*connect.Response[v1.ExecuteResponse], error) {
	return g.execute(ctx, req, nil)
}

func (g *gateway) execute(ctx context.Context, req *connect.Request[v1.ExecuteRequest], caller *externalCaller) (*connect.Response[v1.ExecuteResponse], error) {
	m := req.Msg
	action, ws := m.Action, m.Workspace
	if m.Operation != 0 {
		if spec := actionSpecs[m.Operation]; spec != nil && action == "" {
			action = spec.Name
		} else {
			action = ""
		}
	}
	scope, _ := managementScopeOf(action, ws)
	entry := audit{ID: newID(), Action: action, Outcome: "success"}
	if scope == unknownAction {
		entry.Action = "unknown"
	}
	// Refuse an oversized message like Connect does, before any state change or
	// audit entry.
	if err := checkMessageSize(ctx, action); err != nil {
		slog.WarnContext(ctx, "management request refused", "request_id", entry.ID, "action", entry.Action, "outcome", managementError(entry.ID, err).Message())
		return nil, managementError(entry.ID, err)
	}
	raw := json.RawMessage(m.InputJson)
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	if caller != nil && !caller.permits(action, ws, raw) {
		return nil, managementError(entry.ID, caller.denial(action, ws, raw))
	}
	var prepared preparation
	var verifyErr, derivationErr error
	failedPasswordAttempt := true
	switch action {
	case "oidc.login", "oidc.link":
		var input tokenInput
		if verifyErr = decode(raw, &input); verifyErr == nil {
			prepared.verified, verifyErr = g.oidc.Verify(ctx, input.Token)
		}
		verifyErr = explain(action, raw, verifyErr)
	case "login", "accept", "reset":
		ip := passwordClientAddress(req.Peer().Addr, req.Header(), g.trustedProxy)
		keys := g.passwordAttempts.keys(action, raw, ip)
		finish, retry, report := g.passwordAttempts.reserve(keys)
		if finish == nil {
			rpc := managementError(entry.ID, errPasswordRateLimited)
			seconds := (retry + time.Second - 1) / time.Second
			rpc.Meta().Set("Retry-After", strconv.FormatInt(int64(seconds), 10))
			if report {
				slog.WarnContext(ctx, "password attempts rate limited", "request_id", entry.ID, "action", action, "retry_after_seconds", int64(seconds))
			}
			return nil, rpc
		}
		defer func() { finish(failedPasswordAttempt) }()
		prepared.password, derivationErr = g.preparePassword(ctx, action, raw)
	case "backup.create", "backup.restore":
		prepared.archive, derivationErr = g.prepareArchive(ctx, caller, req.Header(), ws, action, raw)
	}
	if derivationErr != nil {
		// Preparation failed before running a derivation.
		failedPasswordAttempt = false
		rpc := managementError(entry.ID, derivationErr)
		slog.WarnContext(ctx, "management key derivation did not run", "request_id", entry.ID, "action", entry.Action, "outcome", rpc.Message())
		return nil, rpc
	}
	var cookie *http.Cookie
	var result []byte
	var rejected error
	createdSession := false
	// recorded marks a refusal whose audit entry the action transaction stores.
	recorded := false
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
			entry.Actor, rejected = managementCaller(s, caller, req.Header(), action, now)
			if rejected != nil {
				return rejected
			}
		}
		rejected = authorizeManagement(s, entry.Actor, ws, action)
		if rejected == nil && scope == workspaceAction {
			entry.Workspace = ws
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
			rejected = invalid("", "The input must be one JSON object.", describeHint(action))
			return rejected
		}
		entry.Target = managementTarget(raw, entry.Workspace)
		if external {
			// The durable intent precedes every external side effect, including
			// inference. A crash in this interval leaves the outcome pending.
			entry.Outcome = "pending"
		} else {
			value, e := g.dispatchManagement(s, entry.Actor, ws, action, raw, prepared, now)
			if e != nil {
				rejected = explain(action, raw, e)
				// Only a large state has an archive above the limit. A second
				// transaction for this entry can then exceed its time limit and
				// hide the reason. backup.create changes nothing, so commit the
				// entry with this transaction.
				if errors.Is(rejected, errArchiveTooLarge) {
					entry.Outcome, entry.Rejected = managementError(entry.ID, rejected).Message(), true
					s.recordAudit(entry, g.auditBound())
					recorded = true
					return nil
				}
				return rejected
			}
			if caller != nil && caller.member != nil && (action == "team.create" || action == "workspace.create") {
				if s.PendingActivations == nil {
					s.PendingActivations = map[string]string{}
				}
				s.PendingActivations[caller.member.Membership] = caller.member.Organization
			}
			if session, ok := value.(identity.Session); ok {
				createdSession = true
				entry.Actor = session.Actor
				entry.Target = session.ID
				if action == "login" && req.Header().Get(consoleHeader) == "login" && consoleRequest(req.Header()) {
					cookie = consoleCookie(req.Header(), session)
					session.Token = ""
					value = session
				}
			}
			result, e = json.Marshal(value)
			if e != nil {
				return e
			}
			if entry.Target == entry.Workspace {
				entry.Target = managementTarget(result, entry.Target)
			}
		}
		s.recordAudit(entry, g.auditBound())
		return nil
	})
	if err != nil && rejected == nil {
		failedPasswordAttempt = prepared.password != nil && ctx.Err() != nil
		return nil, managementError(entry.ID, errManagementStore)
	}
	if err == nil && createdSession {
		failedPasswordAttempt = false
	}
	if err == nil && external {
		value, e := g.operation(withOperationPeer(ctx, req.Peer().Addr), entry.Actor, ws, action, raw)
		rejected = explain(action, raw, e)
		if e == nil {
			result, rejected = json.Marshal(value)
		}
	}
	if rejected != nil && (!recorded || err != nil) || external {
		// Failed domain mutations roll back before we write their audit outcome.
		// A caller disconnect must not prevent recording a completed operation.
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		pending := entry.Outcome == "pending"
		entry.Outcome = "success"
		if rejected != nil {
			entry.Outcome = managementError(entry.ID, rejected).Message()
			// A recorded intent can have had side effects, so it stays.
			entry.Rejected = !pending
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
			s.recordAudit(entry, g.auditBound())
			return nil
		}); err != nil {
			failedPasswordAttempt = ctx.Err() != nil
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
	if action == "session.revoke" && consoleRequest(req.Header()) && req.Header().Get(consoleHeader) == entry.Target {
		cookie = consoleCookie(req.Header(), identity.Session{ID: entry.Target})
		cookie.MaxAge = -1
	}
	if cookie != nil {
		response.Header().Set("Set-Cookie", cookie.String())
	}
	return response, nil
}

type requestDetail struct {
	*trace
	ReconciliationEligible bool
}

type usageDetail struct {
	metering.Record
	ReconciliationEligible bool
}

func (g *gateway) dispatchManagement(s *state, actor, ws, action string, raw json.RawMessage, prepared preparation, now time.Time) (any, error) {
	if g.cloud != nil && hybridManaged(action) {
		return nil, schema.New(errDenied, "", "Gateway Cloud manages this setting for the installation.", "Publish the change from Gateway Cloud.")
	}
	switch action {
	case "action.describe":
		return g.describe(raw)
	case "oidc.login", "oidc.link":
		return s.Identity.OIDC(actor, prepared.verified, now)
	case "hybrid.status":
		return s.Hybrid.Status(now), nil
	case "hybrid.replay":
		var in idInput
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		return struct{}{}, s.Hybrid.Replay(in.ID)
	case "request.get":
		var in idInput
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		tr := s.Requests[in.ID]
		if tr == nil || tr.Workspace != ws {
			return nil, resources.ErrUnavailable
		}
		return requestDetail{tr, s.reconcilableRequest(ws, in.ID) != nil}, nil
	case "request.list":
		out := []requestDetail{}
		for _, tr := range s.Requests {
			if tr.Workspace == ws {
				out = append(out, requestDetail{tr, s.reconcilableRequest(ws, tr.ID) != nil})
			}
		}
		slices.SortFunc(out, func(a, b requestDetail) int { return b.At.Compare(a.At) })
		return out, nil
	case "audit.list":
		out := []audit{}
		for _, entry := range s.Audit {
			if ws == "" || entry.Workspace == ws {
				out = append(out, entry)
			}
		}
		// The totals name no workspace, so only the installation sees them.
		if ws == "" {
			out = append(out, s.refusalRows()...)
		}
		return out, nil
	case "shadow.compare":
		return s.compareShadow(ws, raw)
	case "budget.alerts":
		alerts := slices.Clone(s.Ledger.Alerts)
		return slices.DeleteFunc(alerts, func(a ledger.Alert) bool { return a.Workspace != ws }), nil
	case "video.cancel":
		var in videoInput
		if err := decode(raw, &in); err != nil {
			return nil, err
		}
		a, err := s.Keys.Inspect(ws, in.Key, in.RunID, now)
		if err != nil || !s.Identity.Authorize(a.Owner, ws, identity.Use) {
			return nil, errDenied
		}
		return s.Resources.CancelVideo(resources.Grant{Workspace: ws, Key: in.Key}, in.ID, now)
	case "monitor.get", "status.get", "monitor.configure", "monitor.replay":
		return s.Monitor.Execute(ws, action, raw, now)
	case "catalog.search", "model.list", "model.status", "model.set", "model.compare", "model.retirements", "model.review", "model.resolve":
		g.attachCatalog(s)
		result, err := s.Catalog.Execute(ws, action, raw, now)
		if err == nil && action == "model.retirements" {
			return s.retirementImpact(ws, result.([]catalog.Model), now)
		}
		if err == nil && (action == "model.set" || action == "model.resolve") {
			s.Privacy.Invalidate(ws)
		}
		return result, err
	case "usage.list":
		result, err := s.Usage.Execute(ws, "usage.list", raw, now)
		if err != nil {
			return nil, err
		}
		rows := result.([]metering.Record)
		out := make([]usageDetail, len(rows))
		for index, row := range rows {
			out[index] = usageDetail{row, s.reconcilableRequest(ws, row.ID) != nil}
		}
		return out, nil
	case "usage.get", "billing.get", "billing.set":
		return s.Usage.Execute(ws, action, raw, now)
	case "account.usage":
		return s.accountUsage(actor, ws, now), nil
	case "usage.reconcile":
		return g.reconcile(s, ws, raw, now)
	case "estimate", "simulate":
		return g.simulate(s, actor, ws, action, raw, now)
	case "backup.create", "backup.restore":
		return restoreSettings(s, actor, ws, action, raw, prepared.archive, now)
	case "provider.set", "provider.delete", "alias.set", "alias.delete", "policy.set", "config.apply", "config.rollback",
		"pool.set", "pool.delete", "pool.list", "account.connect",
		"credential.set", "credential.revoke", "provider.list", "credential.list", "alias.list", "policy.get", "config.get", "config.preview", "config.import", "config.history", "cache.invalidate":
		return g.configure(s, actor, ws, action, raw, now)
	case "key.issue", "key.list", "key.rotate", "key.update", "key.schedule", "key.derive", "key.cancel", "key.revoke", "run.list", "run.start", "run.stop", "run.get", "run.confirm", "tool.record":
		return g.manageKeys(s, actor, ws, action, raw, now)
	default:
		value, err := s.Identity.ExecutePrepared(actor, action, raw, prepared.password, now)
		if issued, ok := value.(identity.IssuedService); ok && err == nil && g.approved != nil {
			err = managedService(s, issued)
		}
		return value, err
	}
}

func (g *gateway) manageKeys(s *state, actor, ws, action string, raw json.RawMessage, now time.Time) (any, error) {
	var in struct{ Owner, Destination, KeyID, RunID string }
	if err := schema.DecodeLoose(raw, &in, errInvalid); err != nil {
		return nil, err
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
			return nil, invalid("/Destination", "This delivery destination is not configured for the workspace.", "Use the Ref of a SECRET_STORES entry for this workspace with the purpose delivery.")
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
	// An owned account serves a key only if its token went to the owner.
	switch value := result.(type) {
	case keys.Issued:
		s.Keys.Disclosed(value.KeyID, value.VersionID, s.Identity.Person(actor))
	case *keys.Schedule:
		if action == "key.schedule" {
			value.Holder = s.Identity.Person(actor)
		}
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
