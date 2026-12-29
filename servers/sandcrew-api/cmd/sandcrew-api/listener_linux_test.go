// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/internal/consolehttp"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/config"
)

func TestPublicListenerNetwork(t *testing.T) {
	ipv6, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	ipv6.Close()

	for _, scenario := range []struct {
		name string
		app  string
	}{
		{name: "off Fly"},
		{name: "on Fly", app: "test-sandcrew"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Setenv("FLY_APP_NAME", scenario.app)
			addresses := make(chan string, 1)
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{
				ReplaceAttr: func(_ []string, attr slog.Attr) slog.Attr {
					if attr.Key == "addr" {
						addresses <- attr.Value.String()
					}
					return attr
				},
			})))
			defer slog.SetDefault(previous)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				cfg := config.Config{Addr: "0.0.0.0:0", MetricsAddr: "[::1]:0"}
				done <- serveHTTP(ctx, cfg, consolehttp.NewHandler(nil, nil), http.NotFoundHandler())
			}()
			var addr string
			select {
			case addr = <-addresses:
			case err := <-done:
				t.Fatalf("server exited before binding listeners: %v", err)
			case <-ctx.Done():
				t.Fatal("timed out waiting for listeners")
			}
			defer func() {
				cancel()
				select {
				case err := <-done:
					if err != nil {
						t.Error(err)
					}
				case <-time.After(5 * time.Second):
					t.Error("server did not stop")
				}
			}()
			_, port, err := net.SplitHostPort(addr)
			if err != nil {
				t.Fatal(err)
			}
			var protocols http.Protocols
			protocols.SetUnencryptedHTTP2(true)
			client := http.Client{Transport: &http.Transport{Protocols: &protocols}, Timeout: time.Second}
			defer client.CloseIdleConnections()
			res, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", port) + "/healthz")
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusOK || res.ProtoMajor != 2 {
				t.Fatalf("IPv4 health check returned %s over %s", res.Status, res.Proto)
			}
			conn, err := net.DialTimeout("tcp6", net.JoinHostPort("::1", port), time.Second)
			if err == nil {
				conn.Close()
			}
			if scenario.app != "" && !errors.Is(err, syscall.ECONNREFUSED) {
				t.Fatalf("IPv6 dial on Fly = %v, want connection refused", err)
			}
			if scenario.app == "" && err != nil {
				t.Fatalf("IPv6 dial off Fly: %v", err)
			}
		})
	}
}
