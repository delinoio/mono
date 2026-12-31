// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/clientaddr"
	"github.com/delinoio/mono/servers/internal/connectcode"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
)

// credentialPolicy says which credentials an RPC accepts.
type credentialPolicy int

const (
	// policyUserOrAPIKey: a Logto access token or an API key (every public
	// RPC with an organization_id).
	policyUserOrAPIKey credentialPolicy = iota
	// policyUserOnly: a Logto access token only (the three public RPCs
	// without organization_id).
	policyUserOnly
	// policyNone: no bearer credential (Enroll, CreateChallenge,
	// Authenticate, ConfirmRemoval).
	policyNone
	// policyDevice: an `osd_` device session credential (Channel and
	// RelayAgentService.Connect).
	policyDevice
)

func policyFor(procedure string) credentialPolicy {
	switch procedure {
	case ownsandv1connect.AgentServiceStartEnrollmentProcedure,
		ownsandv1connect.AgentServicePollEnrollmentProcedure,
		ownsandv1connect.AgentServiceEnrollProcedure,
		ownsandv1connect.AgentServiceCreateChallengeProcedure,
		ownsandv1connect.AgentServiceAuthenticateProcedure,
		ownsandv1connect.AgentServiceConfirmRemovalProcedure:
		return policyNone
	case ownsandv1connect.AgentServiceChannelProcedure,
		ownsandv1connect.RelayAgentServiceConnectProcedure:
		return policyDevice
	case ownsandv1connect.OrganizationServiceCreateOrganizationProcedure,
		ownsandv1connect.OrganizationServiceListOrganizationsProcedure,
		ownsandv1connect.MemberServiceAcceptInvitationProcedure:
		return policyUserOnly
	}
	return policyUserOrAPIKey
}

// rpcInfo collects the fields of the per-RPC log record. The authentication
// interceptor and the handlers fill it.
type rpcInfo struct {
	mu             sync.Mutex
	requestID      string
	principal      auth.Principal
	organizationID string
	clientAddr     string
	// entered is set when the logging interceptor runs, which tells the
	// relay request gate whether the RPC ever reached the interceptor chain.
	entered bool
}

type rpcInfoKey struct{}

func rpcInfoFrom(ctx context.Context) *rpcInfo {
	info, _ := ctx.Value(rpcInfoKey{}).(*rpcInfo)
	return info
}

// requestID returns the request ID of the RPC, which audit events record.
func requestID(ctx context.Context) string {
	if info := rpcInfoFrom(ctx); info != nil {
		return info.requestID
	}
	return ""
}

// setRPCOrganization records the organization of the RPC for its log record.
func setRPCOrganization(ctx context.Context, orgID string) {
	if info := rpcInfoFrom(ctx); info != nil {
		info.mu.Lock()
		info.organizationID = orgID
		info.mu.Unlock()
	}
}

func clientAddr(ctx context.Context) string {
	if info := rpcInfoFrom(ctx); info != nil {
		return info.clientAddr
	}
	return ""
}

// Interceptors returns the logging, metering and authentication
// interceptors in the order that handlers must apply them.
func (s *Service) Interceptors(authn *Authenticator, mode clientaddr.Mode) []connect.Interceptor {
	return []connect.Interceptor{
		&logInterceptor{logger: s.Logger, now: s.Now, addressMode: mode},
		&meterInterceptor{s: s},
		&authInterceptor{authn: authn, logger: s.Logger},
	}
}

type logInterceptor struct {
	logger      *slog.Logger
	now         func() time.Time
	addressMode clientaddr.Mode
}

// start returns ctx with the RPC's log fields. The relay request gate starts
// them before the interceptor chain runs, and the chain then continues with
// the same fields and request ID.
func (l *logInterceptor) start(ctx context.Context, peer connect.Peer, header http.Header) (context.Context, *rpcInfo) {
	if info := rpcInfoFrom(ctx); info != nil {
		info.mu.Lock()
		info.entered = true
		info.mu.Unlock()
		return ctx, info
	}
	info := &rpcInfo{requestID: newID(), clientAddr: l.addressMode.Address(peer.Addr, header)}
	return context.WithValue(ctx, rpcInfoKey{}, info), info
}

func (l *logInterceptor) log(ctx context.Context, procedure string, info *rpcInfo, start time.Time, err error) {
	info.mu.Lock()
	attrs := []slog.Attr{
		slog.String("procedure", procedure),
		slog.String("request_id", info.requestID),
		slog.String("principal_kind", info.principal.Kind.String()),
		slog.String("principal_id", info.principal.ID),
		slog.String("organization_id", info.organizationID),
		slog.String("code", connectcode.Name(err)),
		slog.Int64("duration_ms", l.now().Sub(start).Milliseconds()),
	}
	if info.principal.DelegatedClient != "" {
		attrs = append(attrs, slog.String("acting_user", info.principal.ID), slog.String("client_id", info.principal.DelegatedClient))
	}
	info.mu.Unlock()
	l.logger.LogAttrs(ctx, slog.LevelInfo, "rpc", attrs...)
}

