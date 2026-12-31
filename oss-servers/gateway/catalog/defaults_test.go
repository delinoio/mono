// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/delinoio/mono/oss-servers/gateway/native"
)

func TestCuratedPresetMetadata(t *testing.T) {
	t.Parallel()
	// models.dev does not list these vendors.
	unlisted := []string{"jina-ai", "voyageai"}
	services := map[string][]Preset{}
	subscriptions := 0
	for _, p := range Search("") {
		if p.ProviderDefaults == nil {
			if p.Kind != "" || p.ModelsDevID != "" || p.KeyURL != "" || p.Service != "" {
				t.Errorf("setup metadata without defaults: %s", p.ID)
			}
			continue
		}
		local := strings.HasPrefix(p.BaseURL, "http://127.0.0.1:")
		if p.Kind != Metered && p.Kind != Subscription {
			t.Errorf("%s has kind %q", p.ID, p.Kind)
		}
		if local != (p.KeyURL == "") || !local && !strings.HasPrefix(p.KeyURL, "https://") {
			t.Errorf("%s has key page %q", p.ID, p.KeyURL)
		}
		if (p.ModelsDevID == "") != (local || slices.Contains(unlisted, p.ID)) {
			t.Errorf("%s has models.dev ID %q", p.ID, p.ModelsDevID)
		}
		if p.Kind == Subscription {
			subscriptions++
			if !strings.HasPrefix(p.References["Policy"], "https://") {
				t.Errorf("%s does not link its usage policy", p.ID)
			}
		}
		if p.Service != "" {
			services[p.Service] = append(services[p.Service], p)
		}
		// Dispatch appends the versioned path, so a base must stop before it.
		if u, err := url.Parse(p.BaseURL); err != nil || strings.HasSuffix(u.Path, "/") || strings.HasSuffix(u.Path, "/v1") {
			t.Errorf("%s has base %q", p.ID, p.BaseURL)
		}
	}
	if subscriptions == 0 {
		t.Fatal("no subscription presets")
	}
	for name, group := range services {
		seen := map[string]bool{}
		for _, p := range group {
			if p.KeyURL != group[0].KeyURL || p.ModelsDevID != group[0].ModelsDevID || p.Kind != group[0].Kind {
				t.Errorf("%s presets do not share one account", name)
			}
			for _, op := range p.Operations {
				if op != models && seen[op] {
					t.Errorf("%s offers %s twice", name, op)
				}
				seen[op] = true
			}
		}
		if len(group) < 2 {
			t.Errorf("service %s has one preset", name)
		}
	}
}

func TestSubscriptionPresets(t *testing.T) {
	t.Parallel()
	found := Search("opencode-go")
	if len(found) != 2 {
		t.Fatalf("%+v", found)
	}
	for _, p := range found {
		if p.SessionHeader != native.OpenCodeSession || !p.ForwardUserAgent || p.Service != "opencode-go" || p.Kind != Subscription {
			t.Errorf("%+v", p)
		}
	}
	// Presets that need no special header keep their previous JSON form.
	raw, err := json.Marshal(Search("cerebras")[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Auth", "SessionHeader", "ForwardUserAgent", "Service"} {
		if strings.Contains(string(raw), `"`+name+`"`) {
			t.Errorf("unexpected field %s", name)
		}
	}
}

func TestOrigins(t *testing.T) {
	t.Parallel()
	origins := Origins()
	for _, want := range []string{"https://api.openai.com", "https://opencode.ai", "https://api.minimax.io"} {
		if !slices.Contains(origins, want) {
			t.Errorf("missing %s", want)
		}
	}
	for i, origin := range origins {
		if u, err := url.Parse(origin); err != nil || u.Scheme != "https" || u.Path != "" || u.Hostname() == "127.0.0.1" || slices.Contains(origins[:i], origin) {
			t.Errorf("unexpected origin %s", origin)
		}
	}
}
