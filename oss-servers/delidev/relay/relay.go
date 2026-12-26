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
	"sync"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/oss-servers/delidev/internal/push"
	"github.com/delinoio/mono/oss-servers/delidev/internal/ratelimit"
	"github.com/delinoio/mono/oss-servers/delidev/internal/store"
	"github.com/delinoio/mono/protos/delino/delidev/v1/delidevv1connect"
)

const (
	// inactiveAfter is how long the relay keeps a device without a contact. The
	// app contacts the relay at least once every 30 days.
	inactiveAfter   = 180 * 24 * time.Hour
	cleanupInterval = time.Hour
	expireInterval  = time.Minute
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
	events        *ratelimit.Limiter
	hub           *hub
	bus           *bus
	pushes        *push.Queue
	keepalive     time.Duration
	writeTime     time.Duration
	streamTime    time.Duration
	streamJitter  time.Duration
}

// Open connects to the database and applies its migrations. Close the relay
// after use.
func Open(ctx context.Context, cfg Config) (*Relay, error) {
	r := &Relay{log: cfg.Logger, now: cfg.now, limits: DefaultLimits(), proxies: cfg.TrustedProxies, keepalive: cfg.keepalive, streamTime: cfg.streamTime, streamJitter: streamJitter}
	if r.log == nil {
		r.log = slog.New(slog.DiscardHandler)
	}
	if r.now == nil {
		r.now = time.Now
	}
	if cfg.Limits != nil {
		r.limits = *cfg.Limits
	}
	if r.keepalive == 0 {
		r.keepalive = keepaliveInterval
	}
	if r.writeTime = cfg.writeTime; r.writeTime == 0 {
		r.writeTime = writeTimeout
	}
	if r.streamTime == 0 {
		r.streamTime = streamMin
	}
	r.registrations = ratelimit.New(r.limits.Registrations, r.now)
	r.creations = ratelimit.New(r.limits.EndpointCreations, r.now)
	r.events = ratelimit.New(r.limits.Events, r.now)
	r.hub = newHub(r.now)
	senders, err := newSenders(cfg, r.now)
	if err != nil {
		return nil, err
	}
	r.pushes = push.NewQueue(senders, r.now, r.pushed)
	if r.bus, err = newBus(r); err != nil {
		return nil, err
	}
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
	mux.HandleFunc("POST "+hookPrefix+"{secret}", r.webhook)
	mux.HandleFunc("GET "+string(routeHealth), r.health)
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

// Run does the background work until the context is done. It sends the pushes and
// the check requests, and connects the streams of all processes.
func (r *Relay) Run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { r.bus.run(ctx) })
	wg.Go(func() { r.bus.listen(ctx) })
	wg.Go(func() { r.pushes.Run(ctx) })
	wg.Go(func() { every(ctx, checkInterval, r.requestChecks) })
	wg.Go(func() { every(ctx, expireInterval, r.expire) })
	wg.Go(func() { every(ctx, cleanupInterval, r.cleanup) })
}

// every calls run now and after each interval until the context is done.
func every(ctx context.Context, interval time.Duration, run func(context.Context)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		run(ctx)
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

// expire forgets the event keys and the held events whose time is over.
func (r *Relay) expire(ctx context.Context) {
	r.hub.expire()
	if err := r.store.DeleteExpiredKeys(ctx); err != nil && ctx.Err() == nil {
		r.log.LogAttrs(ctx, slog.LevelError, "relay_expire_failed", errorAttr(err))
	}
}

func (r *Relay) cleanup(ctx context.Context) {
	started := time.Now()
	deleted, err := r.store.DeleteInactive(ctx, r.now().Add(-inactiveAfter))
	for _, id := range deleted {
		r.deviceDeleted(ctx, id, deletedInactive)
	}
	if err != nil && ctx.Err() == nil {
		r.log.LogAttrs(ctx, slog.LevelError, "relay_cleanup_failed", errorAttr(err), slog.Duration("duration", time.Since(started)))
	}
}

// deviceDeleted ends the stream of a deleted device in every process.
func (r *Relay) deviceDeleted(ctx context.Context, id string, reason deleteReason) {
	r.bus.removed(id)
	r.log.LogAttrs(ctx, slog.LevelInfo, "relay_device_deleted", slog.String("device_id", id), slog.Any("reason", reason))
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
