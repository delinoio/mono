// SPDX-License-Identifier: FSL-1.1-ALv2

// Command delidev-api is the server that Delino hosts for DeliDev. It runs the
// push relay of oss-servers/delidev.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/delinoio/mono/oss-servers/delidev/relay"
	"github.com/delinoio/mono/servers/internal/flyproxy"
	"github.com/delinoio/mono/servers/internal/listenaddr"
	"github.com/delinoio/mono/servers/internal/telemetry"
)

type config struct {
	addr  string
	level slog.Level
	relay relay.Config
}

// load reads the configuration. Its errors name a variable and never its value.
func load(get func(string) string) (config, error) {
	c := config{addr: get("ADDR")}
	if listenaddr.Validate("ADDR", c.addr) != nil {
		return config{}, errors.New("ADDR must be a host:port address")
	}
	if text := get("LOG_LEVEL"); text != "" {
		if err := c.level.UnmarshalText([]byte(text)); err != nil {
			return config{}, errors.New("LOG_LEVEL must be debug, info, warn or error")
		}
	}
	var err error
	if c.relay, err = relay.ConfigFromEnv(get); err != nil {
		return config{}, err
	}
	// The addresses of the deployment are fixed: see clientAddress.
	if len(c.relay.TrustedProxies) > 0 {
		return config{}, errors.New("TRUSTED_PROXIES is not a setting of this server")
	}
	c.relay.TrustedProxies = proxyNetworks
	return c, nil
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	cfg, err := load(os.Getenv)
	if err != nil {
		slog.Error("delidev_config_failed", "reason", err.Error())
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg); err != nil {
		os.Exit(1)
	}
}

func run(ctx context.Context, c config) error {
	tel, err := telemetry.New(ctx, telemetry.Options{ServiceName: "delidev-api", Level: c.level})
	if err != nil {
		slog.Error("delidev_server_failed", "stage", "telemetry")
		return err
	}
	slog.SetDefault(tel.Logger)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), telemetry.ShutdownTimeout)
		defer cancel()
		_ = tel.Shutdown(ctx)
	}()
	c.relay.Logger = tel.Logger
	if err := relay.Serve(ctx, c.addr, c.relay, func(next http.Handler) http.Handler {
		return flyproxy.Wrap(clientAddress(next))
	}); err != nil {
		// An error of the database can name its host and user.
		slog.Error("delidev_server_failed", "stage", "relay")
		return err
	}
	return nil
}
