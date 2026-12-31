// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"slices"
	"strings"
	"testing"
)

func TestSearchByAliasName(t *testing.T) {
	t.Parallel()
	for alias, id := range aliases {
		for _, query := range []string{alias, "  " + strings.ToUpper(alias) + "  "} {
			if !slices.ContainsFunc(Search(query), func(p Preset) bool { return p.ID == id }) {
				t.Errorf("Search(%q) does not return %q", query, id)
			}
		}
	}
	for _, query := range []string{"unknown-provider", "together-ai-unknown"} {
		if got := Search(query); len(got) != 0 {
			t.Errorf("Search(%q) returned %d presets", query, len(got))
		}
	}
}
