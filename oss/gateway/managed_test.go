// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/delinoio/mono/oss/gateway/identity"
)

func TestManagedBoundary(t *testing.T) {
	c := externalCaller{"subject", func(url string) bool { return url == "https://api.openai.com" }}
	for _, tc := range []struct {
		action, input string
		want          bool
	}{
		{"identity.list", "{}", true},
		{"login", "{}", false},
		{"oidc.link", "{}", false},
		{"backup.restore", "{}", false},
		{"config.apply", "{}", false},
		{"monitor.configure", "{}", false},
		{"key.schedule", "{}", false},
		{"credential.set", `{"Ref":"local"}`, false},
		{"credential.set", `{"Secret":"provided"}`, true},
		{"provider.set", `{"Mock":true}`, true},
		{"provider.set", `{"BaseURL":"http://localhost","RequiresKey":true}`, false},
		{"provider.set", `{"BaseURL":"https://api.openai.com.example.org","RequiresKey":true}`, false},
		{"provider.set", `{"BaseURL":"https://api.openai.com","RequiresKey":true}`, true},
	} {
		if c.permits(tc.action, "workspace", json.RawMessage(tc.input)) != tc.want {
			t.Errorf("unexpected permission for %s with %s", tc.action, tc.input)
		}
	}
	if c.permits("audit.list", "", nil) {
		t.Error("installation audit exposed")
	}
}

func TestExternalDirectory(t *testing.T) {
	var s identity.State
	now := time.Now()
	if _, err := s.ExternalActor("alice", false, now); err == nil {
		t.Fatal("provisioned on a workspace call")
	}
	a, err := s.ExternalActor("alice", true, now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.ExternalActor("bob", true, now)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.ExternalActor("alice", true, now)
	if err != nil || again != a || a == b || len(s.Workspaces) != 2 || len(s.Sessions) != 0 || s.Owner != "" {
		t.Fatal("unexpected identity state")
	}
	for id := range s.Workspaces {
		if s.Authorize(a, id, identity.Manage) == s.Authorize(b, id, identity.Manage) {
			t.Fatal("expected one owner per workspace")
		}
	}
}

func TestHybridPublisherValidation(t *testing.T) {
	const policy = `{"ws":{"Providers":{"p":{"Name":"p","RequiresKey":true,"BaseURL":"https://example.org"}},"Aliases":{"m":{"Name":"m","Routes":[{"Provider":"p","Key":"local","Model":"test"}]}}}}`
	if err := ValidateHybridConfiguration([]byte(policy)); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"{}", `{"ws":null}`, `{"ws":{"Secret":"value"}}`, `{"ws":{"DefaultAlias":"absent"}}`} {
		if ValidateHybridConfiguration([]byte(input)) == nil {
			t.Error("accepted invalid policy")
		}
	}
}
