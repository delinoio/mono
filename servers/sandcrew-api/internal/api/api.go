// SPDX-License-Identifier: FSL-1.1-ALv2

// Package api serves the public Connect services of SandCrew.
package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/go/uuidv7"
	rpc "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/analytics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/auth"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/config"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/events"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/server"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/transcripts"
)

// TokenValidator validates an access token and the required scopes.
type TokenValidator interface {
	Validate(ctx context.Context, token string) (logtojwt.Token, error)
}

// WatchTiming holds the stream intervals of the contract.
type WatchTiming struct {
	Keepalive, Rotation, Heartbeat time.Duration
}

// DefaultWatchTiming returns the values of the contract with a margin.
func DefaultWatchTiming() WatchTiming {
	return WatchTiming{Keepalive: 25 * time.Second, Rotation: 13*time.Minute + 30*time.Second, Heartbeat: 30 * time.Second}
}

// Service implements the four public services.
type Service struct {
	DB         *db.DB
	Tokens     TokenValidator
	Members    *membership.Cache
	Directory  *membership.Directory
	SandRun    sandrun.API
	Sessions   *sessions.Service
	Reader     *transcripts.Reader
	Keys       *secrets.Keyring
	VAPID      *config.VAPID
	Hub        *events.Hub
	Limits     *server.Limits
	Analytics  *analytics.Queue
	Log        *slog.Logger
	InstanceID string
	Watch      WatchTiming
	// Draining is closed when the server stops. Open streams then end like at a
	// rotation, and their clients reconnect to the next instance.
	Draining <-chan struct{}
}

// maxRequestBytes admits a prompt over the size limit, so that the size check
// answers with its own error.
const maxRequestBytes = 8 << 20

// Handler returns the HTTP handler of every RPC.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	options := []connect.HandlerOption{connect.WithInterceptors(&interceptor{s}), connect.WithReadMaxBytes(maxRequestBytes)}
	mux.Handle(rpc.NewOrganizationServiceHandler(organizations{Service: s}, options...))
	mux.Handle(rpc.NewCredentialServiceHandler(credentials{Service: s}, options...))
	mux.Handle(rpc.NewSessionServiceHandler(sessionAPI{Service: s}, options...))
	mux.Handle(rpc.NewNotificationServiceHandler(notifications{Service: s}, options...))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == rpc.SessionServiceWatchSessionProcedure || r.URL.Path == rpc.SessionServiceWatchSessionsProcedure {
			// A client that stopped reading must not keep the stream after its
			// rotation. Not every test writer supports deadlines.
			control := http.NewResponseController(w)
			_ = control.SetWriteDeadline(time.Now().Add(s.Watch.Rotation + 15*time.Second))
			// HTTP/1.1 would keep the deadline for the next request.
			defer func() { _ = control.SetWriteDeadline(time.Time{}) }()
			if r.URL.Path == rpc.SessionServiceWatchSessionProcedure {
				r = r.WithContext(context.WithValue(r.Context(), watchResponseKey{}, &watchResponse{control: control}))
			}
		}
		mux.ServeHTTP(w, r)
	})
}

type watchResponseKey struct{}

// watchResponse interrupts an in-flight send on stream cancellation. A
// Connect send uses the HTTP writer, which does not see the watch context.
type watchResponse struct {
	control *http.ResponseController
	writing atomic.Bool
}

func (r *watchResponse) interruptOnCancel(ctx context.Context) func() {
	if r == nil {
		return func() {}
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		if r.writing.Load() {
			_ = r.control.SetWriteDeadline(time.Now())
		}
	})
	return func() {
		// The controller belongs to this handler. Join the callback before
		// the server can finish the response and reuse the writer.
		if !stop() {
			<-done
		}
	}
}

