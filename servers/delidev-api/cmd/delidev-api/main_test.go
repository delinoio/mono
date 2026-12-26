// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/oss-servers/delidev/relay"
	delidevv1 "github.com/delinoio/mono/protos/delino/delidev/v1"
	"github.com/delinoio/mono/protos/delino/delidev/v1/delidevv1connect"
	"github.com/delinoio/mono/servers/internal/dbfixture"
)

var fixture = dbfixture.Fixture{EnvVar: "DELIDEV_RELAY_TEST_DATABASE_URL", NamePrefix: "delidev_api_"}

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestLoadErrorsNameTheVariableOnly(t *testing.T) {
	for name, value := range map[string]string{
		"ADDR": "hunter2", "DATABASE_URL": "", "LOG_LEVEL": "hunter2", "APNS_KEY": "hunter2", "TRUSTED_PROXIES": "10.0.0.0/8",
	} {
		values := map[string]string{"ADDR": ":8080", "DATABASE_URL": "postgres://db"}
		values[name] = value
		_, err := load(env(values))
		if err == nil || !strings.Contains(err.Error(), name) || (value != "" && strings.Contains(err.Error(), value)) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := load(env(map[string]string{"ADDR": ":8080", "DATABASE_URL": "postgres://db"})); err != nil {
		t.Error(err)
	}
}

func TestClientAddress(t *testing.T) {
	const cloudflare, visitor, other = "172.68.1.2", "203.0.113.7", "198.51.100.9"
	for name, test := range map[string]struct {
		forwarded, connecting []string
		want                  string
	}{
		"through Cloudflare":          {[]string{cloudflare}, []string{visitor}, visitor},
		"through Cloudflare over v6":  {[]string{"2606:4700::1"}, []string{"2001:db8::1"}, "2001:db8::1"},
		"direct":                      {[]string{visitor}, nil, visitor},
		"direct with a forged header": {[]string{visitor}, []string{other}, visitor},
		"forged entry before Caddy":   {[]string{other + ", " + visitor}, nil, visitor},
		"Cloudflare without a header": {[]string{cloudflare}, nil, cloudflare},
		"Cloudflare with two headers": {[]string{cloudflare}, []string{visitor, other}, cloudflare},
		"Cloudflare with a bad value": {[]string{cloudflare}, []string{"visitor"}, cloudflare},
		"without a proxy":             {nil, []string{visitor}, ""},
		"unreadable entry":            {[]string{visitor + ", unknown"}, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			for _, v := range test.forwarded {
				r.Header.Add("X-Forwarded-For", v)
			}
			for _, v := range test.connecting {
				r.Header.Add("CF-Connecting-IP", v)
			}
			before := r.Header.Clone()
			clientAddress(http.HandlerFunc(func(_ http.ResponseWriter, got *http.Request) {
				if v := strings.Join(got.Header.Values("X-Forwarded-For"), "|"); v != test.want {
					t.Errorf("got %q, want %q", v, test.want)
				}
			})).ServeHTTP(httptest.NewRecorder(), r)
			if strings.Join(r.Header.Values("X-Forwarded-For"), "|") != strings.Join(before.Values("X-Forwarded-For"), "|") {
				t.Error("the handler changed the request of its caller")
			}
		})
	}
}

// The registration limit must count callers behind Cloudflare separately.
func TestRegistrationLimitCountsTheCaller(t *testing.T) {
	database := fixture.NewEmptyURL(t)
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()
	cfg, err := load(env(map[string]string{"ADDR": addr, "DATABASE_URL": database}))
	if err != nil {
		t.Fatal(err)
	}
	limits := relay.DefaultLimits()
	limits.Registrations.Burst = 1
	cfg.relay.Limits = &limits
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg) }()
	defer func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	client := http.Client{Timeout: 10 * time.Second}
	ready := false
	for deadline := time.Now().Add(20 * time.Second); !ready && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if res, err := client.Get("http://" + addr + "/healthz"); err == nil {
			_ = res.Body.Close()
			ready = res.StatusCode == http.StatusOK
		}
	}
	if !ready {
		t.Fatal("the server did not start")
	}
	api := delidevv1connect.NewRelayServiceClient(&client, "http://"+addr)
	register := func(caller string) error {
		req := connect.NewRequest(&delidevv1.RegisterDeviceRequest{Platform: delidevv1.Platform_PLATFORM_LINUX})
		req.Header().Set("X-Forwarded-For", "172.68.1.2")
		req.Header().Set("CF-Connecting-IP", caller)
		_, err := api.RegisterDevice(t.Context(), req)
		return err
	}
	for _, caller := range []string{"203.0.113.7", "203.0.113.8"} {
		if err := register(caller); err != nil {
			t.Errorf("the first registration of %s: %v", caller, err)
		}
	}
	if err := register("203.0.113.7"); connect.CodeOf(err) != connect.CodeResourceExhausted {
		t.Errorf("the second registration of one caller: got %v", err)
	}
}