func (l *logInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		start := l.now()
		ctx, info := l.start(ctx, req.Peer(), req.Header())
		resp, err := next(ctx, req)
		l.log(ctx, req.Spec().Procedure, info, start, err)
		return resp, err
	}
}

func (l *logInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (l *logInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		start := l.now()
		ctx, info := l.start(ctx, conn.Peer(), conn.RequestHeader())
		err := next(ctx, conn)
		l.log(ctx, conn.Spec().Procedure, info, start, err)
		return err
	}
}

type authInterceptor struct {
	authn  *Authenticator
	logger *slog.Logger
}

func (a *authInterceptor) authenticate(ctx context.Context, procedure string, header http.Header) (context.Context, error) {
	policy := policyFor(procedure)
	if policy == policyNone && len(header.Values(actingUserHeader)) == 0 {
		return ctx, nil
	}
	// The relay request gate authenticates before the request body is read
	// and applies the same credential policy; only that gate stores a
	// principal before this interceptor runs, so it is not authenticated twice.
	if _, ok := auth.PrincipalFrom(ctx); ok {
		return ctx, nil
	}
	var p auth.Principal
	var err error
	if len(header.Values(actingUserHeader)) != 0 {
		p, err = a.authn.delegated(ctx, header)
	} else if org := header.Get(productaccess.ManagedOrganizationHeader); org != "" {
		p, err = a.authn.managed(ctx, procedure, org, header.Get("Authorization"))
	} else {
		p, err = a.authn.Authenticate(ctx, header.Get("Authorization"), clientAddr(ctx))
	}
	if err != nil {
		var rejection *tokenRejection
		if ctx.Err() == nil && errors.As(err, &rejection) {
			a.logger.LogAttrs(ctx, slog.LevelInfo, "auth_rejected",
				slog.String("procedure", procedure),
				slog.String("reason", string(rejection.reason)))
		}
		return ctx, err
	}
	if info := rpcInfoFrom(ctx); info != nil {
		info.mu.Lock()
		info.principal = p
		if p.OrganizationID != "" {
			info.organizationID = p.OrganizationID
		}
		info.mu.Unlock()
	}
	if p.DelegatedClient != "" && !delegatedProcedure(procedure) {
		return ctx, errPermission("unsupported delegated operation")
	}
	switch policy {
	case policyDevice:
		if !p.IsDevice() {
			return ctx, errPermission("only a device session credential is accepted here")
		}
	case policyUserOnly:
		if !p.IsUser() {
			return ctx, errPermission("only signed-in users can call this RPC")
		}
	case policyUserOrAPIKey:
		if !p.IsUser() && !p.IsAPIKey() {
			return ctx, errPermission("this credential is not accepted here")
		}
	}
	return auth.WithPrincipal(ctx, p), nil
}

func (a *authInterceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		ctx, err := a.authenticate(ctx, req.Spec().Procedure, req.Header())
		if err != nil {
			return nil, err
		}
		if s := a.authn.Service; s != nil && s.Fixture == nil {
			ctx, err = s.prepareShared(ctx, req)
			if err != nil {
				return nil, err
			}
		}
		return next(ctx, req)
	}
}

func (a *authInterceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (a *authInterceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		ctx, err := a.authenticate(ctx, conn.Spec().Procedure, conn.RequestHeader())
		if err != nil {
			return err
		}
		return next(ctx, conn)
	}
}

// Authenticator selects the validator from the credential shape and never
// tries a second validator after the first one rejects the credential.
type Authenticator struct {
	Service *Service
	Logto   TokenValidator

	prefixWarnings ratelimit.Warnings
}

// TokenValidator validates a Logto access token and returns the user ID.
type TokenValidator interface {
	Validate(ctx context.Context, raw string) (string, error)
}

// Authenticate validates the Authorization header value.
func (a *Authenticator) Authenticate(ctx context.Context, header, client string) (auth.Principal, error) {
	const bearer = "Bearer "
	if len(header) <= len(bearer) || !strings.EqualFold(header[:len(bearer)], bearer) {
		return auth.Principal{}, errUnauthenticated("missing bearer credential")
	}
	token := strings.TrimSpace(header[len(bearer):])
	switch auth.ClassifySecret(token) {
	case auth.SecretAPIKey:
		return a.apiKey(ctx, token, client)
	case auth.SecretDeviceSession:
		return a.deviceSession(ctx, token)
	case auth.SecretEnrollmentToken, auth.SecretInvitation:
		return auth.Principal{}, errUnauthenticated("this secret is not a bearer credential")
	}
	sub, err := a.Logto.Validate(ctx, token)
	if err != nil {
		return auth.Principal{}, tokenError(err, "invalid access token")
	}
	return auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER, ID: sub}, nil
}

