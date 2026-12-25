// SPDX-License-Identifier: FSL-1.1-ALv2

// Command sandcrew-api starts the SandCrew control plane.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/bridgedist"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/config"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/server"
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
	if _, err := metrics.New(tel.MeterProvider); err != nil {
		return errors.New("metric registration failed")
	}
	if _, err := bridgedist.Open(); err != nil {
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
	if err := server.Run(ctx, c.Addr, c.MetricsAddr, server.NewHandler(c.CORSOrigins, nil), tel.MetricsHandler(nil)); err != nil {
		return errors.New("HTTP listener failed")
	}
	return nil
}
