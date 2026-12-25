// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/delinoio/mono/oss/delidev/proto/v1/delidevv1connect"
)

// deleteReason says why the relay deleted a device.
type deleteReason string

const (
	deletedByDevice deleteReason = "device_request"
	deletedInactive deleteReason = "inactive"
)

func (r *Relay) logDeviceDeleted(ctx context.Context, id string, reason deleteReason) {
	r.log.LogAttrs(ctx, slog.LevelInfo, "relay_device_deleted", slog.String("device_id", id), slog.Any("reason", reason))
}

// errorClass is the part of an unexpected error that the log contains. The text
// of an error can contain request data, so the relay never logs it.
type errorClass string

const (
	errorCanceled errorClass = "canceled"
	errorDeadline errorClass = "deadline_exceeded"
	errorDatabase errorClass = "database"
	errorInternal errorClass = "internal"
)

// errorAttr describes an unexpected error. A PostgreSQL error adds its code.
func errorAttr(err error) slog.Attr {
	class := errorInternal
	var pgErr *pgconn.PgError
	var connectErr *pgconn.ConnectError
	switch {
	case errors.Is(err, context.Canceled):
		class = errorCanceled
	case errors.Is(err, context.DeadlineExceeded):
		class = errorDeadline
	case errors.As(err, &pgErr):
		return slog.Group("error", slog.Any("class", errorDatabase), slog.String("sqlstate", pgErr.Code))
	case errors.As(err, &connectErr):
		class = errorDatabase
	}
	return slog.Group("error", slog.Any("class", class))
}

// route is the fixed name of a request path in the access log. A path can
// contain an endpoint secret, so the log never contains the path itself.
type route string

const (
	routeHealth  route = "/healthz"
	routeUnknown route = "unknown"
)

// procedures are the RPC paths. They contain no secret.
var procedures = map[string]bool{
	delidevv1connect.RelayServiceRegisterDeviceProcedure:      true,
	delidevv1connect.RelayServiceUpdatePushTokenProcedure:     true,
	delidevv1connect.RelayServiceDeleteDeviceProcedure:        true,
	delidevv1connect.RelayServiceCreateEndpointProcedure:      true,
	delidevv1connect.RelayServiceSubscribeEndpointProcedure:   true,
	delidevv1connect.RelayServiceUnsubscribeEndpointProcedure: true,
	delidevv1connect.RelayServiceDeleteEndpointProcedure:      true,
	delidevv1connect.RelayServiceWatchEventsProcedure:         true,
}

func routeOf(path string) route {
	switch {
	case procedures[path]:
		return route(path)
	case path == string(routeHealth):
		return routeHealth
	default:
		return routeUnknown
	}
}

// requestLog collects what the handlers learn about a request.
type requestLog struct {
	attrs []slog.Attr
	// controller changes the deadlines of the connection.
	controller *http.ResponseController
}

type requestLogKey struct{}

// annotate adds an attribute to the access log record of the request.
func annotate(ctx context.Context, attrs ...slog.Attr) {
	if l, ok := ctx.Value(requestLogKey{}).(*requestLog); ok {
		l.attrs = append(l.attrs, attrs...)
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// Flush lets Connect stream messages.
func (w *statusWriter) Flush() {
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController reach the connection.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// accessLog writes one record for each request. Successful health checks have the
// debug level, because a proxy sends them all the time.
func (r *Relay) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		started := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		l := &requestLog{controller: http.NewResponseController(w)}
		// The server has no read timeout, because it would also end the streams.
		// A connection without deadlines, as in some tests, reports an error.
		_ = l.controller.SetReadDeadline(started.Add(requestReadTimeout))
		ctx := context.WithValue(req.Context(), requestLogKey{}, l)
		defer func() {
			name := routeOf(req.URL.Path)
			level := slog.LevelInfo
			if name == routeHealth && sw.status == http.StatusOK {
				level = slog.LevelDebug
			}
			r.log.LogAttrs(ctx, level, "relay_request", append([]slog.Attr{
				slog.Any("route", name), slog.Int("status", sw.status), slog.Duration("duration", time.Since(started)),
			}, l.attrs...)...)
		}()
		next.ServeHTTP(sw, req.WithContext(ctx))
	})
}
