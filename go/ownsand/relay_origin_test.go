// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// The relay RPCs of an operation go to the relay origin of its grant, and
// the client reuses one relay client for that origin.
func TestRelayRequestsUseGrantRelayOrigin(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	relayURL := cp.startRelayHost(t)
	// A trailing slash names the same origin.
	advertised := relayURL + "/"
	cp.authScript = func(int, *ownsandv1.AuthorizeRelayRequest) authAction {
		return authAction{relayOrigin: advertised}
	}
	c := cp.client(t, TransportRelay)
	s := cp.handle(t, c)
	ctx := context.Background()

	cp.agent.run = lineRun(3, 0)
	res, r := runExec(t, s)
	checkLines(t, res, r, 3)
	want := []byte("relay origin")
	if err := s.WriteFileBytes(ctx, "/f", want, WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadFileBytes(ctx, "/f")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("read %q, want %q", got, want)
	}

	relayHost := strings.TrimPrefix(relayURL, "http://")
	hosts := cp.relayRequestHosts()
	if len(hosts) < 3 {
		t.Fatalf("relay requests = %v, want Exec, WriteFile and ReadFile", hosts)
	}
	for _, h := range hosts {
		if h != relayHost {
			t.Fatalf("relay request went to %q, want the relay host %q (all: %v)", h, relayHost, hosts)
		}
	}
	c.relayMu.Lock()
	n := len(c.relayClients)
	c.relayMu.Unlock()
	if n != 1 {
		t.Fatalf("%d relay clients, want one for the relay origin", n)
	}
}

// Without a relay origin, the relay RPCs stay on the API origin.
func TestRelayRequestsWithoutRelayOriginUseAPIOrigin(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	c := cp.client(t, TransportRelay)
	s := cp.handle(t, c)
	cp.agent.run = lineRun(2, 0)
	res, r := runExec(t, s)
	checkLines(t, res, r, 2)
	apiHost := strings.TrimPrefix(cp.srv.URL, "http://")
	hosts := cp.relayRequestHosts()
	if len(hosts) == 0 {
		t.Fatal("no relay request")
	}
	for _, h := range hosts {
		if h != apiHost {
			t.Fatalf("relay request went to %q, want the API host %q", h, apiHost)
		}
	}
	if len(c.relayClients) != 0 {
		t.Fatalf("%d extra relay clients, want none", len(c.relayClients))
	}
}