func (r *watchResponse) send(ctx context.Context, send func() error) error {
	if r != nil {
		r.writing.Store(true)
		defer r.writing.Store(false)
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	err := send()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}

func invalidf(format string, args ...any) error {
	return connect.NewError(connect.CodeInvalidArgument, fmt.Errorf(format, args...))
}
func notFound(what string) error {
	return connect.NewError(connect.CodeNotFound, errors.New(what+" not found"))
}

// caller is the state of one RPC.
type caller struct {
	user, procedure    string
	clientID           string // Only for delegated calls.
	readOnly           bool
	org                string
	selected, memberID string
}
type callerKey struct{}

func from(ctx context.Context) *caller { return ctx.Value(callerKey{}).(*caller) }

// interceptor authenticates, applies the limits, hides internal errors and
// writes one record per RPC. The record has no request content.
type interceptor struct{ s *Service }

// clientAddress returns the address for the rate limit. In production, only
// the reverse proxy of the host reaches the container, from a private address,
// and it appends the client address to X-Forwarded-For. A direct client has a
// public address, and its header is ignored.
func clientAddress(peer string, header http.Header) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(peer)
	if err != nil {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	ip = ip.Unmap()
	if values := header.Values("X-Forwarded-For"); len(values) > 0 && (ip.IsPrivate() || ip.IsLoopback()) {
		last := values[len(values)-1]
		forwarded, err := netip.ParseAddr(strings.TrimSpace(last[strings.LastIndexByte(last, ',')+1:]))
		return forwarded.Unmap(), err == nil
	}
	return ip, true
}

func (i *interceptor) before(ctx context.Context, procedure, peer string, header http.Header) (context.Context, *caller, error) {
	c := &caller{procedure: procedure}
	if ip, ok := clientAddress(peer, header); ok {
		if err := i.s.Limits.Address(ip); err != nil {
			return ctx, c, err
		}
	}
	unauthenticated := connect.NewError(connect.CodeUnauthenticated, errors.New("invalid access token"))
	scheme, token, ok := strings.Cut(header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ctx, c, unauthenticated
	}
	claims, err := i.s.Tokens.Validate(ctx, strings.TrimSpace(token))
	if err != nil {
		if errors.Is(err, auth.ErrInvalidToken) {
			return ctx, c, unauthenticated
		}
		return ctx, c, err
	}
	if err := c.bind(claims, header.Values("Delino-Acting-User")); err != nil {
		return ctx, c, err
	}
	if values := header.Values(productaccess.OrganizationHeader); len(values) != 0 {
		if i.s.Directory == nil || len(values) != 1 || !uuidv7.Valid(values[0]) {
			return ctx, c, invalidf("invalid organization header")
		}
		c.selected = strings.ToLower(values[0])
	}
	if i.s.Directory != nil && c.clientID != "" && !c.readOnly {
		ctx = sandrun.WithOrigin(ctx, c.clientID)
	}
	return context.WithValue(ctx, callerKey{}, c), c, nil
}

// bind applies the same identity and procedure checks to unary and streaming calls.
func (c *caller) bind(claims logtojwt.Token, users []string) error {
	if !claims.MachineToMachine() {
		if len(users) != 0 {
			return invalidf("Delino-Acting-User requires a delegated token")
		}
		c.user = claims.Subject
		return nil
	}
	c.clientID = claims.ClientID
	// A proxy can combine multiple header lines into a single comma-separated value.
	if len(users) != 1 || len(users[0]) > 128 || strings.TrimSpace(users[0]) == "" ||
		strings.Contains(users[0], ",") || !utf8.ValidString(users[0]) || strings.ContainsFunc(users[0], unicode.IsControl) {
		return connect.NewError(connect.CodeUnauthenticated, errors.New("invalid acting user"))
	}
	c.user = users[0]
	c.readOnly = claims.HasScope(auth.ReadOnlyScope)
	switch c.procedure {
	case rpc.SessionServiceCreateSessionProcedure, rpc.SessionServiceGetSessionProcedure, rpc.SessionServiceListSessionEventsProcedure:
		return nil
	case rpc.SessionServiceSendMessageProcedure:
		if !c.readOnly {
			return nil
		}
	case rpc.SessionServiceDeleteSessionProcedure:
		if c.readOnly {
			return nil
		}
	}
	return connect.NewError(connect.CodePermissionDenied, errors.New("this RPC does not accept this delegated scope"))
}

func (i *interceptor) after(ctx context.Context, c *caller, start time.Time, err error) error {
	var ce *connect.Error
	var pg *pgconn.PgError
	switch {
	case err == nil || errors.As(err, &ce):
	case errors.Is(err, context.Canceled):
		err = connect.NewError(connect.CodeCanceled, errors.New("request canceled"))
	case errors.Is(err, context.DeadlineExceeded):
		err = connect.NewError(connect.CodeDeadlineExceeded, errors.New("request deadline exceeded"))
	default:
		// The error text can quote a value, so the record has only its type.
		attrs := []any{"procedure", c.procedure, "error_type", fmt.Sprintf("%T", err)}
		if errors.As(err, &pg) {
			attrs = append(attrs, "sqlstate", pg.Code)
		}
		i.s.Log.ErrorContext(ctx, "rpc_internal_error", attrs...)
		err = connect.NewError(connect.CodeInternal, errors.New("internal error"))
	}
	code := "ok"
	if err != nil {
		code = connect.CodeOf(err).String()
	}
	attrs := []any{"procedure", c.procedure, "user_id", c.user, "organization_id", c.org, "code", code, "duration_ms", time.Since(start).Milliseconds()}
	if c.clientID != "" {
		attrs = append(attrs, "actor_user_id", c.user, "actor_client_id", c.clientID)
	}
	i.s.Log.InfoContext(context.WithoutCancel(ctx), "rpc", attrs...)
	return err
}

func (i *interceptor) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (res connect.AnyResponse, err error) {
		start := time.Now()
		ctx, c, err := i.before(ctx, req.Spec().Procedure, req.Peer().Addr, req.Header())
		if err == nil {
			res, err = next(ctx, req)
		}
		if err = i.after(ctx, c, start, err); err != nil {
			return nil, err
		}
		return res, nil
	}
}
func (i *interceptor) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}
func (i *interceptor) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(ctx context.Context, conn connect.StreamingHandlerConn) error {
		start := time.Now()
		ctx, c, err := i.before(ctx, conn.Spec().Procedure, conn.Peer().Addr, conn.RequestHeader())
		if err == nil {
			err = next(ctx, conn)
		}
		return i.after(ctx, c, start, err)
	}
}

