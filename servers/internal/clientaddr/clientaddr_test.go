// SPDX-License-Identifier: FSL-1.1-ALv2

package clientaddr

import (
	"net/http"
	"testing"
)

func TestAddress(t *testing.T) {
	t.Parallel()
	const peer = "198.51.100.7:4242"
	forward := func(values ...string) http.Header { return http.Header{"X-Forwarded-For": values} }
	for _, tc := range []struct {
		name   string
		peer   string
		header http.Header
		mode   Mode
		want   string
	}{
		{"zero mode has no address", peer, forward("203.0.113.1"), "", ""},
		{"none mode has no address", peer, forward("203.0.113.1"), ModeNone, ""},
		{"direct uses the peer host", peer, nil, ModeDirect, "198.51.100.7"},
		{"direct ignores forwarded headers", peer, forward("203.0.113.1"), ModeDirect, "198.51.100.7"},
		{"direct with a peer without a port", "198.51.100.7", nil, ModeDirect, ""},
		{"direct with an IPv6 peer", "[2001:db8::1]:80", nil, ModeDirect, "2001:db8::1"},
		{"verified uses the last entry", peer, forward("10.0.0.1, 203.0.113.1"), ModeVerifiedProxy, "203.0.113.1"},
		{"verified uses the last header", peer, forward("10.0.0.1", "203.0.113.2"), ModeVerifiedProxy, "203.0.113.2"},
		{"verified accepts IPv6", peer, forward("2001:db8::2"), ModeVerifiedProxy, "2001:db8::2"},
		{"verified without a header has no address", peer, nil, ModeVerifiedProxy, ""},
		{"verified with an invalid final value has no address", peer, forward("203.0.113.1, nope"), ModeVerifiedProxy, ""},
		{"verified ignores an invalid earlier header", peer, forward("nope", "203.0.113.3"), ModeVerifiedProxy, "203.0.113.3"},
		{"verified with an empty final entry has no address", peer, forward("203.0.113.1,"), ModeVerifiedProxy, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.mode.Address(tc.peer, tc.header); got != tc.want {
				t.Fatalf("Address = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		trustProxy, allowDirect bool
		want                    Mode
	}{
		{false, false, ModeNone},
		{false, true, ModeDirect},
		{true, false, ModeVerifiedProxy},
		{true, true, ModeVerifiedProxy},
	} {
		if got := Resolve(tc.trustProxy, tc.allowDirect); got != tc.want {
			t.Errorf("Resolve(%t, %t) = %q, want %q", tc.trustProxy, tc.allowDirect, got, tc.want)
		}
	}
}
