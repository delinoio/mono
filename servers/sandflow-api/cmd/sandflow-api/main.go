// SPDX-License-Identifier: FSL-1.1-ALv2

// Command sandflow-api serves workflows and drains the durable execution queue.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/delinoio/mono/go/sandrun"
	crew "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	v1 "github.com/delinoio/mono/protos/delino/sandflow/v1"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/logtomachine"
	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/internal/weborigin"
	"github.com/delinoio/mono/servers/sandflow-api/internal/api"
	"github.com/delinoio/mono/servers/sandflow-api/internal/db"
	"github.com/delinoio/mono/servers/sandflow-api/internal/engine"
	"github.com/delinoio/mono/servers/sandflow-api/internal/executor"
	"github.com/delinoio/mono/servers/sandflow-api/internal/server"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	stop()
	if err != nil {
		slog.Error("sandflow_api_failed", "reason", err)
		os.Exit(1)
	}
}

func setting(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func validURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || strings.ContainsAny(raw, "?#") || u.Hostname() == "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

func allowedOrigins(raw string) ([]string, error) {
	var origins []string
	for value := range strings.SplitSeq(raw, ",") {
		value = strings.TrimSpace(value)
		u, err := url.Parse(value)
		if err != nil || u.User != nil || strings.ContainsAny(value, "?#") || u.Path != "" {
			return nil, errors.New("invalid browser origin")
		}
		origin, ok := weborigin.Canonical(u)
		if !ok {
			return nil, errors.New("invalid browser origin")
		}
		origins = append(origins, origin)
	}
	return origins, nil
}

func run(ctx context.Context) error {
	origins, err := allowedOrigins(setting("CORS_ORIGINS", "https://sandflow.delino.io"))
	if err != nil {
		return err
	}
	issuer := setting("LOGTO_ISSUER", "")
	jwks := setting("LOGTO_JWKS_URL", issuer+"/jwks")
	databaseURL := setting("DATABASE_URL", "")
	if !validURL(issuer) || !validURL(jwks) || databaseURL == "" {
		return errors.New("invalid identity or database settings")
	}
	cfg := executor.Config{
		TokenEndpoint: setting("LOGTO_TOKEN_ENDPOINT", ""),
		ClientID:      setting("LOGTO_M2M_CLIENT_ID", ""),
		ClientSecret:  os.Getenv("LOGTO_M2M_CLIENT_SECRET"),
		SandRunURL:    setting("SANDRUN_API_URL", sandrun.DefaultBaseURL),
		SandCrewURL:   setting("SANDCREW_API_URL", "https://sandcrew.api.delino.io"),
	}
	client, err := executor.New(cfg)
	if err != nil {
		return errors.New("invalid execution service settings")
	}
	tel, err := telemetry.New(ctx, telemetry.Options{ServiceName: "sandflow-api"})
	if err != nil {
		return errors.New("telemetry initialization failed")
	}
	slog.SetDefault(tel.Logger)
	defer func() {
		end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tel.Shutdown(end)
	}()
	startup, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	database, err := db.Open(startup, databaseURL)
	if err != nil {
		return errors.New("database connection failed")
	}
	defer database.Close()
	if err = database.Migrate(startup); err != nil {
		return errors.New("database migration failed")
	}
	tokens := logtomachine.New(cfg.TokenEndpoint, cfg.ClientID, cfg.ClientSecret, sandrun.DefaultBaseURL, "sandrun:act-for-user")
	s := &api.Service{DB: database, Profiles: api.NewProfiles(cfg.SandRunURL, tokens), Executor: func(owner string, w *v1.Workflow) engine.Executor {
		vendor := map[v1.Vendor]crew.AgentVendor{
			v1.Vendor_VENDOR_CLAUDE_CODE:  crew.AgentVendor_AGENT_VENDOR_CLAUDE_CODE,
			v1.Vendor_VENDOR_OPENAI_CODEX: crew.AgentVendor_AGENT_VENDOR_OPENAI_CODEX,
		}
		return client.For(executor.Actor{
			OwnerUserID: owner, OrganizationID: w.OrganizationId,
			RunnerProfileID: w.RunnerProfileId, Vendor: vendor[w.Vendor],
		})
	}}
	auth := logtojwt.NewValidator(logtojwt.Config{Issuer: issuer, JWKSURL: jwks, Audience: api.Audience})
	work, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); s.Work(work) }()
	err = server.Run(ctx, setting("ADDR", "127.0.0.1:8095"), setting("METRICS_ADDR", ""), server.NewHandler(origins, s.Handler(auth)), tel.MetricsHandler(nil))
	stop()
	<-done
	if err != nil {
		return errors.New("HTTP listener failed")
	}
	return nil
}
