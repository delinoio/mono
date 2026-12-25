// SPDX-License-Identifier: FSL-1.1-ALv2

package auth

import (
	"context"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/config"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMachineTokens(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, secret, ok := r.BasicAuth()
		if !ok || id != "client" || secret != "secret" || r.Method != "POST" || r.FormValue("scope") != "sandrun:act-for-user" || r.FormValue("resource") != "https://sandrun.api.delino.io" || r.FormValue("grant_type") != "client_credentials" {
			t.Error("bad token request")
		}
		if n.Add(1) == 2 {
			http.Error(w, "secret", 500)
			return
		}
		_, _ = io.WriteString(w, `{"access_token":"token","expires_in":120,"token_type":"Bearer"}`)
	}))
	defer srv.Close()
	m := NewMachineTokens(config.Config{LogtoTokenEndpoint: srv.URL, SandRunM2MClientID: "client", SandRunM2MClientSecret: "secret"})
	now := time.Now()
	m.now = func() time.Time { return now }
	ctx := t.Context()
	var wg sync.WaitGroup
	for range 30 {
		wg.Go(func() {
			if v, err := m.Token(ctx); v != "token" || err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	now = now.Add(59 * time.Second)
	if _, err := m.Token(ctx); err != nil || n.Load() != 1 {
		t.Fatal(n.Load(), err)
	}
	now = now.Add(time.Second)
	if _, err := m.Token(ctx); err == nil || err.Error() != "Logto client credentials grant failed" {
		t.Fatal("expected sanitized failure")
	}
	if _, err := m.Token(ctx); err != nil || n.Load() != 3 {
		t.Fatal(n.Load(), err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.Token(cancelled); err != context.Canceled {
		t.Error(err)
	}
}
