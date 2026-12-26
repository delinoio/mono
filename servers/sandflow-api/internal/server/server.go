// SPDX-License-Identifier: FSL-1.1-ALv2

// Package server serves health checks and browser RPCs.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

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

func NewHandler(origins []string, rpc http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	if rpc != nil {
		mux.Handle("/", rpc)
	}
	return cors(origins, mux)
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

// Run binds both listeners before accepting traffic. Metrics never share
// the public mux. An unexpected listener failure shuts down both servers.
func Run(ctx context.Context, addr, metricsAddr string, handler, metrics http.Handler) error {
	var lc net.ListenConfig
	public, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	defer public.Close()
	var private net.Listener
	if metricsAddr != "" {
		private, err = lc.Listen(ctx, "tcp", metricsAddr)
		if err != nil {
			return err
		}
		defer private.Close()
	}
	return serve(ctx, public, private, handler, metrics)
}

func serve(ctx context.Context, public, private net.Listener, handler, metrics http.Handler) error {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	stopped := make(chan error, 2)
	var servers []*http.Server
	start := func(l net.Listener, h http.Handler) {
		srv := &http.Server{Handler: h, Protocols: &protocols, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
		servers = append(servers, srv)
		go func() { stopped <- srv.Serve(l) }()
	}
	start(public, handler)
	if private != nil {
		start(private, metrics)
	}
	slog.Info("server_started", "addr", public.Addr().String(), "metrics_enabled", private != nil)
	var err error
	select {
	case <-ctx.Done():
	case err = <-stopped:
	}
	drain, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, srv := range servers {
		if e := srv.Shutdown(drain); e != nil {
			err = errors.Join(err, e, srv.Close())
		}
	}
	return err
}
