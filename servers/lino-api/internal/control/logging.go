// SPDX-License-Identifier: FSL-1.1-ALv2

package control

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	v1 "github.com/delinoio/mono/protos/delino/lino/v1"
	"github.com/delinoio/mono/protos/delino/lino/v1/linov1connect"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/lino-api/internal/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// APIResource is the Logto audience for Lino user access tokens.
const APIResource = "https://lino.api.delino.io"

const (
	rejectMissingToken     logtojwt.RejectReason = "missing_token"
	rejectInvalidSubject   logtojwt.RejectReason = "invalid_subject"
	rejectMachineToken     logtojwt.RejectReason = "machine_token"
	rejectActingUserHeader logtojwt.RejectReason = "acting_user_header"
	rejectShareRestriction logtojwt.RejectReason = "share_restriction"
	rejectMissingScope     logtojwt.RejectReason = "missing_scope"
)

func tokenRejectionReason(err error) logtojwt.RejectReason {
	if invalid, ok := errors.AsType[*logtojwt.InvalidTokenError](err); ok {
		switch invalid.Reason {
		case logtojwt.RejectMalformed, logtojwt.RejectTokenType, logtojwt.RejectUnknownKey, logtojwt.RejectSignature, logtojwt.RejectClaims:
			return invalid.Reason
		}
	}
	return logtojwt.RejectMalformed
}

func logAuthRejection(ctx context.Context, path string, reason logtojwt.RejectReason, userID string) {
	// Authentication runs before Connect routing, so the URL path may be arbitrary.
	const prefix = "/" + linov1connect.LinoServiceName + "/"
	procedure := "unknown"
	if name, ok := strings.CutPrefix(path, prefix); ok {
		methods := v1.File_delino_lino_v1_lino_proto.Services().ByName("LinoService").Methods()
		if method := methods.ByName(protoreflect.Name(name)); method != nil {
			procedure = prefix + string(method.Name())
		}
	}
	attrs := []slog.Attr{slog.String("procedure", procedure), slog.String("api_resource", APIResource), slog.String("reason", string(reason))}
	if userID != "" {
		attrs = append(attrs, slog.String("user_id", userID))
	}
	slog.LogAttrs(ctx, slog.LevelInfo, "auth_rejected", attrs...)
}

type rpcFailureClass string

const (
	rpcDatabase    rpcFailureClass = "database"
	rpcDeadline    rpcFailureClass = "deadline"
	rpcStateDecode rpcFailureClass = "state_decode"
	rpcOther       rpcFailureClass = "other"
)

func logRPCFailure(ctx context.Context, procedure string, err error) {
	pgErr, postgres := errors.AsType[*pgconn.PgError](err)
	_, stateDecode := errors.AsType[stateDecodeError](err)
	_, dbOperation := errors.AsType[db.OperationError](err)
	_, dbConnection := errors.AsType[*pgconn.ConnectError](err)
	_, dbScan := errors.AsType[pgx.ScanArgError](err)
	class := rpcOther
	switch {
	case errors.Is(err, context.DeadlineExceeded), pgconn.Timeout(err):
		class = rpcDeadline
	case stateDecode:
		class = rpcStateDecode
	case dbOperation, postgres, dbConnection, dbScan, errors.Is(err, pgx.ErrNoRows), errors.Is(err, pgx.ErrTxClosed), errors.Is(err, pgx.ErrTxCommitRollback):
		class = rpcDatabase
	}
	attrs := []slog.Attr{slog.String("procedure", procedure), slog.String("class", string(class))}
	if postgres && len(pgErr.Code) == 5 && !strings.ContainsFunc(pgErr.Code, func(c rune) bool {
		return (c < '0' || c > '9') && (c < 'A' || c > 'Z')
	}) {
		attrs = append(attrs, slog.String("sqlstate", pgErr.Code))
	}
	slog.LogAttrs(ctx, slog.LevelError, "lino_rpc_failed", attrs...)
}
