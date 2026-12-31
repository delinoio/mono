// SPDX-License-Identifier: Apache-2.0

package logto

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRevoke(t *testing.T) {
	t.Parallel()
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/oidc/token/revocation" || r.FormValue("client_id") != "native" || r.FormValue("token") != "private-refresh" || r.FormValue("token_type_hint") != "refresh_token" {
			t.Error("unexpected revocation request")
		}
		// RFC 7009 answers a revocation with an empty body.
		w.WriteHeader(status)
	}))
	defer srv.Close()
	cfg := Config{Endpoint: srv.URL, AppID: "native"}
	if err := cfg.Revoke(t.Context(), "private-refresh"); err != nil {
		t.Fatal(err)
	}
	status = http.StatusServiceUnavailable
	err := cfg.Revoke(t.Context(), "private-refresh")
	var oauth *Error
	if !errors.As(err, &oauth) || oauth.Status != status || strings.Contains(err.Error(), "private") {
		t.Fatalf("got %v", err)
	}
}