// tokenError maps a Logto token validation error to the RPC status. rejected
// is the unauthenticated message for a token that the validator refused.
func tokenError(err error, rejected string) error {
	// A caller whose own context ended while the validator waited for
	// signing keys did not present a bad credential.
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeDeadlineExceeded, errors.New("request deadline exceeded"))
	case errors.Is(err, context.Canceled):
		return connect.NewError(connect.CodeCanceled, errors.New("request canceled"))
	}
	var invalid *auth.InvalidTokenError
	if errors.As(err, &invalid) {
		return connect.NewError(connect.CodeUnauthenticated, &tokenRejection{message: rejected, reason: invalid.Reason()})
	}
	return errUnauthenticated(rejected)
}

// tokenRejection carries the log reason through the RPC status. Connect sends
// the fixed message returned by Error to the client.
type tokenRejection struct {
	message string
	reason  auth.RejectReason
}

func (e *tokenRejection) Error() string { return e.message }

func (a *Authenticator) apiKey(ctx context.Context, token, client string) (auth.Principal, error) {
	s := a.Service
	if client != "" {
		if ok, retry := s.Limits.PerClient.Peek(client); !ok {
			return auth.Principal{}, errRateLimited(retry)
		}
	}
	fail := func() (auth.Principal, error) {
		prefix := auth.DisplayPrefix(token)
		if ok, retry := s.Limits.PerPrefix.Allow("apikey:"+prefix, 1); !ok {
			// Retain only the display prefix bytes in the warning state and log.
			prefix = strings.Clone(prefix)
			if a.prefixWarnings.Allow(prefix, a.Service.Now) {
				// A short malformed value can be its own display prefix.
				if prefix == token {
					prefix = "[redacted]"
				}
				s.Logger.WarnContext(ctx, "api_key_prefix_rate_limited",
					slog.String("key_prefix", prefix), slog.String("client_address", client))
			}
			return auth.Principal{}, errRateLimited(retry)
		}
		if client != "" {
			// Concurrent failures can pass the Peek above and then use up
			// the bucket, so this take can be denied too.
			if ok, retry := s.Limits.PerClient.Allow(client, 1); !ok {
				return auth.Principal{}, errRateLimited(retry)
			}
		}
		return auth.Principal{}, errUnauthenticated("invalid API key")
	}
	if !auth.WellFormed(auth.SecretAPIKey, token) {
		return fail()
	}
	hash := auth.HashSecret(token)
	var id, orgID, creator, member string
	var stored []byte
	err := s.DB.Pool.QueryRow(ctx, `SELECT k.api_key_id::text, k.organization_id::text, k.secret_sha256, k.created_by_id, COALESCE(k.personal_membership_id::text,'')
		FROM api_keys k JOIN organizations o ON o.organization_id = k.organization_id
		WHERE k.secret_sha256 = $1 AND k.revoke_time IS NULL`, hash).Scan(&id, &orgID, &stored, &creator, &member)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !auth.HashEqual(stored, hash)) {
		return fail()
	}
	if err != nil {
		return auth.Principal{}, s.internal(ctx, "load api key", err)
	}
	p := auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_API_KEY, ID: id, OrganizationID: orgID}
	p.KeyCreator, p.KeyMembership = creator, member
	return p, nil
}

func (a *Authenticator) deviceSession(ctx context.Context, token string) (auth.Principal, error) {
	s := a.Service
	if !auth.WellFormed(auth.SecretDeviceSession, token) {
		return auth.Principal{}, errUnauthenticated("invalid device session credential")
	}
	hash := auth.HashSecret(token)
	var deviceID, orgID string
	var stored []byte
	err := s.DB.Pool.QueryRow(ctx, `SELECT d.device_id::text, d.organization_id::text, ds.credential_sha256
		FROM device_sessions ds JOIN devices d ON d.device_id = ds.device_id
		WHERE ds.credential_sha256 = $1 AND ds.expire_time > $2 AND d.state <> $3`,
		hash, s.now(), int16(ownsandv1.DeviceState_DEVICE_STATE_REMOVED)).Scan(&deviceID, &orgID, &stored)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !auth.HashEqual(stored, hash)) {
		return auth.Principal{}, errUnauthenticated("invalid device session credential")
	}
	if err != nil {
		return auth.Principal{}, s.internal(ctx, "load device session", err)
	}
	return auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_DEVICE, ID: deviceID, OrganizationID: orgID}, nil
}
