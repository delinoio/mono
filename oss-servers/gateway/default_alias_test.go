// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// A model-less call on an inference path must route like the call that names
// the default alias, and must stay rejected when there is no default alias.
func TestDefaultAliasForModellessCalls(t *testing.T) {
	t.Parallel()
	g, person, token := operationTestDB(t)
	g.idempotencyTTL = 24 * time.Hour
	ctx := t.Context()
	var mu sync.Mutex
	var bodies []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		requestNumber := len(bodies)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"id":"resp_upstream_%d","object":"response","choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2,"input_tokens":3,"output_tokens":2}}`, requestNumber)
	}))
	defer up.Close()
	upstream := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(bodies)
	}
	// Embeddings is left out of the second provider to check that a model-less
	// call obeys the operation permission of the default alias.
	const operations = `["/v1/chat/completions","/v1/embeddings","/v1/messages","/v1/responses","/v1/audio/speech"]`
	if err := g.db.Update(ctx, func(s *state) error {
		for _, input := range []struct{ action, raw string }{
			{"provider.set", `{"Name":"loop","BaseURL":"` + up.URL + `","Operations":` + operations + `}`},
			{"provider.set", `{"Name":"chat","BaseURL":"` + up.URL + `","Operations":["/v1/chat/completions"]}`},
			{"alias.set", `{"Name":"coding","Routes":[{"Provider":"loop","Model":"model-actual","Context":2048,"InputUSD":"0.000001","OutputUSD":"0.000001"}]}`},
			{"alias.set", `{"Name":"chat-only","Routes":[{"Provider":"chat","Model":"chat-actual","Context":2048,"InputUSD":"0.000001","OutputUSD":"0.000001"}]}`},
		} {
			if _, err := g.configure(s, person.Actor, person.Workspace, input.action, []byte(input.raw), time.Now()); err != nil {
				t.Errorf("%s: %v", input.action, err)
				return err
			}
		}
		s.space(person.Workspace).Config.AllowUnknownPrice = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	setDefault := func(name string) {
		t.Helper()
		if err := g.db.Update(ctx, func(s *state) error {
			sp := s.space(person.Workspace)
			sp.Config.DefaultAlias = name
			sp.Epoch++
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	send := func(path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
		return w
	}
	outcome := func(w *httptest.ResponseRecorder) (int, string) {
		return w.Code, w.Header().Get("X-Delino-Gateway-Code")
	}
	trace := func(id string) (trace, bool) {
		t.Helper()
		var out trace
		var found bool
		if err := g.db.View(ctx, func(s *state) error {
			if v := s.Requests[id]; v != nil {
				out, found = *v, true
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out, found
	}

	cases := []struct{ path, fields string }{
		{"/v1/chat/completions", `"messages":[{"role":"user","content":"hi"}]`},
		{"/v1/embeddings", `"input":"hi"`},
		{"/v1/messages", `"max_tokens":8,"messages":[{"role":"user","content":"hi"}]`},
		{"/v1/responses", `"input":"hi"`},
		{"/v1/audio/speech", `"input":"hi","voice":"alloy"`},
	}
	setDefault("coding")
	for _, c := range cases {
		before := len(upstream())
		bare := send(c.path, `{`+c.fields+`}`)
		named := send(c.path, `{"model":"coding",`+c.fields+`}`)
		if bare.Code != 200 || named.Code != 200 {
			status, code := outcome(bare)
			t.Errorf("%s: model-less %d %s, named %d", c.path, status, code, named.Code)
			continue
		}
		sent := upstream()[before:]
		if len(sent) != 2 || sent[0] != sent[1] || !strings.Contains(sent[0], `"model":"model-actual"`) {
			t.Errorf("%s: upstream bodies %q", c.path, sent)
		}
		got, ok := trace(bare.Header().Get("X-Request-ID"))
		want, _ := trace(named.Header().Get("X-Request-ID"))
		if !ok || got.Alias != "coding" || got.Model != "model-actual" || got.MicroUSD != want.MicroUSD || got.Tokens != want.Tokens || got.Estimated != want.Estimated || got.Maximum != want.Maximum {
			t.Errorf("%s: model-less trace %+v, named %+v", c.path, got, want)
		}
	}

	// The operation permission applies to the default alias as to a named one.
	setDefault("chat-only")
	before := len(upstream())
	bareStatus, bareCode := outcome(send("/v1/embeddings", `{"input":"hi"}`))
	namedStatus, namedCode := outcome(send("/v1/embeddings", `{"model":"chat-only","input":"hi"}`))
	if bareStatus != namedStatus || bareCode != namedCode || bareStatus == 200 || len(upstream()) != before {
		t.Errorf("permission: model-less %d %s, named %d %s", bareStatus, bareCode, namedStatus, namedCode)
	}

	setDefault("")
	for _, c := range cases {
		before := len(upstream())
		w := send(c.path, `{`+c.fields+`}`)
		if status, code := outcome(w); status != 400 || code != "invalid_request" {
			t.Errorf("%s without a default alias: %d %s", c.path, status, code)
		}
		if _, ok := trace(w.Header().Get("X-Request-ID")); ok || len(upstream()) != before {
			t.Errorf("%s without a default alias was recorded or forwarded", c.path)
		}
	}
}
