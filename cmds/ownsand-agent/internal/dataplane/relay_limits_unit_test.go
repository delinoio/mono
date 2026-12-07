// SPDX-License-Identifier: FSL-1.1-ALv2

package dataplane

import (
	"testing"

	"github.com/delinoio/mono/go/ownsand/datapath"
)

func TestRelayLimitsStreamReceiveWindowRange(t *testing.T) {
	t.Parallel()

	def := DefaultRelayLimits().StreamReceiveWindow
	mid := int64(4 * datapath.MinWindowSize)
	tests := []struct {
		name string
		in   int64
		want int64
	}{
		{"zero", 0, def},
		{"negative", -1, def},
		{"below minimum", datapath.MinWindowSize - 1, def},
		{"minimum", datapath.MinWindowSize, datapath.MinWindowSize},
		{"mid", mid, mid},
		{"maximum", datapath.MaxWindowSize, datapath.MaxWindowSize},
		{"above maximum", datapath.MaxWindowSize + 1, def},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := RelayLimits{StreamReceiveWindow: tc.in}.withDefaults().StreamReceiveWindow
			if got != tc.want {
				t.Fatalf("StreamReceiveWindow %d resolved to %d, want %d", tc.in, got, tc.want)
			}
			if _, err := datapath.NewReceiveWindow(got); err != nil {
				t.Fatalf("resolved window %d rejected by NewReceiveWindow: %v", got, err)
			}
		})
	}
}

func TestRelayLimitsOtherLimitsKeepNormalization(t *testing.T) {
	t.Parallel()

	got := RelayLimits{StreamReceiveWindow: datapath.MaxWindowSize + 1}.withDefaults()
	if got != DefaultRelayLimits() {
		t.Fatalf("defaults %+v, want %+v", got, DefaultRelayLimits())
	}
	set := RelayLimits{MaxGrants: 3, MaxStreamsPerGrant: 2, MaxStreamsPerConnection: 5, MaxConnectionCredit: 7}.withDefaults()
	if set.MaxGrants != 3 || set.MaxStreamsPerGrant != 2 || set.MaxStreamsPerConnection != 5 || set.MaxConnectionCredit != 7 {
		t.Fatalf("explicit limits changed: %+v", set)
	}
}
