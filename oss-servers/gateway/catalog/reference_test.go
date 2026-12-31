// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/metering"
)

var day = time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)

// document returns a minimal models.dev catalog with one model per curated
// provider. models replaces the models of some providers.
func document(models map[string]string) []byte {
	providers := map[string]json.RawMessage{}
	for _, id := range referenceIDs() {
		body, ok := models[id]
		if !ok {
			body = `{"only":{"id":"only","limit":{"context":10}}}`
		}
		if body != "" {
			providers[id] = json.RawMessage(`{"id":"` + id + `","models":` + body + `}`)
		}
	}
	raw, err := json.Marshal(providers)
	if err != nil {
		panic(err)
	}
	return raw
}

func TestParseReference(t *testing.T) {
	t.Parallel()
	raw := document(map[string]string{
		"openai": `{
			"tiered":{"id":"tiered","name":"ignored","reasoning":true,"tool_call":true,"structured_output":true,"modalities":{"input":["text","image"],"output":["text"]},"limit":{"context":1000000,"output":5},
				"cost":{"input":0.15,"output":1.2e1,"cache_read":0.0028,"cache_write":0,"tiers":[{"input":4,"output":15,"tier":{"type":"context","size":272000}},{"input":3,"cache_read":0.3,"tier":{"type":"context","size":100000}}],"context_over_200k":{"input":9,"output":9}}},
			"old":{"id":"old","status":"deprecated","modalities":{"output":["text"]},"cost":{"input":1,"output":2}},
			"peak":{"id":"peak","cost":{"input":1,"output":2,"tiers":[{"input":9,"tier":{"type":"time","size":5}}]}},
			"vectors":{"id":"vectors","type":"embedding","modalities":{"output":["text"]},"cost":{"input":0.02,"output":0}},
			"picture":{"id":"picture","type":"image","cost":{"input":5,"output":40}}}`,
		"groq": "",
	})
	last := &Reference{Providers: map[string]Section{"groq": {RefreshedAt: day.Add(-48 * time.Hour), Models: map[string]Update{"kept": {ID: "kept"}}}}}
	r, err := ParseReference(raw, last, day)
	if err != nil {
		t.Fatal(err)
	}
	section := r.Providers["openai"]
	if len(section.Models) != 4 || !section.RefreshedAt.Equal(day) {
		t.Fatalf("%+v", section)
	}
	m := section.Models["tiered"]
	want := Rates{InputUSD: "0.00000015", OutputUSD: "0.000012", CachedUSD: "0.0000000028", CacheWriteUSD: "0", Tiers: []metering.PriceTier{
		{AboveInput: 100000, InputUSD: "0.000003", CachedUSD: "0.0000003"}, {AboveInput: 272000, InputUSD: "0.000004", OutputUSD: "0.000015"},
	}}
	if !m.Rates().equal(want) || m.Context != 1000000 || !slices.Equal(m.Features, []string{"streaming", "tools", "structured_outputs", "reasoning", "images"}) {
		t.Fatalf("%+v", m)
	}
	if !section.Models["old"].Deprecated || section.Models["peak"].Rates().known() || len(section.Models["vectors"].Features) != 0 {
		t.Fatalf("%+v", section.Models)
	}
	// A provider that disappears keeps its last good section and its time.
	if s := r.Providers["groq"]; s.Models["kept"].ID == "" || !s.RefreshedAt.Equal(day.Add(-48*time.Hour)) {
		t.Fatalf("%+v", s)
	}
	encoded, err := r.Encode()
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeReference(encoded)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := decoded.Encode()
	if !bytes.Equal(encoded, again) || !decoded.Providers["openai"].Models["tiered"].Rates().equal(want) {
		t.Fatal("the stored form is not stable")
	}
	next := r.Refreshed(day.Add(24 * time.Hour))
	if !next.Providers["openai"].RefreshedAt.Equal(day.Add(24*time.Hour)) || !next.Providers["groq"].RefreshedAt.Equal(day.Add(-48*time.Hour)) || !r.Providers["openai"].RefreshedAt.Equal(day) {
		t.Fatal("a check changed the wrong sections")
	}
}

