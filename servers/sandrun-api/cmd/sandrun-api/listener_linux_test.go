// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/servers/internal/telemetry"
	"github.com/delinoio/mono/servers/sandrun-api/internal/config"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandrun-api/internal/server"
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
		{name: "on Fly", app: "test-sandrun"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Setenv("FLY_APP_NAME", scenario.app)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			ports := make(chan int, 1)
			listen := func(ctx context.Context, network, addr string) (net.Listener, error) {
				l, err := listenTCP(ctx, network, addr)
				if err == nil {
					ports <- l.Addr().(*net.TCPAddr).Port
				}
				return l, err
			}
			done := make(chan error, 1)
			go func() {
				cfg := config.Config{Addr: "0.0.0.0:0", SecretKeys: &secrets.Keyring{}}
				tel := &telemetry.Telemetry{Logger: slog.New(slog.DiscardHandler)}
				done <- startAndServe(ctx, cancel, cfg, tel, server.NewMux(), listen, func(context.Context, context.Context) {})
			}()
			var port string
			select {
			case p := <-ports:
				port = strconv.Itoa(p)
			case err := <-done:
				t.Fatalf("server exited before binding listener: %v", err)
			case <-ctx.Done():
				t.Fatal("timed out waiting for listener")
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
