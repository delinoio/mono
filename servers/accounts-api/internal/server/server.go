// SPDX-License-Identifier: FSL-1.1-ALv2

// Package server builds the accounts-api HTTP handler.
package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/delinoio/mono/servers/internal/statusrecorder"
)

// maxOptionsBodyBytes bounds the body read for a server-wide "OPTIONS *"
// request, matching net/http's built-in handler.
const maxOptionsBodyBytes = 4 << 10

// Mount is one handler and its path prefix, such as a Connect service.
type Mount struct {
	Path    string
	Handler http.Handler
}

// Option configures NewHandler.
type Option func(*handlerOptions)

type handlerOptions struct {
	mounts      []Mount
	corsOrigins []string
}

// WithMounts adds handlers under their path prefixes.
func WithMounts(mounts ...Mount) Option {
	return func(o *handlerOptions) { o.mounts = append(o.mounts, mounts...) }
}

// WithCORSOrigins sets the browser origins that may call the API. Without it
// no origin gets CORS headers.
func WithCORSOrigins(origins []string) Option {
	return func(o *handlerOptions) { o.corsOrigins = append([]string(nil), origins...) }
}

// NewHandler returns the root HTTP handler with request logging applied. It
// serves `GET /healthz` and the mounted handlers, behind the CORS handling
// for the configured origins.
//
// The handler answers a server-wide "OPTIONS *" request itself, inside the
// request logger. net/http answers that request before it consults the
// configured Handler unless http.Server.DisableGeneralOptionsHandler is set, so
// the production server must set it (see newServer in cmd/accounts-api);
// otherwise the request is neither routed here nor logged, a later 417 on the
// same connection is not logged by the request head observer, and the
// duration_ms of later http_request_rejected records on that connection is
// measured from the "OPTIONS *" request.
func NewHandler(logger *slog.Logger, opts ...Option) http.Handler {
	var o handlerOptions
	for _, opt := range opts {
		opt(&o)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz(logger))
	for _, m := range o.mounts {
		mux.Handle(m.Path, m.Handler)
	}
	return logRequests(logger, withGeneralOptions(cors(o.corsOrigins, mux)))
}

// withGeneralOptions answers "OPTIONS *" and passes every other request to
// next. It reproduces net/http's built-in handler: 200 with Content-Length 0 and Vary: Origin,
// reading at most maxOptionsBodyBytes of request body.
func withGeneralOptions(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodOptions || r.RequestURI != "*" {
			next.ServeHTTP(w, r)
			return
		}
		// The response skips the cors middleware, so it adds the Vary token
		// that every response carries (see the HTTP contract).
		w.Header().Add("Vary", "Origin")
		w.Header().Set("Content-Length", "0")
		if r.ContentLength != 0 {
			// http.MaxBytesReader tells the server to close the connection
			// after an oversized body through an unexported method of the
			// ResponseWriter that net/http created. Wrappers such as
			// statusrecorder.Recorder only embed the http.ResponseWriter
			// interface and do not promote that method, so the reader must be
			// given the unwrapped writer or the connection would be kept alive.
			body := http.MaxBytesReader(unwrapResponseWriter(w), r.Body, maxOptionsBodyBytes)
			_, _ = io.Copy(io.Discard, body)
		}
	})
}

// unwrapResponseWriter returns the innermost writer reachable through Unwrap
// methods, which is the one net/http created for the request.
func unwrapResponseWriter(w http.ResponseWriter) http.ResponseWriter {
	for {
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return w
		}
		w = u.Unwrap()
	}
}

type healthResponse struct {
	Status string `json:"status"`
}

func handleHealthz(logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		if err := json.NewEncoder(w).Encode(healthResponse{Status: "ok"}); err != nil {
			logger.WarnContext(r.Context(), "health_response_write_failed", slog.Any("error", err))
		}
	}
}

func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		// Tell the connection observer that net/http dispatched a request, so it
		// can tell it from one that net/http rejects before the handler.
		if obs := observerFrom(r.Context()); obs != nil {
			obs.handlerStarted()
			defer obs.handlerFinished()
		}
		recorder := statusrecorder.New(w)
		// net/http reports a HEAD body write as successful but never sends
		// the bytes, so the log must not count them as transmitted.
		head := r.Method == http.MethodHead
		// The record is written from a defer so a panicking handler is logged
		// too. The panic is deliberately not recovered here: net/http keeps its
		// connection-level recovery (including http.ErrAbortHandler handling)
		// and the client sees the aborted connection.
		returned := false
		defer func() {
			status := recorder.Status()
			if !returned && !recorder.WroteHeader() && !recorder.Hijacked() {
				// The handler did not return and nothing was committed, so
				// net/http will not send a response; record it as a failure.
				// A hijacked connection is excluded: net/http sends no response
				// for it, and the handler may have written its own, so a 500
				// would be a status the recorder cannot know.
				status = http.StatusInternalServerError
			}
			bytes := recorder.Bytes()
			if head {
				bytes = 0
			}
			var attrs []slog.Attr
			if recorder.Hijacked() {
				attrs = append(attrs, slog.Bool("hijacked", true))
			}
			logRequest(r.Context(), logger, r.Method, r.URL.Path, status, time.Since(start), bytes, attrs...)
		}()
		next.ServeHTTP(recorder, r)
		returned = true
	})
}

// logRequest writes the http_request record. It is the only place that defines
// the record shape, shared by the request logger and by the observer that logs
// requests net/http rejects before the handler runs. extra attributes follow
// the fixed fields; the request logger uses them only for a hijacked
// connection, so the record of every other request keeps its shape.
func logRequest(ctx context.Context, logger *slog.Logger, method, path string, status int, duration time.Duration, bytes int, extra ...slog.Attr) {
	attrs := []slog.Attr{
		slog.String("method", method),
		slog.String("path", path),
		slog.Int("status", status),
		slog.Int64("duration_ms", duration.Milliseconds()),
		slog.Int("bytes", bytes),
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "http_request", append(attrs, extra...)...)
}
