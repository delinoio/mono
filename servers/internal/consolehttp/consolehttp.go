// SPDX-License-Identifier: FSL-1.1-ALv2

// Package consolehttp serves the health check and the browser RPCs of a
// console API that takes the selected organization in a request header, and
// runs its public and metrics listeners.
package consolehttp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/delinoio/mono/servers/internal/cors"
	"github.com/delinoio/mono/servers/internal/productaccess"
)

// NewHandler serves `GET /healthz` and gives every other request to rpc, which
// can be nil. It answers the browser requests of origins with CORS headers and
// accepts the organization header of the console.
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
	return cors.Handler(origins, mux, productaccess.OrganizationHeader)
}

// Run binds both listeners before accepting traffic. Metrics never share
// the public mux. An unexpected listener failure shuts down both servers.
func Run(ctx context.Context, addr, metricsAddr string, handler, metrics http.Handler) error {
	return RunWithHTTP2(ctx, addr, metricsAddr, handler, metrics, nil)
}

// RunWithHTTP2 sets the HTTP/2 configuration on the public listener.
func RunWithHTTP2(ctx context.Context, addr, metricsAddr string, handler, metrics http.Handler, http2 *http.HTTP2Config) error {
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
	return serve(ctx, public, private, handler, metrics, http2)
}

func serve(ctx context.Context, public, private net.Listener, handler, metrics http.Handler, http2 *http.HTTP2Config) error {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	stopped := make(chan error, 2)
	var servers []*http.Server
	start := func(l net.Listener, h http.Handler, h2 *http.HTTP2Config) {
		srv := &http.Server{Handler: h, Protocols: &protocols, HTTP2: h2, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
		servers = append(servers, srv)
		go func() { stopped <- srv.Serve(l) }()
	}
	start(public, handler, http2)
	if private != nil {
		start(private, metrics, nil)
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
