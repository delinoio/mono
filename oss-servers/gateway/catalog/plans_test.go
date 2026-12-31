// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"net/url"
	"reflect"
	"slices"
	"testing"

	"github.com/delinoio/mono/oss-servers/gateway/plans"
)

func TestDocumentedPlans(t *testing.T) {
	t.Parallel()
	services := map[string]setup{}
	for id, s := range setups {
		for _, p := range append(s.tiers(), plans.Plan{Windows: s.windows}) {
			if err := p.Validate(); err != nil {
				t.Errorf("%s: %v %+v", id, err, p)
			}
		}
		if s.kind != Subscription && (s.plans != nil || s.windows != nil || s.usage != nil) {
			t.Errorf("%s has a plan but charges for each token", id)
		}
		if (s.usage != nil) != (s.usageGuide != "") {
			t.Errorf("%s does not link the documentation of its usage API", id)
		}
		if s.usage != nil {
			usage, _ := url.Parse(s.usage.URL)
			if base, _ := url.Parse(s.baseURL); usage.Host != base.Host || usage.Scheme != "https" {
				t.Errorf("%s sends its key to a different host: %s", id, s.usage.URL)
			}
		}
		if s.service == "" {
			continue
		}
		first, seen := services[s.service]
		if !seen {
			services[s.service] = s
			continue
		}
		a, _ := url.Parse(first.baseURL)
		b, _ := url.Parse(s.baseURL)
		if a.Host != b.Host || !reflect.DeepEqual(first.plans, s.plans) || !reflect.DeepEqual(first.windows, s.windows) || first.usage != s.usage {
			t.Errorf("the presets of %s do not describe one account", s.service)
		}
	}
}

func TestServicePresets(t *testing.T) {
	t.Parallel()
	for name, want := range map[string][]string{
		"opencode-go": {"opencode-go", "opencode-go-anthropic"}, "opencode-go-anthropic": {"opencode-go", "opencode-go-anthropic"},
		"openai": {"openai"}, "kimi-code": {"kimi-code"}, "ollama": nil, "unknown": nil, "": nil,
	} {
		var got []string
		for _, p := range ServicePresets(name) {
			got = append(got, p.ID)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", name, got, want)
		}
	}
}

func TestCompletePlan(t *testing.T) {
	t.Parallel()
	const base = "https://opencode.ai/inference/go/openai/v1/"
	if p := CompletePlan(base, plans.Plan{}); p.FeeUSD != "" || len(p.Windows) != 3 {
		t.Fatalf("%+v", p)
	}
	if p := CompletePlan(base, plans.Plan{Name: "GO"}); p.FeeUSD != "10" {
		t.Fatalf("%+v", p)
	}
	// A longer term has a different price, and a person's own value wins.
	if p := CompletePlan(base, plans.Plan{Name: "Go", CycleMonths: 12}); p.FeeUSD != "" {
		t.Fatalf("%+v", p)
	}
	if p := CompletePlan(base, plans.Plan{Name: "Go", FeeUSD: "9", Windows: []plans.Window{}}); p.FeeUSD != "9" || len(p.Windows) != 0 {
		t.Fatalf("%+v", p)
	}
	if p := CompletePlan("https://api.minimax.io", plans.Plan{Name: "Build"}); len(p.Windows) != 2 {
		t.Fatalf("%+v", p)
	}
	if p := CompletePlan("https://api.openai.com", plans.Plan{}); !p.Empty() {
		t.Fatalf("%+v", p)
	}
	if _, ok := UsageReporter("https://opencode.ai.example.org/inference/go/openai"); ok {
		t.Fatal("a strange host has a usage API")
	}
	if r, ok := UsageReporter(base); !ok || r.URL != plans.OpenCodeGo.URL {
		t.Fatal("missing usage API")
	}
}
