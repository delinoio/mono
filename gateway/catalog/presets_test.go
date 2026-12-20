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
	got := Search("  GOOGLE AI STUDIO  ")
	if len(got) != 1 || got[0].ID != "gemini" || len(got[0].Listings) != 3 {
		t.Fatalf("unexpected aliases: %+v", got)
	}
	if len(Search("vertex_ai")) != 1 || Search("vertex_ai")[0].ID == "gemini" {
		t.Fatal("merged independent services")
	}
}
