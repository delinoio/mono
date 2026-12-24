// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"errors"
	"strings"
	"testing"
)

func TestNewRejectsPortWithoutHostname(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{"http://:18300", "https://:443", "http://:", "https://:0"} {
		c, err := New(Options{BaseURL: bad, APIKey: "osk_x", LookupEnv: envOf(nil)})
		if err == nil {
			t.Fatalf("base URL %q accepted", bad)
		}
		if c != nil {
			t.Fatalf("base URL %q returned a client with an error", bad)
		}
		if want := "ownsand: invalid base URL: want an http or https origin"; err.Error() != want {
			t.Fatalf("base URL %q: error %q, want %q", bad, err, want)
		}
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error echoes the base URL: %v", err)
		}
	}
}

func TestNewRejectsEmptyExplicitPort(t *testing.T) {
	t.Parallel()
	const want = "ownsand: invalid base URL: want an http or https origin"
	for _, bad := range []string{
		"http://example.test:",
		"https://example.test:",
		"http://127.0.0.1:",
		"http://[::1]:",
		"https://[::1]:",
		"http://example.test:/",
	} {
		c, err := New(Options{BaseURL: bad, APIKey: "osk_x", LookupEnv: envOf(nil)})
		if c != nil || err == nil {
			t.Fatalf("base URL %q: client is nil = %t, error = %v, want a nil client and an error", bad, c == nil, err)
		}
		if !errors.Is(err, ErrInvalidBaseURL) {
			t.Fatalf("base URL %q: error %v does not wrap ErrInvalidBaseURL", bad, err)
		}
		if err.Error() != want {
			t.Fatalf("base URL %q: error %q, want %q", bad, err, want)
		}
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error echoes the base URL: %v", err)
		}
	}
}

func TestNewRejectsOutOfRangeOriginPorts(t *testing.T) {
	t.Parallel()
	const want = "ownsand: invalid base URL: want an http or https origin"
	for _, authority := range []string{"http://127.0.0.1", "https://example.test", "http://[::1]"} {
		for _, port := range []string{"65536", "999999999999999999999999"} {
			baseURL := authority + ":" + port
			c, err := New(Options{BaseURL: baseURL, APIKey: "osk_x", LookupEnv: envOf(nil)})
			if c != nil || err == nil || err.Error() != want {
				t.Errorf("base URL %q: client is nil = %t, error = %v, want a nil client and %q", baseURL, c == nil, err, want)
			}
		}
	}
}

func TestNewRejectsOriginsWithPathQueryFragmentOrUserInfo(t *testing.T) {
	t.Parallel()
	const want = "ownsand: invalid base URL: want an origin without path, query, fragment or user info"
	for _, baseURL := range []string{
		"https://example.test//",
		"https://example.test///",
		"http://localhost:8080//",
		"https://example.test/subdir/",
		"https://example.test/%2F",
		"https://example.test/?",
		"https://example.test/#",
		"https://user@example.test/",
	} {
		t.Run(baseURL, func(t *testing.T) {
			c, err := New(Options{BaseURL: baseURL, APIKey: "osk_x", LookupEnv: envOf(nil)})
			if c != nil || err == nil || err.Error() != want {
				t.Fatalf("client is nil = %t, error = %v, want a nil client and %q", c == nil, err, want)
			}
		})
	}
}

func TestNewAcceptsOriginsWithHostname(t *testing.T) {
	t.Parallel()
	for _, good := range []string{
		"http://127.0.0.1:18300",
		"http://127.0.0.1:65535",
		"http://127.0.0.1:0",
		"http://127.0.0.1:00065535",
		"http://[::1]:18300",
		"http://[::1]:65535",
		"http://[::1]",
		"https://example.test:443",
		"https://example.test:65535",
		"https://example.test",
		"https://example.test/",
		"http://localhost:8080/",
	} {
		c, err := New(Options{BaseURL: good, APIKey: "osk_x", LookupEnv: envOf(nil)})
		if err != nil || c == nil {
			t.Fatalf("base URL %q rejected: %v", good, err)
		}
		if want := strings.TrimSuffix(good, "/"); c.BaseURL() != want {
			t.Errorf("base URL %q normalized to %q, want %q", good, c.BaseURL(), want)
		}
	}
	c, err := New(Options{APIKey: "osk_x", LookupEnv: envOf(nil)})
	if err != nil || c == nil || c.BaseURL() != DefaultBaseURL {
		t.Fatalf("default origin: %v %v", c, err)
	}
}