// A renewal switches the relay requests to the relay origin of the new
// grant.
func TestRelayRenewalUsesItsOwnRelayOrigin(t *testing.T) {
	t.Parallel()
	cp := newFakeCP(t)
	relayURL := cp.startRelayHost(t)
	cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
		if n == 1 {
			return authAction{}
		}
		return authAction{relayOrigin: relayURL}
	}
	s := cp.handle(t, cp.client(t, TransportRelay))
	grant := newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, mustID(t), nil)
	ctx := context.Background()
	if err := grant.authorize(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if grant.relayOrigin != "" {
		t.Fatalf("first grant relay origin = %q, want the API origin", grant.relayOrigin)
	}
	if err := grant.authorize(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if grant.relayOrigin != relayURL {
		t.Fatalf("renewed grant relay origin = %q, want %q", grant.relayOrigin, relayURL)
	}
}

// An invalid relay origin ends the operation before any relay request, and
// a renewal with one keeps the last valid grant.
func TestRelayRejectsInvalidRelayOrigin(t *testing.T) {
	t.Parallel()
	for _, origin := range []string{
		"https://relay.example", // another scheme than the http API origin
		"http://relay.example/v1",
		"http://relay.example?x=1",
		"http://relay.example?",
		"http://relay.example#",
		"http://user@relay.example",
		"http://relay.example:65536",
		"http://relay.example:",
		"http://",
		"relay.example",
		"::",
	} {
		t.Run(origin, func(t *testing.T) {
			t.Parallel()
			cp := newFakeCP(t)
			cp.authScript = func(int, *ownsandv1.AuthorizeRelayRequest) authAction {
				return authAction{relayOrigin: origin}
			}
			s := cp.handle(t, cp.client(t, TransportRelay))
			_, err := s.Exec(context.Background(), ExecParams{Command: []string{"run"}})
			var dp *DataPathError
			if !errors.As(err, &dp) || !errors.Is(err, errInvalidRelayOrigin) {
				t.Fatalf("want DataPathError for the invalid relay origin, got %v", err)
			}
			if n := len(cp.authRequests()); n != 1 {
				t.Fatalf("AuthorizeRelay called %d times, want 1", n)
			}
			if hosts := cp.relayRequestHosts(); len(hosts) != 0 {
				t.Fatalf("relay requests = %v, want none", hosts)
			}
		})
	}

	t.Run("renewal keeps the previous grant", func(t *testing.T) {
		t.Parallel()
		cp := newFakeCP(t)
		cp.authScript = func(n int, _ *ownsandv1.AuthorizeRelayRequest) authAction {
			if n == 2 {
				return authAction{relayOrigin: "https://relay.example"}
			}
			return authAction{}
		}
		s := cp.handle(t, cp.client(t, TransportRelay))
		grant := newRelayGrant(s, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, mustID(t), nil)
		ctx := context.Background()
		if err := grant.authorize(ctx, nil); err != nil {
			t.Fatal(err)
		}
		previousID := grant.grantID
		if err := grant.authorize(ctx, nil); !errors.Is(err, errInvalidRelayOrigin) {
			t.Fatalf("want an invalid relay origin error, got %v", err)
		}
		if grant.grantID != previousID || grant.relayOrigin != "" {
			t.Fatalf("grant = %q at %q, want the previous grant %q on the API origin", grant.grantID, grant.relayOrigin, previousID)
		}
	})
}

func TestCanonicalRelayOrigin(t *testing.T) {
	t.Parallel()
	api, err := url.Parse("https://ownsand.api.delino.io")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"", "", true},
		{"https://ownsand-relay.api.delino.io", "https://ownsand-relay.api.delino.io", true},
		{"https://OwnSand-Relay.API.delino.io/", "https://ownsand-relay.api.delino.io", true},
		{"https://ownsand-relay.api.delino.io:443", "https://ownsand-relay.api.delino.io", true},
		{"https://ownsand-relay.api.delino.io:8443", "https://ownsand-relay.api.delino.io:8443", true},
		{"https://[::1]:8443", "https://[::1]:8443", true},
		{"https://[FE80::1]:8443", "https://[fe80::1]:8443", true},
		// A zone keeps its spelling and is escaped as "%25".
		{"https://[FE80::1%25Eth0]", "https://[fe80::1%25Eth0]", true},
		{"https://[fe80::1%25Eth0]:8443", "https://[fe80::1%25Eth0]:8443", true},
		{"https://[fe80::1%25Eth0]:443", "https://[fe80::1%25Eth0]", true},
		// The API origin itself keeps the API client.
		{"https://ownsand.api.delino.io/", "", true},
		{"http://ownsand-relay.api.delino.io", "", false},
		{"https://ownsand-relay.api.delino.io/v1", "", false},
		{"https://ownsand-relay.api.delino.io:0", "", false},
		{"https://user:pass@ownsand-relay.api.delino.io", "", false},
		{"https:ownsand-relay.api.delino.io", "", false},
	} {
		got, ok := canonicalRelayOrigin(api, tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("canonicalRelayOrigin(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestCanonicalRelayOriginScopedIPv6RoundTrip(t *testing.T) {
	t.Parallel()
	api, err := url.Parse("https://[fe80::1%25Eth0]:8443")
	if err != nil {
		t.Fatal(err)
	}
	in, err := url.Parse("https://[FE80::1%25Eth0]:8443/")
	if err != nil {
		t.Fatal(err)
	}
	got, ok := canonicalRelayOrigin(api, in.String())
	// The same scoped host as the API origin keeps the API client.
	if got != "" || !ok {
		t.Errorf("API-origin equality: got %q, %v; want \"\", true", got, ok)
	}
	got, ok = canonicalRelayOrigin(api, "https://[FE80::2%25Eth0]:8443")
	if !ok {
		t.Fatalf("canonicalRelayOrigin rejected a scoped origin")
	}
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", got, err)
	}
	if h := parsed.Hostname(); h != "fe80::2%Eth0" {
		t.Errorf("Hostname() = %q; want %q", h, "fe80::2%Eth0")
	}
	if again, _ := canonicalOrigin(parsed); again != got {
		t.Errorf("canonicalOrigin is not idempotent: %q then %q", got, again)
	}
}
