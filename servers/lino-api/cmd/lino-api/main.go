// SPDX-License-Identifier: FSL-1.1-ALv2

// Command lino-api serves one assistant per authenticated Logto subject.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/logtomachine"
	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/lino-api/internal/control"
	"github.com/delinoio/mono/servers/lino-api/internal/db"
	"github.com/delinoio/mono/servers/lino-api/internal/share"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	dev := flag.Bool("dev", false, "use the local development listener and allow loopback HTTP")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, *dev)
	stop()
	if err != nil {
		slog.Error("lino_api_failed", "reason", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, dev bool) error {
	c, err := load(os.Getenv, dev)
	if err != nil {
		return err
	}
	tel, err := telemetry.New(ctx, telemetry.Options{ServiceName: "lino-api", Level: slog.LevelInfo})
	if err != nil {
		return errors.New("telemetry initialization failed")
	}
	slog.SetDefault(tel.Logger)
	defer func() {
		end, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tel.Shutdown(end)
	}()
	startup, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	pool, err := pgxpool.New(startup, c.database)
	if err != nil {
		return errors.New("database setup failed")
	}
	defer pool.Close()
	if pool.Ping(startup) != nil {
		return errors.New("database connection failed")
	}
	if c.migrate {
		if db.Migrate(startup, pool) != nil {
			return errors.New("database migration failed")
		}
		slog.Info("database_migrated")
	}
	if _, err = pool.Exec(startup, "SELECT 1 FROM assistants, message_receipts, lino_memory_receipts WHERE false"); err != nil {
		return errors.New("database schema unavailable")
	}
	validator := logtojwt.NewValidator(logtojwt.Config{Issuer: c.issuer, JWKSURL: c.jwks, Audience: control.APIResource})
	tokens := logtomachine.New(c.tokenEndpoint, c.clientID, c.clientSecret, sandCrew, "sandcrew:act-for-user-read-only")
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	api := control.Handler(pool, validator, c.shareAppID)
	srv := &http.Server{Addr: c.addr, Protocols: &protocols, Handler: share.Handler(api, c.shareEndpoint, c.shareAppID),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute}
	worker, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		control.Run(worker, pool, c.crewOrigin, tokens.Token)
	}()
	defer func() { stop(); <-done }()
	stopped := make(chan error, 1)
	go func() { stopped <- srv.ListenAndServe() }()
	slog.Info("lino_api_started", "addr", c.addr)
	select {
	case <-stopped:
		return errors.New("listener failed")
	case <-ctx.Done():
	}
	drain, end := context.WithTimeout(context.Background(), 20*time.Second)
	defer end()
	if srv.Shutdown(drain) != nil {
		_ = srv.Close()
		return errors.New("listener drain failed")
	}
	slog.Info("lino_api_stopped")
	return nil
}
