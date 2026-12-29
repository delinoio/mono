// SPDX-License-Identifier: FSL-1.1-ALv2

// Package api serves owner-scoped SandFlow requests.
package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/go/uuidv7"
	rpc "github.com/delinoio/mono/protos/delino/sandflow/v1/sandflowv1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/internal/usage"
	"github.com/delinoio/mono/servers/sandflow-api/internal/db"
)

const Audience = "https://sandflow.api.delino.io"

const (
	rejectMissingBearer    logtojwt.RejectReason = "missing_bearer"
	rejectActingUserHeader logtojwt.RejectReason = "acting_user_header"
	rejectInvalidToken     logtojwt.RejectReason = "invalid_token"
	rejectMachineToken     logtojwt.RejectReason = "machine_token"
	rejectMissingScope     logtojwt.RejectReason = "missing_scope"
	rejectJWKSUnavailable  logtojwt.RejectReason = "jwks_unavailable"
	rejectJWKSWaitEnded    logtojwt.RejectReason = "jwks_wait_interrupted"
)

var sqlstatePattern = regexp.MustCompile(`^[A-Z0-9]{5}$`)

type Service struct {
	Billing  *usage.Client
	Archive  RunArchive
	Access   Directory
	DB       *db.DB
	Profiles *Profiles
}

type ownerKey struct{}
type requestLoggerKey struct{}

func owner(ctx context.Context) string { return ctx.Value(ownerKey{}).(string) }

type validator interface {
	Validate(context.Context, string) (logtojwt.Token, error)
}

func validationRejectReason(ctx context.Context, err error) logtojwt.RejectReason {
	var invalidToken *logtojwt.InvalidTokenError
	if errors.As(err, &invalidToken) && invalidToken != nil {
		if invalidToken.KeySetLoadFailed() {
			return rejectJWKSUnavailable
		}
		if ctxErr := ctx.Err(); invalidToken.Reason == logtojwt.RejectUnknownKey && ctxErr != nil && errors.Is(invalidToken, ctxErr) {
			return rejectJWKSWaitEnded
		}
		switch invalidToken.Reason {
		case logtojwt.RejectMalformed, logtojwt.RejectTokenType, logtojwt.RejectUnknownKey, logtojwt.RejectSignature, logtojwt.RejectClaims:
			return invalidToken.Reason
		}
	}
	return rejectInvalidToken
}

func (s *Service) Handler(v validator) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(rpc.NewWorkflowServiceHandler(s, connect.WithReadMaxBytes(512<<10), connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (res connect.AnyResponse, err error) {
			id, err := uuidv7.NewString()
			if err != nil {
				return nil, internal()
			}
			logger := slog.Default().With("procedure", req.Spec().Procedure, "request_id", id)
			defer func() {
				status := "ok"
				if err != nil {
					status = connect.CodeOf(err).String()
				}
				logger.InfoContext(ctx, "sandflow_request", "status", status)
			}()
			reject := func(reason logtojwt.RejectReason, message string) (connect.AnyResponse, error) {
				logger.InfoContext(ctx, "sandflow_auth_rejected", "resource", Audience, "reason", string(reason))
				return nil, rpcError(connect.CodeUnauthenticated, message)
			}
			hdr := req.Header()
			scheme, bearer, ok := strings.Cut(hdr.Get("Authorization"), " ")
			if !ok || !strings.EqualFold(scheme, "Bearer") || len(hdr.Values("Authorization")) != 1 {
				return reject(rejectMissingBearer, "a user access token is required")
			}
			if len(hdr.Values("Delino-Acting-User")) != 0 {
				return reject(rejectActingUserHeader, "a user access token is required")
			}
			token, err := v.Validate(ctx, bearer)
			const invalidUserToken = "invalid user access token"
			switch {
			case err != nil:
				return reject(validationRejectReason(ctx, err), invalidUserToken)
			case token.Subject == "":
				return reject(logtojwt.RejectClaims, invalidUserToken)
			case token.MachineToMachine():
				return reject(rejectMachineToken, invalidUserToken)
			}
			logger = logger.With("user_id", token.Subject)
			if !token.HasScope("sandflow:use") {
				return reject(rejectMissingScope, invalidUserToken)
			}
			grant, err := s.authorize(ctx, token.Subject, hdr.Values(productaccess.OrganizationHeader))
			if err != nil {
				return nil, err
			}
			ctx = context.WithValue(ctx, grantKey{}, grant)
			ctx = context.WithValue(ctx, requestLoggerKey{}, logger)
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
					// Error text can include private values from the request or database.
					fields := []any{"error_type", fmt.Sprintf("%T", err)}
					var pg *pgconn.PgError
					if errors.As(err, &pg) && pg != nil && sqlstatePattern.MatchString(pg.Code) {
						fields = append(fields, "sqlstate", pg.Code)
					}
					logger.ErrorContext(ctx, "sandflow_rpc_failed", fields...)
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
