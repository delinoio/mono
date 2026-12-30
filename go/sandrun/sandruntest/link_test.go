// SPDX-License-Identifier: Apache-2.0

package sandruntest_test

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/sandrun"
	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestOwnSandLinkLifecycle(t *testing.T) {
	t.Parallel()
	server := sandruntest.New()
	t.Cleanup(server.Close)
	orgID := server.AddOrganization("test").GetOrganizationId()
	client, err := sandrun.New(sandrun.Options{BaseURL: server.URL, APIKey: server.AccessToken})
	if err != nil {
		t.Fatal(err)
	}
	links := sandrunv1connect.NewOwnSandLinkServiceClient(http.DefaultClient, server.URL, fixtureAuth(server))
	get := func(id string) (*connect.Response[sandrunv1.GetOwnSandLinkResponse], error) {
		return client.OwnSandLinks().GetOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{
			OrganizationId: id,
		}))
	}
	checkUnlinked := func(stage string) {
		t.Helper()
		res, err := get(orgID)
		if err != nil {
			t.Fatalf("get link %s: %v", stage, err)
		}
		if link := res.Msg.GetLink(); link != nil {
			t.Fatalf("get link %s = %v, want unset", stage, link)
		}
	}

	checkUnlinked("before set")

	const (
		ownsandOrgID      = "018f0000-0000-7000-8000-0000000000a1"
		otherOwnsandOrgID = "018f0000-0000-7000-8000-0000000000a2"
		initialKey        = "fixture-key-a"
		rotatedKey        = "fixture-key-a-rotated"
		otherKey          = "fixture-key-b"
	)
	set := func(targetID, key string, expectedID *string) (*connect.Response[sandrunv1.SetOwnSandLinkResponse], error) {
		return links.SetOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
			OrganizationId:        orgID,
			OwnsandOrganizationId: targetID,
			OwnsandApiKey:         key,
			ExpectedOwnsandLinkId: expectedID,
		}))
	}
	checkStored := func(wantLink *sandrunv1.OwnSandLink, wantKey string) {
		t.Helper()
		res, err := get(orgID)
		if err != nil {
			t.Fatalf("get linked organization: %v", err)
		}
		if got := res.Msg.GetLink(); !proto.Equal(got, wantLink) {
			t.Fatalf("RPC returned link %v, want %v", got, wantLink)
		}
		gotLink, gotKey := server.OwnSandLink(orgID)
		if !proto.Equal(gotLink, wantLink) || gotKey != wantKey {
			t.Fatal("stored link or key differs from the expected value")
		}
	}

	first, err := set(ownsandOrgID, initialKey, nil)
	if err != nil {
		t.Fatalf("set link: %v", err)
	}
	firstLink := first.Msg.GetLink()
	if firstLink.GetOrganizationId() != orgID || firstLink.GetOwnsandOrganizationId() != ownsandOrgID {
		t.Fatalf("initial link = %v, want a link from %s to %s", firstLink, orgID, ownsandOrgID)
	}
	checkStored(firstLink, initialKey)

	_, err = set(otherOwnsandOrgID, otherKey, nil)
	const diagnostic = "the organization is linked to another OwnSand organization; remove the link first"
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeFailedPrecondition || connectErr.Message() != diagnostic {
		t.Fatalf("change target: got %v, want failed_precondition with %q", err, diagnostic)
	}
	checkStored(firstLink, initialKey)

	if firstLink.GetCreateTime() == nil || firstLink.GetCredentialSetAt() == nil {
		t.Fatalf("initial link = %v, want create time and credential time", firstLink)
	}
	// Timestamps have nanosecond resolution; a short pause makes the rotation time distinguishable.
	time.Sleep(5 * time.Millisecond)
	rotated, err := set(ownsandOrgID, rotatedKey, &firstLink.OwnsandLinkId)
	if err != nil {
		t.Fatalf("rotate key: %v", err)
	}
	rotatedLink := rotated.Msg.GetLink()
	if firstLink.GetOwnsandLinkId() == "" || rotatedLink.GetOwnsandLinkId() != firstLink.GetOwnsandLinkId() {
		t.Fatalf("link ID changed after key rotation: %q to %q", firstLink.GetOwnsandLinkId(), rotatedLink.GetOwnsandLinkId())
	}
	if got := rotatedLink.GetOwnsandOrganizationId(); got != ownsandOrgID {
		t.Fatalf("target after key rotation = %q, want %q", got, ownsandOrgID)
	}
	if !proto.Equal(rotatedLink.GetCreateTime(), firstLink.GetCreateTime()) {
		t.Fatalf("create time after key rotation = %v, want %v", rotatedLink.GetCreateTime(), firstLink.GetCreateTime())
	}
	if !rotatedLink.GetCredentialSetAt().AsTime().After(firstLink.GetCredentialSetAt().AsTime()) {
		t.Fatalf("credential set time after key rotation = %v, want after %v", rotatedLink.GetCredentialSetAt(), firstLink.GetCredentialSetAt())
	}
	checkStored(rotatedLink, rotatedKey)

	if _, err := links.RemoveOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{
		OrganizationId: orgID,
	})); err != nil {
		t.Fatalf("remove link: %v", err)
	}
	checkUnlinked("after removal")
	if _, err := set(ownsandOrgID, rotatedKey, &firstLink.OwnsandLinkId); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("replace removed link: %v", err)
	}
	checkUnlinked("after stale replacement")

	second, err := set(otherOwnsandOrgID, otherKey, nil)
	if err != nil {
		t.Fatalf("set a different target after removal: %v", err)
	}
	secondLink := second.Msg.GetLink()
	if got := secondLink.GetOwnsandOrganizationId(); got != otherOwnsandOrgID {
		t.Fatalf("target after removal and relinking = %q, want %q", got, otherOwnsandOrgID)
	}
	if _, err := set(otherOwnsandOrgID, rotatedKey, &firstLink.OwnsandLinkId); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("replace recreated link: %v", err)
	}
	checkStored(secondLink, otherKey)

	staleID := firstLink.GetOwnsandLinkId()
	if _, err := links.RemoveOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{
		OrganizationId: orgID, ExpectedOwnsandLinkId: &staleID,
	})); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("stale removal: got %v, want FailedPrecondition", err)
	}
	checkStored(secondLink, otherKey)

	currentID := secondLink.GetOwnsandLinkId()
	if _, err := links.RemoveOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{
		OrganizationId: orgID, ExpectedOwnsandLinkId: &currentID,
	})); err != nil {
		t.Fatalf("remove selected link: %v", err)
	}
	checkUnlinked("after conditional removal")

	const unknownOrgID = "018f0000-0000-7000-8000-0000000000a3"
	if _, err := get(unknownOrgID); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("get link for unknown organization: got %v, want NotFound", err)
	}
}

