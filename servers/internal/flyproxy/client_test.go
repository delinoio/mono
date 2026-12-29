// SPDX-License-Identifier: FSL-1.1-ALv2

package flyproxy

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientAddress(t *testing.T) {
	const proxy = "172.19.1.2:45678"
	const chain = "203.0.113.9, 192.0.2.4"
	for _, tt := range []struct {
		name, app, peer string
		values          []string
		wantXFF         string
		wantRemote      string
	}{
		{"outside Fly", "", proxy, []string{"192.0.2.7"}, chain, proxy},
		{"IPv4 caller", "app", proxy, []string{"192.0.2.7"}, "192.0.2.7", "192.0.2.7:45678"},
		{"IPv6 caller", "app", proxy, []string{"2001:db8::7"}, "2001:db8::7", "[2001:db8::7]:45678"},
		{"mapped caller", "app", proxy, []string{"::ffff:192.0.2.7"}, "192.0.2.7", "192.0.2.7:45678"},
		{"mapped proxy", "app", "[::ffff:172.19.1.2]:88", []string{"192.0.2.7"}, "192.0.2.7", "192.0.2.7:88"},
		{"duplicate", "app", proxy, []string{"192.0.2.7", "192.0.2.8"}, "", proxy},
		{"missing", "app", proxy, nil, "", proxy},
		{"empty", "app", proxy, []string{""}, "", proxy},
		{"list", "app", proxy, []string{chain}, "", proxy},
		{"zone", "app", proxy, []string{"fe80::2%test"}, "", proxy},
		{"address with port", "app", proxy, []string{"192.0.2.7:80"}, "", proxy},
		{"direct", "app", "192.0.2.1:80", []string{"192.0.2.7"}, "", "192.0.2.1:80"},
		{"loopback", "app", "127.0.0.1:80", []string{"192.0.2.7"}, "", "127.0.0.1:80"},
		{"private IPv6", "app", "[fd00::1]:80", []string{"192.0.2.7"}, "", "[fd00::1]:80"},
		{"peer without port", "app", "172.19.1.2", []string{"192.0.2.7"}, "", "172.19.1.2"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("FLY_APP_NAME", tt.app)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tt.peer
			r.Header.Set("X-Forwarded-For", chain)
			for _, value := range tt.values {
				r.Header.Add("Fly-Client-IP", value)
			}
			Wrap(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				if got := r.Header.Get("X-Forwarded-For"); got != tt.wantXFF {
					t.Errorf("forwarded address = %q, want %q", got, tt.wantXFF)
				}
			})).ServeHTTP(httptest.NewRecorder(), r.Clone(r.Context()))
			WrapRemoteAddr(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				if r.RemoteAddr != tt.wantRemote {
					t.Errorf("RemoteAddr = %q, want %q", r.RemoteAddr, tt.wantRemote)
				}
			})).ServeHTTP(httptest.NewRecorder(), r)
			if r.RemoteAddr != tt.peer {
				t.Errorf("original RemoteAddr = %q, want %q", r.RemoteAddr, tt.peer)
			}
		})
	}
}
