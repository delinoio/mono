// SPDX-License-Identifier: Apache-2.0

// Command delidev-relay runs a self-hosted push relay for DeliDev.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/delinoio/mono/oss/delidev/relay"
)

const (
	defaultAddr = "127.0.0.1:8080"
	// shutdownTimeout limits how long running requests can take after a signal.
	shutdownTimeout = 10 * time.Second
)

const help = `DeliDev push relay

Usage:
  delidev-relay serve     Run the relay
  delidev-relay version   Print the version
  delidev-relay help      Print this text

Environment:
  DATABASE_URL      PostgreSQL URL of a database that only the relay uses (required).
                    It must not name a connection pooler in transaction mode.
  ADDR              Listen address (default ` + defaultAddr + `)
  TRUSTED_PROXIES   Comma-separated networks of your reverse proxies, in CIDR form
  LOG_LEVEL         debug, info, warn or error (default info)
`

// version is set with -ldflags "-X main.version=...".
var version = "dev"

type config struct {
	addr  string
	level slog.Level
	relay relay.Config
}

// load reads the configuration. Its errors name a variable and never its value.
func load(get func(string) string) (config, error) {
	c := config{addr: get("ADDR"), relay: relay.Config{DatabaseURL: get("DATABASE_URL")}}
	if c.addr == "" {
		c.addr = defaultAddr
	}
	if _, _, err := net.SplitHostPort(c.addr); err != nil {
		return config{}, errors.New("ADDR must be host:port")
	}
	if c.relay.DatabaseURL == "" {
		return config{}, errors.New("DATABASE_URL is required")
	}
	if text := get("LOG_LEVEL"); text != "" {
		if err := c.level.UnmarshalText([]byte(text)); err != nil {
			return config{}, errors.New("LOG_LEVEL must be debug, info, warn or error")
		}
	}
	for text := range strings.SplitSeq(get("TRUSTED_PROXIES"), ",") {
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(text)
		if err != nil {
			return config{}, errors.New("TRUSTED_PROXIES must be networks in CIDR form")
		}
		c.relay.TrustedProxies = append(c.relay.TrustedProxies, prefix)
	}
	return c, nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, get func(string) string, stdout, stderr io.Writer) int {
	command := "help"
	if len(args) == 1 {
		command = args[0]
	}
	switch {
	case len(args) > 1:
	case command == "serve":
		c, err := load(get)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 2
		}
		log := slog.New(slog.NewJSONHandler(stdout, &slog.HandlerOptions{Level: c.level}))
		c.relay.Logger = log
		if err := serve(ctx, c, log); err != nil {
			log.Error("relay_failed", "reason", err.Error())
			return 1
		}
		return 0
	case command == "version" || command == "--version":
		_, _ = fmt.Fprintln(stdout, version)
		return 0
	case command == "help" || command == "--help" || command == "-h":
		_, _ = fmt.Fprint(stdout, help)
		return 0
	}
	_, _ = fmt.Fprint(stderr, help)
	return 2
}

func serve(ctx context.Context, c config, log *slog.Logger) error {
	r, err := relay.Open(ctx, c.relay)
	if err != nil {
		return err
	}
	defer r.Close()
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", c.addr)
	if err != nil {
		return err
	}
	server := relay.NewServer(r.Handler())
	server.RegisterOnShutdown(r.CloseStreams)
	server.ErrorLog = slog.NewLogLogger(log.Handler(), slog.LevelWarn)

	workerCtx, stopWorker := context.WithCancel(ctx)
	defer stopWorker()
	workerDone := make(chan struct{})
	go func() { defer close(workerDone); r.Run(workerCtx) }()
	defer func() { stopWorker(); <-workerDone }()

	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	log.Info("relay_started", "address", listener.Addr().String(), "version", version)
	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		_ = server.Close()
	}
	log.Info("relay_stopped")
	return nil
}