func TestOwnSandLinkCreateOnly(t *testing.T) {
	t.Parallel()
	server := sandruntest.New()
	t.Cleanup(server.Close)
	orgID := server.AddOrganization("test").GetOrganizationId()
	links := sandrunv1connect.NewOwnSandLinkServiceClient(http.DefaultClient, server.URL, fixtureAuth(server))
	const ownsandOrgID = "018f0000-0000-7000-8000-0000000000a1"
	set := func(key string, createOnly bool, expectedID *string) (*connect.Response[sandrunv1.SetOwnSandLinkResponse], error) {
		return links.SetOwnSandLink(t.Context(), connect.NewRequest(&sandrunv1.SetOwnSandLinkRequest{
			OrganizationId: orgID, OwnsandOrganizationId: ownsandOrgID, OwnsandApiKey: key,
			ExpectedOwnsandLinkId: expectedID, CreateOnly: createOnly,
		}))
	}

	someID := "018f0000-0000-7000-8000-0000000000b1"
	if _, err := set("fixture-key-a", true, &someID); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("create_only with an expected ID: %v, want invalid_argument", err)
	}
	created, err := set("fixture-key-a", true, nil)
	if err != nil {
		t.Fatalf("create_only without a link: %v", err)
	}
	_, err = set("fixture-key-b", true, nil)
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeFailedPrecondition || len(connectErr.Details()) != 1 {
		t.Fatalf("create_only over a link: %v, want failed_precondition with one detail", err)
	}
	value, err := connectErr.Details()[0].Value()
	if _, ok := value.(*sandrunv1.OwnSandLinkAlreadyExists); err != nil || !ok {
		t.Fatalf("detail = %v, %v, want OwnSandLinkAlreadyExists", value, err)
	}
	link, key := server.OwnSandLink(orgID)
	if !proto.Equal(link, created.Msg.GetLink()) || key != "fixture-key-a" {
		t.Fatal("create_only over a link changed the stored link or key")
	}
	// The default request still replaces the key.
	if _, err := set("fixture-key-b", false, nil); err != nil {
		t.Fatalf("default upsert: %v", err)
	}
	if _, key := server.OwnSandLink(orgID); key != "fixture-key-b" {
		t.Fatalf("stored key = %q, want the replacement", key)
	}
}
