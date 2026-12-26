// SPDX-License-Identifier: FSL-1.1-ALv2

// Package server builds the sandrun-api HTTP handler: the Connect handlers,
// the plain HTTP endpoints of later layers (webhooks), `GET /healthz` and
// CORS for the console origins. The per-RPC log record is written by the API
// interceptors.
package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Mount is one handler and its http.ServeMux pattern: the path prefix of a
// Connect service, or a method and path such as "POST /webhooks/github".
type Mount struct {
	Path    string
	Handler http.Handler
}

// Options configures NewHandler.
type Options struct {
	Logger *slog.Logger
	// CORSOrigins are the browser origins that may call the API.
	CORSOrigins []string
	Mounts      []Mount
}

// corsAllowedHeaders are the request headers that Connect and gRPC-Web
// need.
var corsAllowedHeaders = []string{
	"Authorization", "Content-Type", "Connect-Protocol-Version", "Connect-Timeout-Ms",
	"Connect-Content-Encoding", "Connect-Accept-Encoding", "Grpc-Timeout", "X-Grpc-Web",
	"X-User-Agent",
}

// corsExposedHeaders are the response headers that browser clients read.
var corsExposedHeaders = []string{
	"Grpc-Status", "Grpc-Message", "Grpc-Status-Details-Bin", "Connect-Content-Encoding",
	"Connect-Accept-Encoding",
}

// corsMaxAge is how long a browser may cache a preflight answer.
const corsMaxAge = 2 * time.Hour

// NewMux returns a mux that holds only the built-in routes (`GET /healthz`).
// Mount the extension routes with Handle so that a reserved or conflicting
// pattern is an error and not a panic.
func NewMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc(healthzPattern, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	return mux
}

// healthzPath and healthzPattern are the path and the ServeMux pattern of the
// built-in readiness route.
const (
	healthzPath    = "/healthz"
	healthzPattern = "GET " + healthzPath
)

// Handle registers a handler on mux. It returns an error, and leaves mux
// unchanged, when the pattern is invalid, conflicts with a pattern that mux
// already holds or would take precedence over the built-in `GET /healthz` and
// `HEAD /healthz` for any host. http.ServeMux reports the first two by panic;
// Handle recovers it. ServeMux does not always report the third as a
// conflict: a host-qualified pattern such as "GET example.com/healthz" or
// "example.com/" is more specific than the built-in route for its host, and
// "HEAD /healthz" is more specific than it for HEAD requests. Each silently
// displaces the readiness response, so Handle checks for it.
func Handle(mux *http.ServeMux, pattern string, h http.Handler) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("server: route %q cannot be registered: %v", pattern, rec)
		}
	}()
	if displaced := displacesHealthz(pattern, h); displaced != "" {
		scope := "every host"
		if host := patternHost(pattern); host != "" {
			scope = fmt.Sprintf("host %q", host)
		}
		return fmt.Errorf("server: route %q cannot be registered: it would take precedence over the built-in %s %s for %s",
			pattern, displaced, healthzPath, scope)
	}
	mux.Handle(pattern, h)
	return nil
}

// patternHost returns the host of a ServeMux pattern ("[METHOD ][HOST]/[PATH]")
// or "" when the pattern has none.
func patternHost(pattern string) string {
	rest := pattern
	if i := strings.IndexAny(rest, " \t"); i >= 0 {
		rest = strings.TrimLeft(rest[i+1:], " \t")
	}
	host, _, _ := strings.Cut(rest, "/")
	return host
}

// displacesHealthz returns the method (GET or HEAD) whose built-in readiness
// request the pattern would take over, or "" when it takes over none. It
// registers the pattern on a throwaway mux that also holds the built-in route
// and asks which pattern serves the readiness request for the pattern's host,
// which is empty for a pattern without one. An invalid pattern and a pattern
// that conflicts with the built-in route panic in mux.Handle, which Handle
// recovers.
func displacesHealthz(pattern string, h http.Handler) string {
	host := patternHost(pattern)
	probe := NewMux()
	probe.Handle(pattern, h)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		req := &http.Request{Method: method, Host: host, URL: &url.URL{Path: healthzPath}}
		if _, matched := probe.Handler(req); matched != healthzPattern {
			return method
		}
	}
	return ""
}

// NewHandler returns the root HTTP handler. It panics when a mount pattern is
// invalid or conflicts; validate the mounts with Handle first when they come
// from outside this package.
func NewHandler(opts Options) http.Handler {
	mux := NewMux()
	for _, m := range opts.Mounts {
		mux.Handle(m.Path, m.Handler)
	}
	return cors(opts.CORSOrigins, mux)
}

// cors answers preflight requests and adds the CORS headers for allowed
// origins. Requests from other origins get no CORS headers, so browsers
// block them.
func cors(origins []string, next http.Handler) http.Handler {
	allowHeaders := strings.Join(corsAllowedHeaders, ", ")
	exposeHeaders := strings.Join(corsExposedHeaders, ", ")
	maxAge := strconv.Itoa(int(corsMaxAge / time.Second))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The response depends on Origin for every request, so caches must key on it
		// even when this request gets no CORS headers. Add keeps handler Vary tokens.
		w.Header().Add("Vary", "Origin")
		origin := r.Header.Get("Origin")
		if origin == "" || !slices.Contains(origins, origin) {
			if r.Method == http.MethodOptions && origin != "" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Expose-Headers", exposeHeaders)
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			h.Set("Access-Control-Allow-Methods", "GET, POST")
			h.Set("Access-Control-Allow-Headers", allowHeaders)
			h.Set("Access-Control-Max-Age", maxAge)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
