package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/gateway/protos/delino-gateway/v1/gatewayv1connect"
	"github.com/delinoio/gateway/servers/delino-gateway/hybrid"
	"github.com/delinoio/gateway/servers/delino-gateway/identity"
	"github.com/delinoio/gateway/servers/delino-gateway/monitor"
	"github.com/delinoio/gateway/servers/delino-gateway/store"
)

func database(ctx context.Context) (*gateway, error) {
	key, err := base64.StdEncoding.DecodeString(os.Getenv("DELINO_GATEWAY_MASTER_KEY"))
	if err != nil || len(key) != 32 {
		return nil, errors.New("DELINO_GATEWAY_MASTER_KEY must encode 32 bytes")
	}
	db, err := store.Open[state](ctx, os.Getenv("DELINO_GATEWAY_DATABASE_URL"), "delino-gateway", key)
	if err != nil {
		return nil, err
	}
	return &gateway{db: db, key: key, requestTTL: 30 * 24 * time.Hour, auditTTL: 365 * 24 * time.Hour, usageTTL: 365 * 24 * time.Hour, idempotencyTTL: 24 * time.Hour}, nil
}

func Bootstrap(ctx context.Context, email, password string) (any, error) {
	g, err := database(ctx)
	if err != nil {
		return nil, err
	}
	defer g.db.Close()
	var session identity.Session
	var failure error
	err = g.db.Update(ctx, func(s *state) error {
		now := time.Now().UTC()
		session, failure = s.Identity.Bootstrap(email, password, now)
		outcome := "success"
		if failure != nil {
			outcome = "denied"
		}
		s.Audit = append(s.Audit, audit{At: now, ID: newID(), Actor: session.Actor, Workspace: session.Workspace, Action: "bootstrap", Outcome: outcome})
		return nil
	})
	if err != nil {
		return nil, errors.New("bootstrap transaction failed")
	}
	if failure != nil {
		return nil, failure
	}
	return session, nil
}

func (g *gateway) configureServer(ctx context.Context) error {
	for name, dest := range map[string]*time.Duration{"DELINO_GATEWAY_REQUEST_TTL": &g.requestTTL, "DELINO_GATEWAY_USAGE_TTL": &g.usageTTL, "DELINO_GATEWAY_AUDIT_TTL": &g.auditTTL, "DELINO_GATEWAY_IDEMPOTENCY_TTL": &g.idempotencyTTL} {
		if val, ok := os.LookupEnv(name); ok {
			d, err := time.ParseDuration(val)
			if err != nil || d <= 0 {
				return errors.New("invalid " + name)
			}
			*dest = d
		}
	}
	if raw, ok := os.LookupEnv("DELINO_GATEWAY_OPENAI_BILLING"); ok {
		var err error
		g.billing, err = billingSources(raw, g.usageTTL)
		if err != nil {
			return errors.New("invalid DELINO_GATEWAY_OPENAI_BILLING")
		}
	}
	g.stopAttempts = 1
	if v, ok := os.LookupEnv("DELINO_GATEWAY_STOP_ATTEMPTS"); ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 20 {
			return errors.New("invalid DELINO_GATEWAY_STOP_ATTEMPTS")
		}
		g.stopAttempts = n
	}
	if raw, ok := os.LookupEnv("DELINO_GATEWAY_HYBRID"); ok {
		var cfg hybrid.Config
		if decode([]byte(raw), &cfg) != nil {
			return hybrid.ErrConfig
		}
		cfg.Token = os.Getenv("DELINO_GATEWAY_HYBRID_TOKEN")
		cfg.SigningKey, _ = base64.StdEncoding.DecodeString(os.Getenv("DELINO_GATEWAY_HYBRID_SIGNING_KEY"))
		client, err := hybrid.New(cfg)
		if err != nil {
			return err
		}
		g.cloud = client
	}
	issuer, client := os.Getenv("DELINO_GATEWAY_OIDC_ISSUER"), os.Getenv("DELINO_GATEWAY_OIDC_CLIENT_ID")
	if issuer != "" || client != "" {
		var err error
		g.oidc, err = identity.NewVerifier(ctx, issuer, client)
		if err != nil {
			return errors.New("OIDC configuration unavailable")
		}
	}
	return nil
}

func (g *gateway) handler(console http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle(gatewayv1connect.NewManagementServiceHandler(g, connect.WithReadMaxBytes(16<<20)))
	for _, path := range []string{"/v1/", "/v1beta/", "/api/v1/"} {
		mux.HandleFunc(path, g.infer)
	}
	mux.HandleFunc("GET /livez", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		err := g.db.View(r.Context(), func(s *state) error {
			if g.cloud != nil && !g.cloud.Allowed(&s.Hybrid, time.Now()) {
				return errDenied
			}
			return nil
		})
		if err != nil {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	})
	mux.Handle("GET /metrics", monitor.Metrics())
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		var result any
		if g.db.View(r.Context(), func(s *state) error { result = s.Monitor.Public(time.Now()); return nil }) != nil {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
	mux.Handle("/", console)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func Serve(ctx context.Context, console http.Handler) error {
	addr := os.Getenv("DELINO_GATEWAY_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	g, err := database(ctx)
	if err != nil {
		return err
	}
	defer g.db.Close()
	if err = g.configureServer(ctx); err != nil {
		return err
	}
	shutdown, err := monitor.Init(ctx)
	if err != nil {
		return errors.New("could not start telemetry")
	}
	defer shutdown(context.Background())
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := http.Server{Handler: g.handler(console), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second, ReadTimeout: 2 * time.Minute, BaseContext: func(net.Listener) context.Context { return ctx }}
	workerCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() { defer close(stopped); g.workers(workerCtx) }()
	defer func() { cancel(); <-stopped }()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	slog.Info("gateway started", "address", listener.Addr().String(), "hybrid", g.cloud != nil)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		timeout, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		if err := srv.Shutdown(timeout); err != nil {
			_ = srv.Close()
			return err
		}
		<-done
		return nil
	}
}
