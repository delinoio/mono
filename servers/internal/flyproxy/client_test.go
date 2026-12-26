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
		want            string
	}{
		{"outside Fly", "", proxy, []string{"192.0.2.7"}, chain},
		{"IPv6 caller", "app", proxy, []string{"2001:db8::7"}, "2001:db8::7"},
		{"mapped", "app", proxy, []string{"::ffff:192.0.2.7"}, "192.0.2.7"},
		{"duplicate", "app", proxy, []string{"192.0.2.7", "192.0.2.8"}, ""},
		{"missing", "app", proxy, nil, ""},
		{"invalid", "app", proxy, []string{chain}, ""},
		{"direct", "app", "192.0.2.1:80", []string{"192.0.2.7"}, ""},
		{"private IPv6", "app", "[fd00::1]:80", []string{"192.0.2.7"}, ""},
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
				if got := r.Header.Get("X-Forwarded-For"); got != tt.want {
					t.Errorf("forwarded address = %q, want %q", got, tt.want)
				}
			})).ServeHTTP(httptest.NewRecorder(), r)
		})
	}
}
