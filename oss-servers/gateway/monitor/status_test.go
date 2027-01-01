// SPDX-License-Identifier: Apache-2.0

package monitor

import (
	"errors"
	"fmt"
	"testing"

	"github.com/delinoio/mono/oss-servers/gateway/schema"
)

func publications(prefix string, count int) []Publication {
	result := make([]Publication, count)
	for i := range result {
		result[i] = Publication{Provider: "p", Model: "m", Label: fmt.Sprintf("%s-%d", prefix, i), Fields: []PublicField{PublicHealth}}
	}
	return result
}

func TestCheckLabelsLarge(t *testing.T) { //nolint:paralleltest // publications are read-only and no process environment is touched.
	const size = 50_000
	own := publications("tenant", size)
	other := publications("other", size)
	s := &State{Workspaces: map[string]*Workspace{
		"tenant": {Config: Config{Publish: own}},
		"other":  {Config: Config{Publish: other}},
	}}
	if err := s.checkLabels("tenant", own); err != nil {
		t.Fatal(err)
	}
	own[size-1].Label = other[12345].Label
	err := s.checkLabels("tenant", own)
	var rejected *schema.Error
	if !errors.As(err, &rejected) || rejected.Field != fmt.Sprintf("/Publish/%d/Label", size-1) || rejected.Message != "The public status page already uses this label." {
		t.Fatalf("conflict: %v", err)
	}
}

func BenchmarkCheckLabels(b *testing.B) {
	for _, size := range []int{1000, 10_000, 50_000} {
		b.Run(fmt.Sprintf("stored=%d", size), func(b *testing.B) {
			next := publications("tenant", size)
			s := &State{Workspaces: map[string]*Workspace{
				"tenant": {Config: Config{Publish: next}},
				"other":  {Config: Config{Publish: publications("other", size)}},
			}}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if err := s.checkLabels("tenant", next); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
