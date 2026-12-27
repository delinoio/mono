// SPDX-License-Identifier: FSL-1.1-ALv2

// Package server builds the ownsand-api HTTP handler: the Connect handlers,
// `GET /healthz` and CORS for the console origins. The per-RPC log record is
// written by the API interceptors.
package server

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/delinoio/mono/servers/internal/cors"
)

// Mount is one Connect handler and its path prefix.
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

// NewHandler returns the root HTTP handler.
func NewHandler(opts Options) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	for _, m := range opts.Mounts {
		mux.Handle(m.Path, m.Handler)
	}
	// The relay reads Ownsand-Relay-Grant-Id from browser clients.
	return cors.Handler(opts.CORSOrigins, mux, "Ownsand-Relay-Grant-Id", "Delino-Key-Scope")
}