// authorize is the check of every RPC with an organization_id: the format, the
// membership with the role, and then the limits of the caller. No database or
// other SandRun access may come before it.
func (s *Service) authorize(ctx context.Context, org string, access membership.Access) (user, id string, err error) {
	c := from(ctx)
	if id, err = canonical("organization_id", org); err != nil {
		return "", "", err
	}
	c.org = id
	if c.selected != "" && c.selected != id {
		return "", "", membership.ErrNotMember
	}
	if err = s.require(ctx, access); err != nil {
		return "", "", err
	}
	return c.user, id, s.Limits.RPC(c.procedure, c.user, id)
}

func (s *Service) require(ctx context.Context, access membership.Access) error {
	actor := from(ctx)
	if s.Directory == nil {
		_, err := s.Members.Require(ctx, actor.user, actor.org, access)
		return err
	}
	delegate := actor.clientID
	if actor.readOnly {
		delegate = ""
	}
	member, err := s.Directory.Require(ctx, actor.user, actor.org, delegate, actor.memberID, access)
	if err == nil {
		actor.memberID = member
	}
	return err
}

func canonical(field, id string) (string, error) {
	if !uuidv7.Valid(id) {
		return "", invalidf("invalid %s: must be a UUID v7", field)
	}
	return strings.ToLower(id), nil
}

const (
	defaultPage = 50
	maxPage     = 200
)

func pageSize(n int32) (int, error) {
	switch {
	case n < 0:
		return 0, invalidf("invalid page_size: must not be negative")
	case n == 0:
		return defaultPage, nil
	}
	return int(min(n, maxPage)), nil
}

// A page token is the opaque position after the last row of a page.
func encodeToken(position any) string {
	raw, _ := json.Marshal(position)
	return base64.RawURLEncoding.EncodeToString(raw)
}
func decodeToken(token string, position any) error {
	if token == "" {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || json.Unmarshal(raw, position) != nil {
		return invalidf("invalid page_token")
	}
	return nil
}

// firstID sorts before every UUID.
const firstID = "00000000-0000-0000-0000-000000000000"

// idPage decodes the token of a list that is sorted by a UUID.
func idPage(size int32, token string) (limit int, after string, err error) {
	after = firstID
	if limit, err = pageSize(size); err != nil {
		return 0, "", err
	}
	if err = decodeToken(token, &after); err == nil && after != firstID && !uuidv7.Valid(after) {
		err = invalidf("invalid page_token")
	}
	return limit, after, err
}

// cut removes the extra row that shows that another page exists.
func cut[T any](rows []T, limit int, id func(T) string) ([]T, string) {
	if len(rows) <= limit {
		return rows, ""
	}
	rows = rows[:limit]
	return rows, encodeToken(id(rows[limit-1]))
}

func definedEnum[T ~int32](field string, value T, names map[int32]string) error {
	if _, ok := names[int32(value)]; !ok || value == 0 {
		return invalidf("invalid %s: must be a defined value", field)
	}
	return nil
}

func (s *Service) capture(user, org string, event analytics.Event, p analytics.Properties) {
	s.Analytics.Capture(user, org, event, p)
}
