// SPDX-License-Identifier: FSL-1.1-ALv2

// Package api serves owner-scoped SandFlow requests.
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"

	"github.com/delinoio/mono/go/uuidv7"
	rpc "github.com/delinoio/mono/protos/delino/sandflow/v1/sandflowv1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/usage"
	"github.com/delinoio/mono/servers/sandflow-api/internal/db"
)

const Audience = "https://sandflow.api.delino.io"

type Service struct {
	Billing  *usage.Client
	Archive  RunArchive
	Access   Directory
	DB       *db.DB
	Profiles *Profiles
}

type ownerKey struct{}

func owner(ctx context.Context) string { return ctx.Value(ownerKey{}).(string) }

type validator interface {
	Validate(context.Context, string) (logtojwt.Token, error)
}

func (s *Service) Handler(v validator) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(rpc.NewWorkflowServiceHandler(s, connect.WithReadMaxBytes(512<<10), connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (res connect.AnyResponse, err error) {
			id, err := uuidv7.NewString()
			if err != nil {
				return nil, internal()
			}
			defer func() {
				status := "ok"
				if err != nil {
					status = connect.CodeOf(err).String()
				}
				slog.InfoContext(ctx, "sandflow_request", "procedure", req.Spec().Procedure, "request_id", id, "status", status)
			}()
			hdr := req.Header()
			scheme, bearer, ok := strings.Cut(hdr.Get("Authorization"), " ")
			if !ok || !strings.EqualFold(scheme, "Bearer") || len(hdr.Values("Authorization")) != 1 || len(hdr.Values("Delino-Acting-User")) != 0 {
				return nil, rpcError(connect.CodeUnauthenticated, "a user access token is required")
			}
			token, err := v.Validate(ctx, bearer)
			if err != nil || token.Subject == "" || token.MachineToMachine() || !token.HasScope("sandflow:use") {
				return nil, rpcError(connect.CodeUnauthenticated, "invalid user access token")
			}
			grant, err := s.authorize(ctx, token.Subject, hdr.Values(productaccess.OrganizationHeader))
			if err != nil {
				return nil, err
			}
			ctx = context.WithValue(ctx, grantKey{}, grant)
			res, err = next(context.WithValue(ctx, ownerKey{}, token.Subject), req)
			if err != nil {
				var public *connect.Error
				switch {
				case errors.As(err, &public):
					return nil, public
				case errors.Is(err, pgx.ErrNoRows):
					return nil, rpcError(connect.CodeNotFound, "resource not found")
				case errors.Is(err, context.Canceled):
					return nil, rpcError(connect.CodeCanceled, "request canceled")
				case errors.Is(err, context.DeadlineExceeded):
					return nil, rpcError(connect.CodeDeadlineExceeded, "deadline exceeded")
				default:
					slog.ErrorContext(ctx, "sandflow_rpc_failed", "request_id", id)
					return nil, internal()
				}
			}
			return res, nil
		}
	}))))
	return mux
}

func rpcError(code connect.Code, message string) error {
	return connect.NewError(code, errors.New(message))
}

func internal() error {
	return rpcError(connect.CodeInternal, "SandFlow could not process this request")
}

func invalid(message string) error { return rpcError(connect.CodeInvalidArgument, message) }

func validID(id string) bool { _, err := uuidv7.Parse(id); return err == nil }

func validText(s string, limit int) bool { return len(s) <= limit && !strings.ContainsRune(s, 0) }

func after(now time.Time, seconds uint32) *time.Time {
	if seconds == 0 {
		return nil
	}
	due := now.Add(time.Duration(seconds) * time.Second)
	return &due
}
