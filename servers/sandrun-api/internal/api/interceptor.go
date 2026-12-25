// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/authz"
	"github.com/delinoio/mono/servers/sandrun-api/internal/config"
)

// rpcInfo collects the fields of the per-RPC log record. The interceptors
// and Authorize fill it.
type rpcInfo struct {
	mu             sync.Mutex
	rpcID          string
	principal      auth.Principal
	organizationID string
	clientAddr     string
}

type rpcInfoKey struct{}

func rpcInfoFrom(ctx context.Context) *rpcInfo {
	info, _ := ctx.Value(rpcInfoKey{}).(*rpcInfo)
	return info
}

// RPCID returns the correlation ID of the RPC (log field rpc_id), which audit
// events record. It is not the SandRun request ID (request_id), which names a
// unit of demand.
func RPCID(ctx context.Context) string {
	if info := rpcInfoFrom(ctx); info != nil {
		return info.rpcID
	}
	return ""
}

// SetRPCOrganization records the organization of the RPC for its log record.
func SetRPCOrganization(ctx context.Context, orgID string) {
	if info := rpcInfoFrom(ctx); info != nil {
		info.mu.Lock()
		info.organizationID = orgID
		info.mu.Unlock()
	}
}

// ClientAddr returns the client address of the RPC, or "" when it has none.
func ClientAddr(ctx context.Context) string {
	if info := rpcInfoFrom(ctx); info != nil {
		return info.clientAddr
	}
	return ""
}

// Interceptors returns the logging and authentication interceptors in the
// order that every handler (core and later layers) must apply them.
func (s *Service) Interceptors(authn *Authenticator, mode config.ClientAddressMode) []connect.Interceptor {
	return []connect.Interceptor{
		&logInterceptor{logger: s.Logger, now: s.Now, addressMode: mode},
		&authInterceptor{authn: authn},
	}
}

// ClientAddress returns the client address of a request for the mode, or ""
// when the request has none, in which case the per-client rate limit does
// not apply. The rules are the same as in ownsand-api: verified proxy mode
// uses only the last entry of the last X-Forwarded-For header, which the
// Caddy reverse proxy appends, and never falls back to the TCP peer (the
// proxy itself); direct mode uses the TCP peer and ignores forwarded headers.
func ClientAddress(peerAddr string, header http.Header, mode config.ClientAddressMode) string {
	switch mode {
	case config.ClientAddressVerifiedProxy:
		values := header.Values("X-Forwarded-For")
		if len(values) == 0 {
			return ""
		}
		parts := strings.Split(values[len(values)-1], ",")
		if last := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(last) != nil {
			return last
		}
		return ""
	case config.ClientAddressDirect:
		host, _, err := net.SplitHostPort(peerAddr)
		if err != nil {
			return ""
		}
		return host
	default:
		return ""
	}
}

type logInterceptor struct {
	logger      *slog.Logger
	now         func() time.Time
	addressMode config.ClientAddressMode
}

func (l *logInterceptor) start(ctx context.Context, peer connect.Peer, header http.Header) (context.Context, *rpcInfo) {
	info := &rpcInfo{rpcID: NewID(), clientAddr: ClientAddress(peer.Addr, header, l.addressMode)}
	return context.WithValue(ctx, rpcInfoKey{}, info), info
}

func (l *logInterceptor) log(ctx context.Context, procedure string, info *rpcInfo, start time.Time, err error) {
	info.mu.Lock()
	attrs := []slog.Attr{
		slog.String("procedure", procedure),
		slog.String("rpc_id", info.rpcID),
		slog.String("principal_kind", info.principal.Kind.String()),
		slog.String("user_id", info.principal.UserID),
		slog.String("organization_id", info.organizationID),
		slog.String("code", codeString(err)),
		slog.Int64("duration_ms", l.now().Sub(start).Milliseconds()),
	}
	if info.principal.Kind == auth.PrincipalDelegated {
		attrs = append(attrs, slog.String("actor_user_id", info.principal.UserID), slog.String("actor_client_id", info.principal.ClientID))
	}
	if info.principal.APIKeyID != "" {
		attrs = append(attrs, slog.String("api_key_id", info.principal.APIKeyID))
	}
	info.mu.Unlock()
	l.logger.LogAttrs(ctx, slog.LevelInfo, "rpc", attrs...)
}

