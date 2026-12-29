// SPDX-License-Identifier: FSL-1.1-ALv2

// Command sandcrew-api starts the SandCrew control plane.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/delinoio/mono/servers/internal/consolehttp"
	"github.com/delinoio/mono/servers/internal/flyproxy"
	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/app"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/bridgedist"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/config"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	stop()
	if err != nil {
		slog.Error("sandcrew_api_failed", "reason", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	c, err := config.Load(os.LookupEnv)
	if err != nil {
		return err
	}
	tel, err := telemetry.New(ctx, telemetry.Options{ServiceName: "sandcrew-api", Level: c.LogLevel})
	if err != nil {
		return errors.New("telemetry initialization failed")
	}
	slog.SetDefault(tel.Logger)
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tel.Shutdown(shutdown)
	}()
	bridges, err := bridgedist.Open()
	if err != nil {
		return errors.New("bridge verification failed")
	}
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	database, err := db.Open(startup, c.DatabaseURL)
	if err != nil {
		return errors.New("database connection failed")
	}
	defer database.Close()
	if c.RunMigrations {
		if err = database.Migrate(ctx); err != nil {
			return errors.New("database migration failed")
		}
		slog.Info("database_migrated")
	}
	// The listener stops first and drains its RPCs, so that they still find the
	// background components.
	background, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	control, err := app.New(background, c, database, app.Options{Meter: tel.MeterProvider, Log: tel.Logger, Bridges: bridges})
	if err != nil {
		return err
	}
	context.AfterFunc(ctx, control.Drain)
	stopped := make(chan struct{})
	go func() { defer close(stopped); control.Run(background) }()
	// An HTTP/2 stream reset can wait behind a write on a stalled connection.
	// Bound time without write progress so canceled watches can exit.
	http2 := &http.HTTP2Config{WriteByteTimeout: 10 * time.Second}
	err = consolehttp.RunWithHTTP2(ctx, c.Addr, c.MetricsAddr, flyproxy.Wrap(control.Handler()), newMetricsHandler(tel), http2)
	stop()
	<-stopped
	if err != nil {
		return errors.New("HTTP listener failed")
	}
	return nil
}

func newMetricsHandler(tel *telemetry.Telemetry) http.Handler {
	return tel.MetricsHandler(slog.NewLogLogger(tel.Logger.Handler(), slog.LevelError))
}
