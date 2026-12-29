// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/hybrid"
	"github.com/delinoio/mono/oss-servers/gateway/privacy"
)

func TestHybridPolicyRenewalAfterReload(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_800_000_000, 0).UTC()
	var s state
	s.space("w").Config.Providers = map[string]provider{"mock": {Name: "mock", Mock: true}}
	apply := func(version uint64, config string) {
		t.Helper()
		rev := hybrid.Revision{InstallationID: "i", Version: version, Configuration: []byte(config), Expires: now.Add(time.Minute)}
		if err := applyPolicy(&s, rev, now); err != nil {
			t.Fatal(err)
		}
		if s.Hybrid.Version != version || !s.Hybrid.LastSync.Equal(now) || !s.Hybrid.Expires.Equal(rev.Expires) {
			t.Fatalf("policy version or lease was not updated: %+v", s.Hybrid)
		}
	}
	reload := func() {
		t.Helper()
		data, err := json.Marshal(&s)
		if err != nil {
			t.Fatal(err)
		}
		s = state{}
		if err := json.Unmarshal(data, &s); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
	}

	const initial = `{"w":{"Providers":{"mock":{"Name":"mock","Mock":true}},"Pools":{},"TimeoutSeconds":12}}`
	apply(1, initial)
	epoch := s.Spaces["w"].Epoch
	request := privacy.Request{
		Workspace: "w", Key: "k", ID: "request", Method: "POST", Path: "/v1/responses",
		Partition: "policy", Provider: "mock", Model: "m", Version: "v1",
		Secret: make([]byte, 32), AllowStore: true, CacheTTL: time.Minute,
	}
	if err := s.Privacy.Complete(request, []byte(`{"result":"ok"}`), "", false, now); err != nil {
		t.Fatal(err)
	}
	reload()
	apply(1, initial)
	if got := s.Spaces["w"].Epoch; got != epoch {
		t.Errorf("renewed policy changed epoch from %d to %d", epoch, got)
	}
	if body, ok := s.Privacy.Lookup(request, now); !ok || string(body) != `{"result":"ok"}` {
		t.Errorf("renewed policy lost the cached result: %q", body)
	}

	const timeout = `{"w":{"Providers":{"mock":{"Name":"mock","Mock":true}},"Pools":{},"TimeoutSeconds":15}}`
	apply(2, timeout)
	if sp := s.Spaces["w"]; sp.Epoch != epoch+1 || sp.Config.TimeoutSeconds != 15 {
		t.Fatalf("timeout update produced epoch %d and timeout %d", sp.Epoch, sp.Config.TimeoutSeconds)
	}
	if _, ok := s.Privacy.Lookup(request, now); ok {
		t.Fatal("timeout update retained a cached result")
	}
	reload()
	apply(2, timeout)
	if got := s.Spaces["w"].Epoch; got != epoch+1 {
		t.Fatalf("renewing the timeout update changed epoch to %d, want %d", got, epoch+1)
	}

	const deny = `{"w":{"Providers":{"mock":{"Name":"mock","Mock":true}},"TimeoutSeconds":15,"Policy":{"Access":{"Providers":[]}}}}`
	apply(3, deny)
	if sp := s.Spaces["w"]; sp.Epoch != epoch+2 || sp.Config.Policy.Access.Providers == nil || len(sp.Config.Policy.Access.Providers) != 0 {
		t.Fatalf("empty access list produced epoch %d and providers %#v", sp.Epoch, sp.Config.Policy.Access.Providers)
	}
}

func TestHybridPolicyEmptyProviderRegistry(t *testing.T) {
	t.Parallel()
	var s state
	if err := json.Unmarshal([]byte(`{"Spaces":{"w":{"Epoch":4,"Config":{"Providers":null}}}}`), &s); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0).UTC()
	rev := hybrid.Revision{
		InstallationID: "i", Version: 1, Expires: now.Add(time.Minute),
		Configuration: []byte(`{"w":{"Providers":{}}}`),
	}
	if err := applyPolicy(&s, rev, now); err != nil {
		t.Fatal(err)
	}
	if sp := s.Spaces["w"]; sp.Epoch != 4 || len(sp.Config.Providers) != 0 || !s.Hybrid.Expires.Equal(rev.Expires) {
		t.Fatalf("empty provider registry produced epoch %d, providers %#v and expiry %v", sp.Epoch, sp.Config.Providers, s.Hybrid.Expires)
	}
}
