// SPDX-License-Identifier: Apache-2.0

// Package catalog keeps provider discovery separate from verified routing facts.
package catalog

import (
	_ "embed"
	"encoding/csv"
	"slices"
	"strings"

	"github.com/delinoio/mono/oss-servers/gateway/plans"
)

//go:generate go run ./snapshot

//go:embed providers.csv
var snapshot string

// Listing preserves the original identity even when provider names differ.
// A published data center location is not a processing-region guarantee.
type Listing struct {
	Date, Source, ID, Name, URL             string
	DataCenters, PrivacyPolicy, Description string
}

type Preset struct {
	ID, Name string
	Listings []Listing
	*ProviderDefaults
	// The remaining fields describe a preset with setup defaults. Presets with
	// the same Service accept one key and share one upstream account.
	Kind        Kind   `json:",omitempty"`
	ModelsDevID string `json:",omitempty"`
	KeyURL      string `json:",omitempty"`
	Service     string `json:",omitempty"`
	// Plans lists the documented tiers with their fee and usage windows.
	Plans []plans.Plan `json:",omitempty"`
	// Null evidence means unknown. These links point to vendor documentation.
	// No request may use a preset as proof of a capability or grant.
	References map[string]string
}

var required = map[string]string{
	"openrouter": "OpenRouter", "litellm": "LiteLLM", "openai": "OpenAI",
	"anthropic": "Anthropic", "gemini": "Google Gemini", "cohere": "Cohere",
	"mistral": "Mistral", "perplexity": "Perplexity",
}

// Preserve separate services from one vendor (e.g. Gemini API and Vertex AI).
var aliases = map[string]string{
	"google-ai-studio": "gemini", "vertex-ai": "google-vertex", "bedrock": "amazon-bedrock",
	"litellm-proxy": "litellm", "black-forest-labs-img-edit": "black-forest-labs",
	"featherless-ai": "featherless", "fireworks-ai": "fireworks", "friendliai": "friendli",
	"gmi": "gmicloud", "moonshot": "moonshotai", "ragflow-vector-store": "ragflow",
	"runwayml": "runway", "together-ai": "together", "voyage": "voyageai",
	"xiaomi-mimo": "xiaomi", "zai": "z-ai",
}

func references(id string) map[string]string {
	switch id {
	case "openrouter":
		return map[string]string{
			"API":       "https://openrouter.ai/openapi.json",
			"Pricing":   "https://openrouter.ai/api/v1/models",
			"Retention": "https://openrouter.ai/docs/guides/privacy/data-collection",
			"Quota":     "https://openrouter.ai/docs/api/reference/limits",
			"Billing":   "https://openrouter.ai/docs/api/api-reference/credits/get-remaining-credits",
		}
	case "litellm":
		return map[string]string{
			"API":     "https://docs.litellm.ai/docs/supported_endpoints",
			"Pricing": "https://models.litellm.ai/",
		}
	case "openai":
		return map[string]string{
			"API":       "https://platform.openai.com/docs/api-reference",
			"Pricing":   "https://openai.com/api/pricing/",
			"Quota":     "https://platform.openai.com/docs/guides/rate-limits",
			"Retention": "https://platform.openai.com/docs/guides/your-data",
			"Billing":   "https://platform.openai.com/docs/api-reference/usage",
		}
	case "anthropic":
		return map[string]string{
			"API":     "https://platform.claude.com/docs/en/api/overview",
			"Pricing": "https://platform.claude.com/docs/en/about-claude/pricing",
			"Quota":   "https://platform.claude.com/docs/en/api/rate-limits",
		}
	case "gemini":
		return map[string]string{
			"API":     "https://ai.google.dev/api",
			"Pricing": "https://ai.google.dev/gemini-api/docs/pricing",
			"Regions": "https://ai.google.dev/gemini-api/docs/available-regions",
			"Quota":   "https://ai.google.dev/gemini-api/docs/rate-limits",
		}
	case "cohere":
		return map[string]string{
			"API":     "https://docs.cohere.com/reference/about",
			"Pricing": "https://cohere.com/pricing",
		}
	case "mistral":
		return map[string]string{
			"API":     "https://docs.mistral.ai/api/",
			"Pricing": "https://mistral.ai/pricing",
		}
	case "perplexity":
		return map[string]string{
			"API":     "https://docs.perplexity.ai/",
			"Pricing": "https://docs.perplexity.ai/docs/getting-started/pricing",
		}
	}
	return nil
}

// Search matches all original names and provider identifiers, including aliases.
// A query equal to an alias name also returns its canonical preset.
func Search(query string) []Preset {
	query = strings.ToLower(strings.TrimSpace(query))
	rows, err := csv.NewReader(strings.NewReader(snapshot)).ReadAll()
	if err != nil || len(rows) < 2 || len(rows[0]) != 8 {
		panic("invalid embedded provider snapshot")
	}
	presets := make(map[string]*Preset)
	for id, name := range required {
		presets[id] = &Preset{ID: id, Name: name, Listings: []Listing{{Source: "required", ID: id, Name: name, Date: rows[1][0]}}, References: references(id)}
	}
	for id, s := range setups {
		if s.name != "" {
			presets[id] = &Preset{ID: id, Name: s.name, Listings: []Listing{{Source: "curated", ID: id, Name: s.name, URL: s.guide, Date: rows[1][0]}}}
		}
	}
	for _, row := range rows[1:] {
		entry := Listing{row[0], row[1], row[2], row[3], row[4], row[5], row[6], row[7]}
		id := strings.ToLower(strings.ReplaceAll(entry.ID, "_", "-"))
		if canonical, ok := aliases[id]; ok {
			id = canonical
		}
		if presets[id] == nil {
			presets[id] = &Preset{ID: id, Name: entry.Name}
		}
		p := presets[id]
		p.Listings = append(p.Listings, entry)
	}
	// An alias name can differ from every raw listing ID, such as together-ai for
	// together_ai, so it is not necessarily part of the text matched below.
	aliased := aliases[query]
	found := []Preset{}
	for _, p := range presets {
		if p.ID != aliased && !slices.ContainsFunc(p.Listings, func(l Listing) bool {
			return strings.Contains(strings.ToLower(p.ID+" "+l.Name+" "+l.ID), query)
		}) {
			continue
		}
		if setup, ok := setups[p.ID]; ok {
			defaults := setup.defaults()
			p.ProviderDefaults = &defaults
			p.Kind, p.ModelsDevID, p.KeyURL, p.Service = setup.kind, setup.modelsDev, setup.keyURL, setup.service
			p.Plans = setup.tiers()
			if p.References == nil {
				p.References = make(map[string]string)
			}
			p.References["Setup"] = setup.guide
			if setup.policy != "" {
				p.References["Policy"] = setup.policy
			}
			if setup.usageGuide != "" {
				p.References["Usage"] = setup.usageGuide
			}
		}
		found = append(found, *p)
	}
	slices.SortFunc(found, func(a, b Preset) int {
		if a.ProviderDefaults != nil && b.ProviderDefaults == nil {
			return -1
		}
		if a.ProviderDefaults == nil && b.ProviderDefaults != nil {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return found
}
