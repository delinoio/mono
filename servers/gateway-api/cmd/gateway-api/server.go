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
	"github.com/delinoio/mono/oss-servers/gateway"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	v1 "github.com/delinoio/mono/protos/delino/gateway/v1"
	"github.com/delinoio/mono/protos/delino/gateway/v1/gatewayv1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/productaccess"
)

type server struct {
	directory accessDirectory
	control   *controlPlane
	engine    *gateway.Managed
	validator *logtojwt.Validator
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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if len(r.Header.Values("Delino-Acting-User")) != 0 || len(r.Header.Values("X-Delino-Gateway-Console")) != 0 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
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

func (s *server) subject(ctx context.Context, h http.Header) (string, error) {
	user, err := s.validator.Validate(ctx, bearer(h))
	if err != nil || user.MachineToMachine() {
		slog.WarnContext(ctx, "auth_rejected", "reason", "user_token_required")
		return "", connect.NewError(connect.CodeUnauthenticated, errors.New("user access token required"))
	}
	if !user.HasScope("gateway:manage") {
		slog.WarnContext(ctx, "auth_rejected", "reason", "scope")
		return "", connect.NewError(connect.CodePermissionDenied, errors.New("gateway:manage required"))
	}
	slog.InfoContext(ctx, "auth_accepted", "subject", user.Subject)
	if s.directory == nil && len(h.Values(productaccess.OrganizationHeader)) != 0 {
		return "", accessDenied()
	}
	return user.Subject, nil
}

// Execute is the only interface that also accepts a gateway-issued service
// token. CloudService and all other callers of authenticate need a Logto user.
func (s *server) Execute(ctx context.Context, req *connect.Request[v1.ExecuteRequest]) (*connect.Response[v1.ExecuteResponse], error) {
	if token := bearer(req.Header()); strings.HasPrefix(token, identity.ServiceTokenPrefix) {
		if s.directory != nil {
			owner, err := s.engine.ServiceMember(ctx, token)
			if err != nil {
				return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("invalid service token"))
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
		return s.engine.ExecuteService(ctx, token, req)
	}
	subject, err := s.subject(ctx, req.Header())
	if err != nil {
		return nil, err
	}
	if s.directory == nil {
		return s.engine.ExecuteAs(ctx, subject, req)
	}
	member, err := s.selected(ctx, subject, req.Header())
	if err != nil {
		return nil, err
	}
	return s.engine.ExecuteMember(ctx, member, "", req)
}
