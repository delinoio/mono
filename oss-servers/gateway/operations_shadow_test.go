// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/keys"
	"github.com/delinoio/mono/oss-servers/gateway/native"
)

func TestIsolatedShadow(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"model":"primary","messages":[{"role":"user","content":"hello"}]}`)
	req := httptest.NewRequest("POST", chatEndpoint, nil)
	req.Header.Set("Authorization", "Bearer local")
	req.Header.Set("Idempotency-Key", "original")
	req.Header.Set("X-Delino-Gateway-Run", "run")
	req.Header.Set("X-Delino-Gateway-Shadow", "true")
	q, err := native.Parse(req, raw)
	if err != nil || isShadow(req.Context()) {
		t.Fatal(err)
	}
	a := keys.Access{Workspace: "space", KeyID: "k"}
	cfg := settings{
		ShadowAlias: "candidate", ShadowPercent: 100,
		Providers: map[string]provider{"p": {Mock: true}},
		Aliases:   map[string]alias{"primary": {Routes: []route{{Provider: "p"}}}, "candidate": {Routes: []route{{Provider: "p"}}}},
	}
	done := make(chan context.Context, 1)
	launchShadow(req, q, a, cfg, func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		copy, err := native.Parse(r, data)
		if err != nil || copy.Model != "candidate" || !isShadow(r.Context()) || !shadowAllowed(r.Context(), cfg, a, copy.Model) ||
			native.Token(r) != "local" || r.RemoteAddr != req.RemoteAddr || r.Header.Get("X-Delino-Gateway-Run") != "run" ||
			r.Header.Get("Idempotency-Key") != "" || r.Header.Get("X-Delino-Gateway-Shadow") != "" {
			t.Error("shadow request lost isolation")
		}
		io.WriteString(w, "ignored result")
		done <- r.Context()
	})
	select {
	case ctx := <-done:
		cfg.ShadowPercent = 0
		if shadowAllowed(ctx, cfg, a, "candidate") {
			t.Fatal("disabled experiment forwarded")
		}
		cfg.ShadowPercent = 100
		cfg.Providers["p"] = provider{}
		if shadowAllowed(ctx, cfg, a, "candidate") {
			t.Fatal("mock escaped")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no shadow request")
	}
	for _, unsafe := range []string{
		`{"messages":[{"role":"tool","content":"result"}]}`,
		`{"messages":[{"role":"user","content":"hello","tool_calls":[]}]}`,
		`{"messages":[{"role":"user","content":"hello"}],"store":true}`,
		`{"messages":[{"role":"user","content":"hello"}],"web_search_options":{}}`,
	} {
		if shadowText([]byte(unsafe)) {
			t.Fatal("unsafe mirror")
		}
	}
}

// A model-less call mirrors from the default alias that routed it.
func TestShadowOfDefaultAlias(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest("POST", chatEndpoint, nil)
	req.Header.Set("Authorization", "Bearer local")
	q, err := native.Parse(req, []byte(`{"messages":[{"role":"user","content":"hello"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	a := keys.Access{Workspace: "space", KeyID: "k"}
	cfg := settings{
		DefaultAlias: "primary", ShadowAlias: "candidate", ShadowPercent: 100,
		Providers: map[string]provider{"p": {Mock: true}},
		Aliases:   map[string]alias{"primary": {Routes: []route{{Provider: "p"}}}, "candidate": {Routes: []route{{Provider: "p"}}}},
	}
	done := make(chan string, 1)
	mirror := func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		copy, err := native.Parse(r, data)
		if err != nil || !shadowAllowed(r.Context(), cfg, a, copy.Model) {
			t.Error("shadow request refused", err)
		}
		done <- copy.Model
	}
	launchShadow(req, q, a, cfg, mirror)
	select {
	case model := <-done:
		if model != "candidate" {
			t.Fatal(model)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no shadow request")
	}
	// The default alias cannot mirror to itself.
	cfg.ShadowAlias = "primary"
	launchShadow(req, q, a, cfg, mirror)
	select {
	case model := <-done:
		t.Fatal("mirrored to its source", model)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestCompareShadow(t *testing.T) {
	t.Parallel()
	s := state{Requests: map[string]*trace{}}
	for _, id := range []string{"primary", "shadow", "foreign", "mock", "running"} {
		s.Requests[id] = &trace{Workspace: "space", Status: "completed", Attempts: []attempt{{}}, DurationMS: 44, Tokens: 18, MicroUSD: 5}
	}
	s.Requests["foreign"].Workspace = "foreign"
	s.Requests["mock"].Mock = true
	s.Requests["running"].Status = "running"
	s.Requests["shadow"].Shadow = true
	s.Requests["shadow"].Status = "failed"
	data, err := s.compareShadow("space", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	out := data.(struct{ Primary, Shadow experimentStats })
	if out.Primary.MicroUSD != 5 || out.Primary.Requests != 1 || out.Primary.SuccessRate != 1 || out.Shadow.SuccessRate != 0 || out.Shadow.Requests != 1 || out.Shadow.MeanDurationMS != 44 {
		t.Fatal(out)
	}
}