func TestRejectReference(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string][]byte{
		"empty":           nil,
		"HTML":            []byte("<html>"),
		"array":           []byte("[]"),
		"other object":    []byte(`{"error":"x"}`),
		"string price":    document(map[string]string{"openai": `{"m":{"id":"m","cost":{"input":"cheap"}}}`}),
		"negative price":  document(map[string]string{"openai": `{"m":{"id":"m","cost":{"input":-1}}}`}),
		"absurd price":    document(map[string]string{"openai": `{"m":{"id":"m","cost":{"input":1000001}}}`}),
		"huge exponent":   document(map[string]string{"openai": `{"m":{"id":"m","cost":{"input":1e999}}}`}),
		"text context":    document(map[string]string{"openai": `{"m":{"id":"m","limit":{"context":"big"}}}`}),
		"negative limit":  document(map[string]string{"openai": `{"m":{"id":"m","limit":{"context":-1}}}`}),
		"different ID":    document(map[string]string{"openai": `{"m":{"id":"n"}}`}),
		"invalid tier":    document(map[string]string{"openai": `{"m":{"id":"m","cost":{"input":1,"tiers":[{"input":2,"tier":{"type":"context","size":0}}]}}}`}),
		"no models":       document(map[string]string{"openai": `{}`}),
		"tool type":       document(map[string]string{"openai": `{"m":{"id":"m","tool_call":"yes"}}`}),
		"truncated":       document(nil)[:200],
		"above the limit": bytes.Repeat([]byte(" "), MaxReferenceBytes+1),
	} {
		if r, err := ParseReference(raw, nil, day); r != nil || !errors.Is(err, ErrReference) {
			t.Errorf("%s: %v %v", name, r, err)
		}
	}
	for _, raw := range []string{"", "{}\n", `{"ID":"m"}` + "\n", `{"Provider":"p"}` + "\n", `{"Provider":"p","RefreshedAt":"2026-05-01T00:00:00Z"}` + "\n" + `{"ID":"m","InputUSD":"x"}` + "\n", `{"Provider":"p","RefreshedAt":"2026-05-01T00:00:00Z","Other":1}` + "\n"} {
		if _, err := DecodeReference([]byte(raw)); err == nil {
			t.Errorf("accepted stored form %q", raw)
		}
	}
}

func TestPerToken(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"": "", "0": "0", "0.0": "0", "1": "0.000001", "2.5": "0.0000025", "0.0028": "0.0000000028", "1e-7": "0.0000000000001", "1E2": "0.0001", "1000000": "1", "0.1": "0.0000001"} {
		if got, err := perToken(json.Number(in)); got != want || err != nil {
			t.Errorf("%s: %s %v", in, got, err)
		}
	}
}

func TestEmbeddedReference(t *testing.T) {
	t.Parallel()
	r := EmbeddedReference()
	if got := slices.Sorted(maps.Keys(r.Providers)); !slices.Equal(got, referenceIDs()) {
		t.Fatalf("the snapshot covers %v. Run go generate ./oss-servers/gateway/catalog", got)
	}
	for id, s := range r.Providers {
		if len(s.Models) == 0 || s.RefreshedAt.IsZero() {
			t.Errorf("empty section %s", id)
		}
	}
	if len(embeddedReference) > 1<<20 {
		t.Fatalf("the snapshot has %d bytes", len(embeddedReference))
	}
	if m := r.Providers["anthropic"].Models["claude-haiku-5-5"]; len(m.Tiers) != 1 || m.CacheWriteUSD == "" {
		t.Fatalf("%+v", m)
	}
}

