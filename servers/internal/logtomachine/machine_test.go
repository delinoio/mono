// SPDX-License-Identifier: FSL-1.1-ALv2

package logtomachine

import (
	"context"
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
	m := New(srv.URL, "client", "secret", "https://sandrun.api.delino.io", "sandrun:act-for-user")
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

func TestSeparateResourceAndScope(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		resource, scope := r.FormValue("resource"), r.FormValue("scope")
		_, _ = io.WriteString(w, `{"access_token":"`+resource+"/"+scope+`","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer srv.Close()
	for _, request := range []struct{ resource, scope string }{
		{"run", "delegate"},
		{"crew", "delegate"},
		{"crew", "assistant"},
	} {
		grant := New(srv.URL, "client", "secret", request.resource, request.scope)
		for range 2 {
			token, err := grant.Token(t.Context())
			if err != nil || token != request.resource+"/"+request.scope {
				t.Fatal("incorrect grant", err)
			}
		}
	}
	if n.Load() != 3 {
		t.Fatal("token fetches", n.Load())
	}
}

func TestNoRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			t.Error("followed token redirect")
		}
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	if _, err := New(srv.URL, "client", "secret", "resource", "scope").Token(t.Context()); err == nil {
		t.Fatal("redirect accepted")
	}
}
