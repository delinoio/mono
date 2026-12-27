// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"errors"
	"strings"
	"testing"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

// The limit of model IDs counts bytes, so a rejection must state bytes.
func TestModelIDLimitCountsBytes(t *testing.T) {
	t.Parallel()
	for _, value := range []struct {
		name     string
		value    string
		accepted bool
	}{
		{"512 ASCII characters", strings.Repeat("a", 512), true},
		{"513 ASCII characters", strings.Repeat("a", 513), false},
		// A Hangul syllable has 3 bytes in UTF-8.
		{"170 Hangul syllables", strings.Repeat("가", 170), true},
		{"171 Hangul syllables", strings.Repeat("가", 171), false},
	} {
		t.Run(value.name, func(t *testing.T) {
			t.Parallel()
			err := Update{ID: value.value}.validate()
			if value.accepted {
				if err != nil {
					t.Fatalf("rejected: %v", err)
				}
				return
			}
			var problem *schema.Error
			if !errors.As(err, &problem) || problem.Field != "/ID" || !strings.Contains(problem.Message, "1 to 512 bytes") {
				t.Fatalf("error %v: %+v", err, problem)
			}
		})
	}
}
