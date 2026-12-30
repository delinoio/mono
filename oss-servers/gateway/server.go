// SPDX-License-Identifier: Apache-2.0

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

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/identity"
	"github.com/delinoio/mono/oss-servers/gateway/monitor"
	"github.com/delinoio/mono/oss-servers/gateway/store"
)

func database(ctx context.Context) (*gateway, error) {
	key, err := base64.StdEncoding.DecodeString(os.Getenv("MASTER_KEY"))
	if err != nil || len(key) != 32 {
		return nil, errors.New("MASTER_KEY must encode 32 bytes")
	}
	return openInstallation(ctx, os.Getenv("DATABASE_URL"), "delino-gateway", key)
}

func openInstallation(ctx context.Context, url, name string, key []byte) (*gateway, error) {
	db, err := store.Open[state](ctx, url, name, key)
	if err != nil {
		return nil, err
	}
	if err := db.View(ctx, validateStoredState); err != nil {
		db.Close()
		return nil, err
	}
	g := &gateway{db: db, key: key, requestTTL: 30 * 24 * time.Hour, auditTTL: 365 * 24 * time.Hour, usageTTL: 365 * 24 * time.Hour, idempotencyTTL: 24 * time.Hour}
	g.reference.current = catalog.EmbeddedReference()
	return g, nil
}

// Reject incomplete snapshots before workers or requests can rewrite them.
// Never invent a quota reset, ownership boundary or delivery date.
func validateStoredState(s *state) error {
	if !s.Routing.ValidState() {
		return errors.New("incomplete routing state")
	}
	if !s.Monitor.ValidState() {
		return errors.New("invalid monitoring state")
	}
	for _, sp := range s.Spaces {
		if sp == nil {
			return errors.New("missing workspace state")
		}
		for i, revision := range sp.Revisions.Revisions {
			if revision.Actor == "" && (i != 0 || !revision.AppliedAt.IsZero()) {
				return errors.New("missing configuration revision actor")
			}
		}
		for _, c := range sp.Credentials {
			if c.Owner != "" && c.Registered.IsZero() {
				return errors.New("missing account registration time")
			}
		}
	}
	return nil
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
	if value, ok := os.LookupEnv("TRUSTED_PROXY"); ok {
		switch value {
		case "true":
			g.trustedProxy = true
		case "false":
			g.trustedProxy = false
		default:
			return errors.New("TRUSTED_PROXY must be true or false")
		}
	}
	for name, dest := range map[string]*time.Duration{
		"REQUEST_TTL":     &g.requestTTL,
		"USAGE_TTL":       &g.usageTTL,
		"AUDIT_TTL":       &g.auditTTL,
		"IDEMPOTENCY_TTL": &g.idempotencyTTL,
	} {
		if val, ok := os.LookupEnv(name); ok {
			d, err := time.ParseDuration(val)
			if err != nil || d <= 0 {
				return errors.New("invalid " + name)
			}
			*dest = d
		}
	}
	if err := g.configureModelsDev(os.Getenv("MODELS_DEV_URL")); err != nil {
		return err
	}
	if err := g.configurePublicOrigin(os.Getenv("PUBLIC_ORIGIN")); err != nil {
		return err
	}
	if raw, ok := os.LookupEnv("OPENAI_BILLING"); ok {
		var err error
		g.billing, err = billingSources(raw, g.usageTTL)
		if err != nil {
			return errors.New("invalid OPENAI_BILLING")
		}
	}
	g.stopAttempts = 1
	if v, ok := os.LookupEnv("STOP_ATTEMPTS"); ok {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 20 {
			return errors.New("invalid STOP_ATTEMPTS")
		}
		g.stopAttempts = n
	}
	if raw, ok := os.LookupEnv("HYBRID"); ok {
		var cfg hybrid.Config
		if decode([]byte(raw), &cfg) != nil {
			return hybrid.ErrConfig
		}
		cfg.Token = os.Getenv("HYBRID_TOKEN")
		// DecodeString returns the bytes before an invalid character together with
		// its error. Never sign with that truncated prefix.
		key, err := base64.StdEncoding.DecodeString(os.Getenv("HYBRID_SIGNING_KEY"))
		if err != nil {
			return hybrid.ErrConfig
		}
		cfg.SigningKey = key
		client, err := hybrid.New(cfg)
		if err != nil {
			return err
		}
		g.cloud = client
	}
	issuer, client := os.Getenv("OIDC_ISSUER"), os.Getenv("OIDC_CLIENT_ID")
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
	mux.Handle(g.managementHandler())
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
	mux.HandleFunc("GET /llms.txt", LLMsText)
	mux.Handle("/", console)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "sandbox")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}

func Serve(ctx context.Context, console http.Handler) error {
	addr := os.Getenv("ADDR")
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
	workerCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() { defer close(stopped); g.workers(workerCtx) }()
	defer func() { cancel(); <-stopped }()
	slog.Info("gateway started", "address", listener.Addr().String(), "hybrid", g.cloud != nil)
	return g.serve(ctx, listener, g.handler(console), shutdownWindow)
}