func TestMapBaseURL(t *testing.T) {
	t.Parallel()
	for base, want := range map[string]Mapping{
		"https://api.openai.com":                     {"openai", Metered},
		"https://api.openai.com/v1/":                 {"openai", Metered},
		"https://api.deepseek.com":                   {"deepseek", Metered},
		"https://opencode.ai/inference/go/openai":    {"opencode-go", Subscription},
		"https://opencode.ai/inference/go/anthropic": {"opencode-go", Subscription},
		"https://opencode.ai/inference/openai":       {},
		"https://api.openai.com.example.org":         {},
		"https://example.org/https://api.openai.com": {},
		"http://api.openai.com":                      {},
		"http://127.0.0.1:11434":                     {},
		"https://api.jina.ai":                        {},
		"":                                           {},
	} {
		if got, ok := MapBaseURL(base); got != want || ok != (want != Mapping{}) {
			t.Errorf("%s: %+v", base, got)
		}
	}
}

func TestDownloadReference(t *testing.T) {
	t.Parallel()
	var mode string
	var seen http.Header
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		switch mode {
		case "redirect":
			http.Redirect(w, r, "/other", http.StatusFound)
			return
		case "error":
			http.Error(w, "private diagnostic", 500)
			return
		case "html":
			w.Header().Set("Content-Type", "text/html")
		case "large":
			w.Header().Set("Content-Type", "application/json")
			io.Copy(w, io.LimitReader(zeros{}, MaxReferenceBytes+10))
			return
		default:
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
		}
		w.Header().Set("ETag", `"v1"`)
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		io.WriteString(w, "{}")
	}))
	defer server.Close()
	raw, tag, err := DownloadReference(t.Context(), server.Client(), server.URL, "")
	if err != nil || string(raw) != "{}" || tag != `"v1"` {
		t.Fatal(raw, tag, err)
	}
	for name := range seen {
		if !slices.Contains([]string{"User-Agent", "Accept", "Accept-Encoding"}, name) {
			t.Errorf("the request sends %s", name)
		}
	}
	if seen.Get("User-Agent") != "delino-gateway" {
		t.Error(seen.Get("User-Agent"))
	}
	if _, tag, err := DownloadReference(t.Context(), server.Client(), server.URL, `"v1"`); tag != `"v1"` || !errors.Is(err, ErrNotModified) {
		t.Fatal(tag, err)
	}
	for m, want := range map[string]error{"redirect": ErrUnavailable, "error": ErrUnavailable, "html": ErrReference, "large": ErrReference} {
		mode = m
		if _, _, err := DownloadReference(t.Context(), server.Client(), server.URL, ""); !errors.Is(err, want) || strings.Contains(err.Error(), "private") {
			t.Errorf("%s: %v", m, err)
		}
	}
	for source, want := range map[string]bool{"https://mirror.example.org/api.json": true, "https://mirror.example.org/a?token=x": true, "http://mirror.example.org": false, "https://u:p@mirror.example.org": false, "https:///x": false, "file:///etc/passwd": false, "ftp://x": false} {
		if ValidSource(source) != want {
			t.Error(source)
		}
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

func TestDownloadSchedule(t *testing.T) {
	t.Parallel()
	var d Download
	now := day
	for i, minimum := range []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 16 * time.Hour, 24 * time.Hour, 24 * time.Hour} {
		if !d.Claim(now) || d.Claim(now) || d.Failures != i+1 {
			t.Fatalf("attempt %d: %+v", i, d)
		}
		if delay := d.NextAttempt.Sub(now); delay < minimum || delay > minimum+minimum/20 {
			t.Fatalf("attempt %d waits %s", i, delay)
		}
		now = d.NextAttempt
	}
	attempt := now
	d.Claim(attempt)
	d.Finish(attempt.Add(-time.Hour), now)
	if d.Failures == 0 {
		t.Fatal("an old attempt finished a newer claim")
	}
	d.Finish(attempt, now)
	if d.Failures != 0 || d.NextAttempt.Sub(now) < 24*time.Hour || d.NextAttempt.Sub(now) > 26*time.Hour {
		t.Fatalf("%+v", d)
	}
}
