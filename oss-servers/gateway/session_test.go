// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
)

func TestSessionHeaderSelection(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		p    provider
		want native.SessionHeader
	}{
		"setting":           {provider{BaseURL: "https://api.example.org", SessionHeader: native.OpenCodeSession}, native.OpenCodeSession},
		"OpenCode":          {provider{BaseURL: "https://opencode.ai/inference/go"}, native.OpenCodeSession},
		"OpenCode spelling": {provider{BaseURL: "https://OpenCode.ai"}, native.OpenCodeSession},
		"other host":        {provider{BaseURL: "https://api.openai.com"}, ""},
		"similar host":      {provider{BaseURL: "https://opencode.ai.example.com"}, ""},
		"subdomain":         {provider{BaseURL: "https://api.opencode.ai"}, ""},
		"mock":              {provider{Mock: true}, ""},
		"invalid URL":       {provider{BaseURL: "://"}, ""},
	} {
		if got := sessionHeader(tc.p); got != tc.want {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestUpstreamSession(t *testing.T) {
	t.Parallel()
	id := func(change func(*dispatch, *call)) string {
		d := &dispatch{target: native.Target{SessionHeader: native.OpenCodeSession}}
		d.decision.Request = routing.Request{Workspace: "w", Key: "k", Session: "private-session"}
		d.candidate.Account = "go/one"
		op := &call{id: "request"}
		op.original.Body = []byte(`{"messages":[{"role":"user","content":"private question"}]}`)
		change(d, op)
		return (&gateway{key: []byte("installation-key")}).upstreamSession(d, op)
	}
	same := func(*dispatch, *call) {}
	base := id(same)
	if len(base) != 68 || !strings.HasPrefix(base, "ses_") || base != id(same) {
		t.Fatal(base)
	}
	if base != id(func(_ *dispatch, op *call) { op.id, op.original.Body = "next", nil }) {
		t.Fatal("the client session does not decide alone")
	}
	seen := map[string]string{base: "base"}
	for name, change := range map[string]func(*dispatch, *call){
		"workspace":     func(d *dispatch, _ *call) { d.decision.Request.Workspace = "x" },
		"key":           func(d *dispatch, _ *call) { d.decision.Request.Key = "x" },
		"session":       func(d *dispatch, _ *call) { d.decision.Request.Session = "x" },
		"account":       func(d *dispatch, _ *call) { d.candidate.Account = "x" },
		"first message": func(d *dispatch, _ *call) { d.decision.Request.Session = "" },
		"no message":    func(d *dispatch, op *call) { d.decision.Request.Session, op.original.Body = "", nil },
	} {
		got := id(change)
		if other, ok := seen[got]; ok {
			t.Fatal(name, "shares an ID with", other)
		}
		seen[got] = name
	}
}

// Native identifiers keep each conversation on the account that served it.
func TestClientSessionAffinity(t *testing.T) {
	t.Parallel()
	g, person, token := operationTestDB(t)
	g.idempotencyTTL = time.Hour
	var mu sync.Mutex
	var served string
	down := ""
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		served = r.Header.Get("X-Api-Key")
		if r.Header.Get("X-Claude-Code-Session-Id") != "" || r.Header.Get("X-Opencode-Session") != "" {
			t.Error("forwarded a client identifier")
		}
		if served == down {
			w.WriteHeader(503)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"type":"message","content":[],"usage":{"input_tokens":1,"output_tokens":1}}`)
	}))
	defer up.Close()
	configure := func(action string, input any) {
		t.Helper()
		raw, _ := json.Marshal(input)
		if err := g.db.Update(t.Context(), func(s *state) error {
			_, err := g.configure(s, person.Actor, person.Workspace, action, raw, time.Now())
			return err
		}); err != nil {
			t.Fatal(action, err)
		}
	}
	configure("provider.set", map[string]any{"Name": "pool", "RequiresKey": true, "BaseURL": up.URL, "Operations": []string{"/v1/messages"}})
	var routes []route
	for i, name := range []string{"one", "two"} {
		configure("credential.set", map[string]any{"Name": name, "Provider": "pool", "Secret": "secret-" + name})
		r := route{Provider: "pool", Key: name, Model: "m", Context: 100000, Priority: i}
		r.Free = true
		routes = append(routes, r)
	}
	configure("alias.set", alias{Name: "coding", Routes: routes})
	const plain = `{"model":"coding","max_tokens":9,"messages":[{"role":"user","content":"hi"}]}`
	send := func(body, header, value string) string {
		t.Helper()
		r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body))
		r.Header.Set("X-Api-Key", token)
		if header != "" {
			r.Header.Set(header, value)
		}
		w := httptest.NewRecorder()
		g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Header())
		}
		mu.Lock()
		defer mu.Unlock()
		return strings.TrimPrefix(served, "secret-")
	}
	setDown := func(name string) { mu.Lock(); down = name; mu.Unlock() }
	const session = "3e2e0126-4fa9-449e-8f55-deae3aabd422"
	setDown("secret-one")
	if got := send(plain, "X-Claude-Code-Session-Id", session); got != "two" {
		t.Fatal("fallback", got)
	}
	setDown("")
	if got := send(plain, "X-Claude-Code-Session-Id", session); got != "two" {
		t.Fatal("session left the account that served it", got)
	}
	// The same client session in the body reaches the same account.
	body, _ := json.Marshal(map[string]any{
		"model": "coding", "max_tokens": 9, "messages": []any{map[string]string{"role": "user", "content": "hi"}},
		"metadata": map[string]string{"user_id": `{"device_id":"d","session_id":"` + session + `"}`},
	})
	if got := send(string(body), "", ""); got != "two" {
		t.Fatal("body session", got)
	}
	for _, other := range []struct{ header, value string }{{"", ""}, {"X-Claude-Code-Session-Id", "other"}, {"X-Delino-Gateway-Session", "explicit"}} {
		if got := send(plain, other.header, other.value); got != "one" {
			t.Fatal("affinity crossed sessions", other, got)
		}
	}
	if err := g.db.View(t.Context(), func(s *state) error {
		raw, _ := json.Marshal(s)
		if strings.Contains(string(raw), session) {
			t.Error("stored a client identifier")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
