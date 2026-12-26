// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/config"
)

func TestSubscriptionConnection(t *testing.T) {
	t.Parallel()
	g, person, token := operationTestDB(t)
	sent := make(chan http.Header, 1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent <- r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"resp_upstream","object":"response","usage":{"input_tokens":3,"output_tokens":2}}`)
	}))
	defer up.Close()
	if err := g.db.Update(t.Context(), func(s *state) error {
		for _, input := range []struct{ action, raw string }{
			{"provider.set", `{"Name":"plan","BaseURL":"` + up.URL + `","RequiresKey":true,"Auth":"bearer","SessionHeader":"x-opencode-session","ForwardUserAgent":true,"Operations":["/v1/messages","/v1/responses"]}`},
			{"provider.set", `{"Name":"plain","BaseURL":"` + up.URL + `","RequiresKey":true,"Operations":["/v1/messages"]}`},
			{"credential.set", `{"Name":"plan-key","Provider":"plan","Secret":"plan-secret"}`},
			{"credential.set", `{"Name":"plain-key","Provider":"plain","Secret":"plain-secret"}`},
			{"alias.set", `{"Name":"plan","Routes":[{"Provider":"plan","Key":"plan-key","Model":"m","Context":2048,"Free":true}]}`},
			{"alias.set", `{"Name":"plain","Routes":[{"Provider":"plain","Key":"plain-key","Model":"m","Context":2048,"Free":true}]}`},
		} {
			if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), time.Now()); err != nil {
				t.Fatal(input, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	send := func(path, body string, headers ...string) http.Header {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Header(), w.Body)
		}
		return <-sent
	}
	const header = "X-Opencode-Session"
	messages := func(model, turns string) string {
		return `{"model":"` + model + `","max_tokens":8,"messages":[` + turns + `]}`
	}
	first := send("/v1/messages", messages("plan", `{"role":"user","content":"private question"}`), "User-Agent", "coding-tool/1.2")
	id := first.Get(header)
	if first.Get("Authorization") != "Bearer plan-secret" || first.Get("X-Api-Key") != "" || first.Get("User-Agent") != "coding-tool/1.2" || !regexp.MustCompile(`^ses_[0-9a-f]{64}$`).MatchString(id) {
		t.Fatal(first)
	}
	next := send("/v1/messages", messages("plan", `{"role":"user","content":"private question"},{"role":"assistant","content":"a"},{"role":"user","content":"b"}`))
	if next.Get(header) != id || next.Get("User-Agent") != "delino-gateway" {
		t.Fatal("the next turn changed its session or invented a client", next)
	}
	if other := send("/v1/messages", messages("plan", `{"role":"user","content":"other"}`)); other.Get(header) == id {
		t.Fatal("two conversations share one session")
	}
	named := send("/v1/responses", `{"model":"plan","input":"one"}`, "X-Delino-Gateway-Session", "ticket-7")
	if again := send("/v1/responses", `{"model":"plan","input":"two"}`, "X-Delino-Gateway-Session", "ticket-7"); again.Get(header) != named.Get(header) || strings.Contains(again.Get(header), "ticket") {
		t.Fatal("the named session is unstable or disclosed", again)
	}
	plain := send("/v1/messages", messages("plain", `{"role":"user","content":"hi"}`), "User-Agent", "coding-tool/1.2")
	// The identifier that a coding agent sends keeps the conversation when its
	// first message changes, and never reaches the provider.
	agent := send("/v1/messages", messages("plan", `{"role":"user","content":"compacted"}`), "X-Claude-Code-Session-Id", "agent-session")
	if again := send("/v1/messages", messages("plan", `{"role":"user","content":"other"}`), "X-Claude-Code-Session-Id", "agent-session"); again.Get(header) != agent.Get(header) || again.Get(header) == id || again.Get("X-Claude-Code-Session-Id") != "" {
		t.Fatal("the client session is unstable or forwarded", again)
	}
	if plain.Get("X-Api-Key") != "plain-secret" || plain.Get("Authorization") != "" || plain.Get(header) != "" || plain.Get("User-Agent") == "coding-tool/1.2" {
		t.Fatal("a provider without these settings changed", plain)
	}
}

func TestConversationStart(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]string{
		`{"messages":[{"role":"system","content":"today"},{"role":"user","content":"a"},{"role":"user","content":"b"}]}`: `{"role":"user","content":"a"}`,
		`{"input":"text"}`: `"text"`,
		`{"input":[{"type":"reasoning"},{"role":"user","content":"a"}]}`: `{"role":"user","content":"a"}`,
		`{"input":[1,2]}`: "",
		`{}`:              "",
		`not json`:        "",
	} {
		if got := conversationStart([]byte(body)); got != want {
			t.Errorf("%s: %q", body, got)
		}
	}
}

func TestConnectionSettings(t *testing.T) {
	t.Parallel()
	s := &state{}
	for _, invalid := range []string{`"Auth":"basic"`, `"SessionHeader":"Authorization"`} {
		settingsCall(t, s, "w", "provider.set", json.RawMessage(`{"Name":"p","BaseURL":"https://api.example.org",`+invalid+`}`), false)
	}
	settingsCall(t, s, "w", "provider.set", json.RawMessage(`{"Name":"p","BaseURL":"https://api.example.org","Auth":"bearer","SessionHeader":"x-opencode-session","ForwardUserAgent":true}`), true)
	doc, _ := json.Marshal(settingsCall(t, s, "w", "config.get", json.RawMessage("{}"), true))
	if p := settingsCall(t, s, "w", "config.preview", map[string]string{"YAML": string(doc)}, true).(config.Preview); len(p.Changes) != 0 {
		t.Fatal(p.Changes)
	}
}
