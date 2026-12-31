// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"encoding/csv"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEveryListingIsSearchable(t *testing.T) {
	t.Parallel()
	rows, err := csv.NewReader(strings.NewReader(snapshot)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	presets := Search("")
	counts := map[string]int{}
	seen := map[string]bool{}
	for _, p := range presets {
		if seen[p.ID] || p.ID == "" || p.Name == "" || len(p.Listings) == 0 {
			t.Fatalf("invalid preset %+v", p)
		}
		seen[p.ID] = true
		for _, e := range p.Listings {
			counts[e.Source]++
			if _, err := time.Parse(time.DateOnly, e.Date); err != nil {
				t.Fatal(err)
			}
			if e.Source != "required" && !strings.HasPrefix(e.URL, "https://") {
				t.Fatalf("missing source URL: %+v", e)
			}
			if !slices.ContainsFunc(Search(e.ID), func(match Preset) bool { return match.ID == p.ID && slices.Contains(match.Listings, e) }) {
				t.Fatalf("listing lost: %+v", e)
			}
		}
	}
	if counts["litellm"] == 0 || counts["openrouter"] == 0 || counts["required"] != 8 || counts["litellm"]+counts["openrouter"] != len(rows)-1 {
		t.Fatalf("incomplete snapshot: %v", counts)
	}
	t.Logf("%d presets from %v", len(presets), counts)
}

func TestNormalizeSources(t *testing.T) {
	t.Parallel()
	got := Search("  GOOGLE AI STUDIO  ")
	if len(got) != 1 || got[0].ID != "gemini" || len(got[0].Listings) != 3 {
		t.Fatalf("unexpected aliases: %+v", got)
	}
	if len(Search("vertex_ai")) != 1 || Search("vertex_ai")[0].ID == "gemini" {
		t.Fatal("merged independent services")
	}
}

func TestSetupCoverage(t *testing.T) {
	t.Parallel()
	ready := 0
	manual := false
	for _, p := range Search("") {
		if p.ProviderDefaults == nil {
			manual = true
			if _, ok := required[p.ID]; ok {
				t.Errorf("missing required setup for %s", p.ID)
			}
			continue
		}
		ready++
		if manual {
			t.Fatalf("setup %s sorted after manual entries", p.ID)
		}
		if len(p.Operations) == 0 || !strings.HasPrefix(p.References["Setup"], "https://") {
			t.Errorf("incomplete setup for %s", p.ID)
		}
		if !strings.HasPrefix(p.BaseURL, "http://127.0.0.1:") && (!p.RequiresKey || !strings.HasPrefix(p.BaseURL, "https://")) {
			t.Errorf("expected HTTPS and a key for %s", p.ID)
		}
	}
	if ready != len(setups) {
		t.Fatalf("only %d of %d setups are discoverable", ready, len(setups))
	}
}

func TestSetupAliases(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ query, id, baseURL, path string }{
		{"google-ai-studio", "gemini", "https://generativelanguage.googleapis.com", "/v1beta/models/{model}:generateContent"},
		{"anthropic", "anthropic", "https://api.anthropic.com", "/v1/messages"},
		{"openrouter", "openrouter", "https://openrouter.ai/api", "/v1/chat/completions"},
		{"litellm_proxy", "litellm", "http://127.0.0.1:4000", "/v1/chat/completions"},
		{"fireworks_ai", "fireworks", "https://api.fireworks.ai/inference", "/v1/chat/completions"},
	} {
		if !slices.ContainsFunc(Search(tc.query), func(p Preset) bool {
			return p.ID == tc.id && p.ProviderDefaults != nil && p.BaseURL == tc.baseURL && slices.Contains(p.Operations, tc.path)
		}) {
			t.Errorf("missing setup for %s", tc.query)
		}
	}
	if p := Search("vertex_ai")[0]; p.ProviderDefaults != nil {
		t.Fatalf("unexpected defaults for %s", p.ID)
	}
}
