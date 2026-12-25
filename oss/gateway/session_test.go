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

	"github.com/delinoio/mono/oss/gateway/routing"
)

func TestOpenCodeSession(t *testing.T) {
	key := []byte("installation-key")
	req := routing.Request{Workspace: "w", Key: "k", Session: "private-session"}
	c := routing.Candidate{Account: "go/one"}
	const base = "https://opencode.ai/inference/go"
	id := openCodeSession(key, base, req, c)
	if len(id) != 68 || !strings.HasPrefix(id, "ses_") || id != openCodeSession(key, "https://OpenCode.ai", req, c) {
		t.Fatal(id)
	}
	for name, change := range map[string]func(*routing.Request, *routing.Candidate){
		"workspace": func(r *routing.Request, _ *routing.Candidate) { r.Workspace = "x" },
		"key":       func(r *routing.Request, _ *routing.Candidate) { r.Key = "x" },
		"session":   func(r *routing.Request, _ *routing.Candidate) { r.Session = "x" },
		"account":   func(_ *routing.Request, c *routing.Candidate) { c.Account = "x" },
	} {
		r, other := req, c
		change(&r, &other)
		if got := openCodeSession(key, base, r, other); got == id || got == "" {
			t.Fatal("not separated by", name)
		}
	}
	for _, url := range []string{"https://api.openai.com", "https://opencode.ai.example.com", "https://api.opencode.ai", "", "://"} {
		if got := openCodeSession(key, url, req, c); got != "" {
			t.Fatal("identifier for", url)
		}
	}
	req.Session = ""
	if openCodeSession(key, base, req, c) != "" {
		t.Fatal("invented a session")
	}
}

// Native identifiers keep each conversation on the account that served it.
func TestClientSessionAffinity(t *testing.T) {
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
