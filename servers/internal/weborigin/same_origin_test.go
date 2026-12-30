// SPDX-License-Identifier: FSL-1.1-ALv2

package weborigin

import (
	"net/url"
	"testing"
)

func TestSameOrigin(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		a, b string
		want bool
	}{
		{"identical", "https://accounts.api.delino.io/a", "https://accounts.api.delino.io/b?x=1", true},
		{"host case", "https://Accounts.API.delino.io", "https://accounts.api.delino.io", true},
		{"explicit default port", "https://accounts.api.delino.io", "https://accounts.api.delino.io:443", true},
		{"explicit default http port", "http://accounts.test", "http://accounts.test:80", true},
		{"leading-zero default port", "https://accounts.test", "https://accounts.test:0443", true},
		{"leading-zero default http port", "http://accounts.test:00080", "http://accounts.test", true},
		{"leading-zero port", "http://accounts.test:8080", "http://accounts.test:08080", true},
		{"leading-zero port in the first URL", "http://accounts.test:08080", "http://accounts.test:8080", true},
		{"leading-zero other port", "http://accounts.test:8080", "http://accounts.test:08081", false},
		{"port beyond the TCP range is not truncated", "http://accounts.test:80", "http://accounts.test:65616", false},
		{"user info is not part of the origin", "https://accounts.test", "https://user@accounts.test", true},
		{"default port and a path", "https://auth.example", "https://AUTH.example:443/x", true},
		{"same other port", "https://auth.example:8443", "https://auth.example:8443/x", true},
		{"other host", "https://auth.example", "https://other.example", false},
		{"subdomain", "https://accounts.api.delino.io", "https://evil.accounts.api.delino.io", false},
		{"parent domain", "https://accounts.api.delino.io", "https://api.delino.io", false},
		{"suffix lookalike", "https://accounts.api.delino.io", "https://accounts.api.delino.io.evil.test", false},
		{"other port", "https://accounts.test", "https://accounts.test:8443", false},
		{"scheme downgrade", "https://accounts.test", "http://accounts.test", false},
		{"http to https on another default port", "http://accounts.test", "https://accounts.test", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			a, err := url.Parse(tc.a)
			if err != nil {
				t.Fatal(err)
			}
			b, err := url.Parse(tc.b)
			if err != nil {
				t.Fatal(err)
			}
			if got := SameOrigin(a, b); got != tc.want {
				t.Fatalf("SameOrigin(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}
