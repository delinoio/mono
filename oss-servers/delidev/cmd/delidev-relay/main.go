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
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/delinoio/mono/oss-servers/delidev/relay"
)

const (
	defaultAddr        = "127.0.0.1:8080"
	healthcheckTimeout = 4 * time.Second
)

const help = `DeliDev push relay

Usage:
  delidev-relay serve         Run the relay
  delidev-relay healthcheck   Check the relay that listens on the port of ADDR
  delidev-relay version       Print the version
  delidev-relay help          Print this text

Environment:
  DATABASE_URL      PostgreSQL URL of a database that only the relay uses (required).
                    It must not name a connection pooler in transaction mode.
  ADDR              Listen address (default ` + defaultAddr + `)
  TRUSTED_PROXIES   Comma-separated networks of your reverse proxies, in CIDR form
  LOG_LEVEL         debug, info, warn or error (default info)

Pushes to iOS devices, with a token signing key of your Apple developer team:
  APNS_KEY or APNS_KEY_FILE   Text or path of the .p8 file
  APNS_KEY_ID, APNS_TEAM_ID   Key ID and team ID
  APNS_TOPIC                  Bundle ID of your app
  APNS_ENVIRONMENT            production or sandbox (default production)

Pushes to Android devices, with a service account of your Firebase project:
  FCM_SERVICE_ACCOUNT or FCM_SERVICE_ACCOUNT_FILE   Text or path of the JSON key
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
	c := config{addr: get("ADDR")}
	if c.addr == "" {
		c.addr = defaultAddr
	}
	if _, _, err := net.SplitHostPort(c.addr); err != nil {
		return config{}, errors.New("ADDR must be host:port")
	}
	var err error
	if c.relay, err = relay.ConfigFromEnv(get); err != nil {
		return config{}, err
	}
	if text := get("LOG_LEVEL"); text != "" {
		if err := c.level.UnmarshalText([]byte(text)); err != nil {
			return config{}, errors.New("LOG_LEVEL must be debug, info, warn or error")
		}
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
		log.Info("relay_starting", "version", version)
		if err := relay.Serve(ctx, c.addr, c.relay, nil); err != nil {
			log.Error("relay_failed", "reason", err.Error())
			return 1
		}
		return 0
	case command == "healthcheck":
		if err := healthcheck(ctx, get("ADDR")); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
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

// healthcheck asks a relay on this host for its health. The container image has
// no other program that could do it.
func healthcheck(ctx context.Context, addr string) error {
	if addr == "" {
		addr = defaultAddr
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return errors.New("ADDR must be host:port")
	}
	if ip, err := netip.ParseAddr(host); host == "" || (err == nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	ctx, cancel := context.WithTimeout(ctx, healthcheckTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, port)+"/healthz", nil)
	if err != nil {
		return errors.New("ADDR must be host:port")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("the relay does not answer")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("the relay is not healthy (status %d)", res.StatusCode)
	}
	return nil
}