// codeString is the Connect code that the logs record for err. An error that
// carries an explicit Connect code reports that code, even when its cause
// wraps a context error, so the log matches the status that the client
// receives. A handler that ends because its caller went away returns the bare
// context error, which connect.CodeOf reports as unknown. Keep this in step
// with ownsandclient.Code.
func codeString(err error) string {
	var connectErr *connect.Error
	switch {
	case err == nil:
		return "ok"
	case errors.As(err, &connectErr):
		return connectErr.Code().String()
	case errors.Is(err, context.Canceled):
		return connect.CodeCanceled.String()
	case errors.Is(err, context.DeadlineExceeded):
		return connect.CodeDeadlineExceeded.String()
	}
	return connect.CodeOf(err).String()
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

// authInterceptor authenticates the credential and acting user before
// checking the procedure, for both unary and streaming handlers.
type authInterceptor struct {
	authn *Authenticator
}

func (a *authInterceptor) authenticate(ctx context.Context, procedure string, header http.Header) (context.Context, error) {
	p, err := a.authn.Authenticate(ctx, header, ClientAddr(ctx))
	if err != nil {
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
	if p.IsAPIKey() && !authz.APIKeyAcceptedForProcedure(procedure) {
		return ctx, ErrPermission("a personal API key is accepted only on DevSessionService RPCs")
	}
	if p.Kind == auth.PrincipalDelegated {
		if !authz.DelegationAcceptedForProcedure(procedure) {
			return ctx, ErrPermission("this RPC does not accept delegated calls")
		}
		if addr := ClientAddr(ctx); addr != "" {
			if ok, retry := a.authn.Service.Limits.PerClient.Allow(addr, 1); !ok {
				return ctx, ErrRateLimited(retry)
			}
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

// TokenValidator validates a Logto access token and its required scope.
type TokenValidator interface {
	Validate(ctx context.Context, raw string) (logtojwt.Token, error)
}

// Authenticator selects the validator from the credential shape (the
// `sandrun_` prefix selects the personal API key validator) and never tries a
// second validator after the first one rejects the credential.
type Authenticator struct {
	Service *Service
	Logto   TokenValidator

	prefixWarningsMu sync.Mutex
	prefixWarnings   map[string]time.Time
	nextWarningSweep time.Time
}

const actingUserHeader = "Delino-Acting-User"

// Authenticate validates the bearer credential before interpreting the acting
// user header. Even an empty header mixes identities for a direct caller.
func (a *Authenticator) Authenticate(ctx context.Context, headers http.Header, client string) (auth.Principal, error) {
	p, err := a.credential(ctx, headers.Get("Authorization"), client)
	if err != nil {
		return auth.Principal{}, err
	}
	users := headers.Values(actingUserHeader)
	if p.Kind != auth.PrincipalDelegated {
		if len(users) != 0 {
			return auth.Principal{}, ErrInvalidf("%s requires a delegated token", actingUserHeader)
		}
		return p, nil
	}
	if len(users) != 1 || !validActingUser(users[0]) {
		return auth.Principal{}, ErrUnauthenticated("invalid acting user")
	}
	p.UserID = users[0]
	return p, nil
}

func validActingUser(id string) bool {
	// A proxy can fold repeated header lines into a comma-separated value.
	return len(id) <= 128 && strings.TrimSpace(id) != "" && !strings.Contains(id, ",") &&
		utf8.ValidString(id) && strings.IndexFunc(id, unicode.IsControl) < 0
}

func (a *Authenticator) credential(ctx context.Context, header, client string) (auth.Principal, error) {
	const bearer = "Bearer "
	if len(header) <= len(bearer) || !strings.EqualFold(header[:len(bearer)], bearer) {
		return auth.Principal{}, ErrUnauthenticated("missing bearer credential")
	}
	token := strings.TrimSpace(header[len(bearer):])
	switch auth.ClassifySecret(token) {
	case auth.SecretAPIKey:
		return a.apiKey(ctx, token, client)
	case auth.SecretInvitation:
		return auth.Principal{}, ErrUnauthenticated("an invitation secret is not a bearer credential")
	}
	claims, err := a.Logto.Validate(ctx, token)
	if err != nil {
		// A caller whose own context ended while the validator waited for
		// signing keys did not present a bad credential.
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return auth.Principal{}, connect.NewError(connect.CodeDeadlineExceeded, errors.New("request deadline exceeded"))
		case errors.Is(err, context.Canceled):
			return auth.Principal{}, connect.NewError(connect.CodeCanceled, errors.New("request canceled"))
		}
		return auth.Principal{}, ErrUnauthenticated("invalid access token")
	}
	if claims.MachineToMachine() {
		return auth.Principal{Kind: auth.PrincipalDelegated, ClientID: claims.ClientID}, nil
	}
	return auth.Principal{Kind: auth.PrincipalUser, UserID: claims.Subject}, nil
}

// apiKey reserves a client address token before validating a personal API key.
// Invalid keys keep the charge and count toward the display prefix limit.
// Valid keys and storage errors return the reserved token.
func (a *Authenticator) apiKey(ctx context.Context, token, client string) (auth.Principal, error) {
	s := a.Service
	refund := func() {}
	if client != "" {
		ok, retry, release := s.Limits.PerClient.Reserve(client)
		if !ok {
			return auth.Principal{}, ErrRateLimited(retry)
		}
		refund = release
	}
	fail := func() (auth.Principal, error) {
		prefix := auth.DisplayPrefix(auth.SecretAPIKey, token)
		if ok, retry := s.Limits.PerPrefix.Allow("apikey:"+prefix, 1); !ok {
			// Keep only the display prefix bytes in the warning state and log.
			prefix = strings.Clone(prefix)
			if a.allowPrefixWarning(prefix) {
				// For short malformed inputs the prefix is the entire value.
				if prefix == token {
					prefix = "[redacted]"
				}
				s.Logger.WarnContext(ctx, "api_key_prefix_rate_limited",
					slog.String("key_prefix", prefix), slog.String("rpc_id", RPCID(ctx)))
			}
			return auth.Principal{}, ErrRateLimited(retry)
		}
		return auth.Principal{}, ErrUnauthenticated("invalid personal API key")
	}
	if !auth.WellFormed(auth.SecretAPIKey, token) {
		return fail()
	}
	hash := auth.HashSecret(token)
	var keyID, orgID, userID string
	var stored []byte
	var expires, revoked *time.Time
	err := s.DB.Pool.QueryRow(ctx, `SELECT api_key_id::text, organization_id::text, user_id, secret_sha256, expire_time, revoke_time
		FROM api_keys WHERE secret_sha256 = $1`, hash).Scan(&keyID, &orgID, &userID, &stored, &expires, &revoked)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !auth.HashEqual(stored, hash)) {
		return fail()
	}
	if err != nil {
		refund()
		return auth.Principal{}, s.Internal(ctx, "load api key", err)
	}
	if revoked != nil || (expires != nil && !s.NowUTC().Before(*expires)) {
		return fail()
	}
	refund()
	return auth.Principal{Kind: auth.PrincipalAPIKey, UserID: userID, APIKeyID: keyID, OrganizationID: orgID}, nil
}

func (a *Authenticator) allowPrefixWarning(prefix string) bool {
	const (
		interval    = 10 * time.Second
		maxWarnings = 4096
	)
	a.prefixWarningsMu.Lock()
	defer a.prefixWarningsMu.Unlock()

	now := a.Service.Now()
	if !now.Before(a.nextWarningSweep) {
		for key, until := range a.prefixWarnings {
			if !now.Before(until) {
				delete(a.prefixWarnings, key)
			}
		}
		a.nextWarningSweep = now.Add(interval)
	}
	// Keep active entries when full so each prefix stays quiet for the full interval.
	if now.Before(a.prefixWarnings[prefix]) || len(a.prefixWarnings) >= maxWarnings {
		return false
	}
	if a.prefixWarnings == nil {
		a.prefixWarnings = make(map[string]time.Time)
	}
	a.prefixWarnings[prefix] = now.Add(interval)
	return true
}
