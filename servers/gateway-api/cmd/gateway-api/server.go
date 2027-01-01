// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"

	"github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"github.com/delinoio/mono/servers/internal/flyproxy"
	"github.com/delinoio/mono/servers/internal/logtojwt"
)

type server struct {
	allowUsage  func(context.Context, string) error
	directory   accessDirectory
	control     *controlPlane
	corsOrigins []string
	engine      *gateway.Managed
	validator   *logtojwt.Validator
}

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	if s.control != nil {
		mux.Handle(gatewayv1connect.NewCloudServiceHandler(s, connect.WithReadMaxBytes(4<<20)))
		mux.Handle(gatewayv1connect.NewHybridServiceHandler(s, connect.WithReadMaxBytes(4096)))
	}
	mux.Handle(gatewayv1connect.NewManagementServiceHandler(s, connect.WithReadMaxBytes(4<<20)))
	for _, path := range []string{"/v1/", "/v1beta/", "/api/v1/"} {
		mux.HandleFunc(path, s.infer)
	}
	mux.HandleFunc("GET /llms.txt", gateway.LLMsText)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		if s.engine.Ping(ctx) != nil || (s.control != nil && s.control.pool.Ping(ctx) != nil) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	routes := cors(s.corsOrigins, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if len(r.Header.Values("Delino-Acting-User")) != 0 || len(r.Header.Values("X-Delino-Gateway-Console")) != 0 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	return flyproxy.WrapRemoteAddr(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "sandbox")
		routes.ServeHTTP(w, r)
	}))
}

func bearer(h http.Header) string {
	values := h.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.ContainsAny(token, " \t\r\n") {
		return ""
	}
	return token
}

// authOutcome is a common Failure code. The Gateway engine uses the same
// names for the same outcomes on the service-token path.
type authOutcome string

const (
	outcomeAuthenticationRequired authOutcome = "authentication_required"
	outcomePermissionDenied       authOutcome = "permission_denied"
	outcomeStateUnavailable       authOutcome = "state_unavailable"
)

// authRejected builds the error of a rejected Logto user. It carries the request
// ID in the X-Request-ID header and in a Failure detail, and logs the same ID
// with the fixed outcome. It never records the header or the token.
func authRejected(ctx context.Context, id string, code connect.Code, outcome authOutcome, message string) error {
	const retryable = false
	slog.WarnContext(ctx, "auth_rejected", "request_id", id, "outcome", string(outcome), "retryable", retryable)
	rpc := connect.NewError(code, errors.New(message))
	rpc.Meta().Set("X-Request-ID", id)
	rpc.Meta().Set("Cache-Control", "no-store")
	if detail, err := connect.NewErrorDetail(&v1.Failure{RequestId: id, Code: string(outcome), Retryable: retryable}); err == nil {
		rpc.AddDetail(detail)
	} else {
		slog.ErrorContext(ctx, "auth_failure_detail_failed", "request_id", id)
	}
	return rpc
}

func (s *server) subject(ctx context.Context, h http.Header) (string, error) {
	id := uuid.Must(uuid.NewV7()).String()
	user, err := s.validator.Validate(ctx, bearer(h))
	if err != nil || user.MachineToMachine() {
		return "", authRejected(ctx, id, connect.CodeUnauthenticated, outcomeAuthenticationRequired, "user access token required")
	}
	if !user.HasScope("gateway:manage") {
		return "", authRejected(ctx, id, connect.CodePermissionDenied, outcomePermissionDenied, "gateway:manage required")
	}
	slog.InfoContext(ctx, "auth_accepted", "request_id", id, "subject", user.Subject)
	return user.Subject, nil
}

// Execute is the only interface that also accepts a gateway-issued service
// token. CloudService and all other callers of authenticate need a Logto user.
func (s *server) Execute(ctx context.Context, req *connect.Request[v1.ExecuteRequest]) (*connect.Response[v1.ExecuteResponse], error) {
	if token := bearer(req.Header()); strings.HasPrefix(token, identity.ServiceTokenPrefix) {

		owner, err := s.engine.ServiceMember(ctx, token)
		if err != nil {
			id := uuid.Must(uuid.NewV7()).String()
			if errors.Is(err, identity.ErrUnauthenticated) || errors.Is(err, identity.ErrDenied) {
				return nil, authRejected(ctx, id, connect.CodeUnauthenticated, outcomeAuthenticationRequired, "invalid service token")
			}
			return nil, authRejected(ctx, id, connect.CodeUnavailable, outcomeStateUnavailable, "service token verification unavailable")
		}
		member, err := s.check(ctx, owner.Subject, owner.Organization)
		if err != nil {
			return nil, err
		}
		if member.Membership != owner.Membership {
			return nil, accessDenied()
		}
		return s.engine.ExecuteMember(ctx, member, token, req)
	}
	subject, err := s.subject(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	member, err := s.selected(ctx, subject, req.Header())
	if err != nil {
		return nil, err
	}
	return s.engine.ExecuteMember(ctx, member, "", req)
}
