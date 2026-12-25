// SPDX-License-Identifier: Apache-2.0

// Package relay changes an event of a third-party service into a notification
// on the devices of a user. A server opens a Relay, serves its Handler and calls
// Run for the background work. Several processes can share one database.
package relay

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/oss/delidev/internal/ratelimit"
	"github.com/delinoio/mono/oss/delidev/internal/store"
	"github.com/delinoio/mono/oss/delidev/proto/v1/delidevv1connect"
)

const (
	// inactiveAfter is how long the relay keeps a device without a contact. The
	// app contacts the relay at least once every 30 days.
	inactiveAfter   = 180 * 24 * time.Hour
	cleanupInterval = time.Hour
	// maxMessageBytes limits a request message after decompression.
	maxMessageBytes = 64 << 10
	healthTimeout   = 3 * time.Second
	// requestReadTimeout limits how long a caller can take to send a request.
	requestReadTimeout = 30 * time.Second
)

// Relay is one relay process.
type Relay struct {
	store         *store.Store
	log           *slog.Logger
	now           func() time.Time
	limits        Limits
	proxies       []netip.Prefix
	registrations *ratelimit.Limiter
	creations     *ratelimit.Limiter
}

// Open connects to the database and applies its migrations. Close the relay
// after use.
func Open(ctx context.Context, cfg Config) (*Relay, error) {
	r := &Relay{log: cfg.Logger, now: cfg.now, limits: DefaultLimits(), proxies: cfg.TrustedProxies}
	if r.log == nil {
		r.log = slog.New(slog.DiscardHandler)
	}
	if r.now == nil {
		r.now = time.Now
	}
	if cfg.Limits != nil {
		r.limits = *cfg.Limits
	}
	r.registrations = ratelimit.New(r.limits.Registrations, r.now)
	r.creations = ratelimit.New(r.limits.EndpointCreations, r.now)
	var err error
	if r.store, err = store.Open(ctx, cfg.DatabaseURL, r.now); err != nil {
		return nil, err
	}
	return r, nil
}

// Close closes the database connections. Call it after Run returned and the HTTP
// server stopped.
func (r *Relay) Close() { r.store.Close() }

// Handler serves the RelayService and the plain HTTP routes.
func (r *Relay) Handler() http.Handler {
	mux := http.NewServeMux()
	path, handler := delidevv1connect.NewRelayServiceHandler(&service{relay: r},
		connect.WithInterceptors(&authInterceptor{relay: r}),
		connect.WithReadMaxBytes(maxMessageBytes))
	mux.Handle(path, handler)
	mux.HandleFunc("GET /healthz", r.health)
	return r.accessLog(mux)
}

func (r *Relay) health(w http.ResponseWriter, req *http.Request) {
	ctx, cancel := context.WithTimeout(req.Context(), healthTimeout)
	defer cancel()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if err := r.store.Ping(ctx); err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok\n"))
}

// Run does the background work until the context is done.
func (r *Relay) Run(ctx context.Context) {
	ticker := time.NewTicker(cleanupInterval)
	defer ticker.Stop()
	for {
		r.cleanup(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *Relay) cleanup(ctx context.Context) {
	started := time.Now()
	deleted, err := r.store.DeleteInactive(ctx, r.now().Add(-inactiveAfter))
	for _, id := range deleted {
		r.logDeviceDeleted(ctx, id, deletedInactive)
	}
	if err != nil && ctx.Err() == nil {
		r.log.LogAttrs(ctx, slog.LevelError, "relay_cleanup_failed", errorAttr(err), slog.Duration("duration", time.Since(started)))
	}
}

// NewServer returns an HTTP server with the timeouts that the relay needs. It
// serves HTTP/1.1 and unencrypted HTTP/2, so put a reverse proxy with TLS in
// front of it. It has no read or write timeout, because a stream lasts for
// minutes; the handler limits each request itself.
func NewServer(handler http.Handler) *http.Server {
	server := &http.Server{
		Handler: handler, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		MaxHeaderBytes: 64 << 10, Protocols: new(http.Protocols),
	}
	server.Protocols.SetHTTP1(true)
	server.Protocols.SetUnencryptedHTTP2(true)
	return server
}
