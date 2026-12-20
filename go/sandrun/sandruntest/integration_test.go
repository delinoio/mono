// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"net/http"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestRemoveOwnSandLinkRemovesOnlyItsKey(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	ctx := t.Context()
	links := sandrunv1connect.NewOwnSandLinkServiceClient(http.DefaultClient, s.URL)
	target := s.AddOrganization("target").GetOrganizationId()
	control := s.AddOrganization("control").GetOrganizationId()
	set := func(orgID, key string) *sandrunv1.OwnSandLink {
		t.Helper()
		res, err := links.SetOwnSandLink(ctx, listTestRequest(&sandrunv1.SetOwnSandLinkRequest{
			OrganizationId: orgID, OwnsandOrganizationId: s.newID(), OwnsandApiKey: key,
		}))
		if err != nil {
			t.Fatalf("set OwnSand link for %s: %v", orgID, err)
		}
		return res.Msg.GetLink()
	}
	storedKey := func(orgID string) (string, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		key, ok := s.linkKeys[orgID]
		return key, ok
	}
	targetLink := set(target, "target-fixture-key")
	set(control, "control-fixture-key")
	if key, ok := storedKey(target); !ok || key != "target-fixture-key" {
		t.Fatalf("target key after set = %q, %t, want the fixture key", key, ok)
	}

	staleID := s.newID()
	if _, err := links.RemoveOwnSandLink(ctx, listTestRequest(&sandrunv1.RemoveOwnSandLinkRequest{
		OrganizationId: target, ExpectedOwnsandLinkId: &staleID,
	})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("remove with a stale link ID: got %v, want failed_precondition", err)
	}
	if link, key := s.OwnSandLink(target); !proto.Equal(link, targetLink) || key != "target-fixture-key" {
		t.Error("target link or key changed after a rejected removal")
	}
	if _, ok := storedKey(target); !ok {
		t.Error("target key removed by a rejected removal")
	}

	if _, err := links.RemoveOwnSandLink(ctx, listTestRequest(&sandrunv1.RemoveOwnSandLinkRequest{
		OrganizationId: target, ExpectedOwnsandLinkId: &targetLink.OwnsandLinkId,
	})); err != nil {
		t.Fatalf("remove target link: %v", err)
	}
	if key, ok := storedKey(target); ok {
		t.Errorf("target key %q still stored after link removal", key)
	}
	if key, ok := storedKey(control); !ok || key != "control-fixture-key" {
		t.Errorf("control key after target removal = %q, %t, want the fixture key", key, ok)
	}
}

func TestIntegrationsRequestHistoryIsCloned(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	if _, reqs := s.Integrations(); len(reqs) != 0 {
		t.Fatalf("empty request history = %v, want none", reqs)
	}
	first := &sandrunv1.CreateAgentIntegrationRequest{OrganizationId: "org-1", Name: "first"}
	second := &sandrunv1.CreateAgentIntegrationRequest{OrganizationId: "org-1", Name: "second"}
	s.mu.Lock()
	s.integrationReqs = append(s.integrationReqs, proto.CloneOf(first), proto.CloneOf(second))
	s.mu.Unlock()

	_, got := s.Integrations()
	got[0].Name = "mutated"
	got[1].OrganizationId = "mutated"
	_, again := s.Integrations()
	if len(again) != 2 || !proto.Equal(again[0], first) || !proto.Equal(again[1], second) {
		t.Errorf("request history after mutation = %v, want %v then %v", again, first, second)
	}
}
