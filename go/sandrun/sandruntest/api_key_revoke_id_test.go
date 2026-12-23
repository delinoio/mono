// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestRevokeApiKeyIDInput(t *testing.T) {
	t.Parallel()
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("test").GetOrganizationId()
	otherOrg := s.AddOrganization("other").GetOrganizationId()
	client := sandrunv1connect.NewApiKeyServiceClient(http.DefaultClient, s.URL)

	create := func(t *testing.T, organizationID string) string {
		t.Helper()
		res, err := client.CreateApiKey(t.Context(), listTestRequest(&sandrunv1.CreateApiKeyRequest{
			OrganizationId: organizationID, Name: "test key",
		}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetApiKey().GetApiKeyId()
	}
	revoke := func(t *testing.T, organizationID, keyID string) (*sandrunv1.ApiKey, error) {
		t.Helper()
		res, err := client.RevokeApiKey(t.Context(), listTestRequest(&sandrunv1.RevokeApiKeyRequest{
			OrganizationId: organizationID, ApiKeyId: keyID,
		}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetApiKey(), nil
	}
	only := func(t *testing.T, organizationID string) *sandrunv1.ApiKey {
		t.Helper()
		res, err := client.ListApiKeys(t.Context(), listTestRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: organizationID}))
		if err != nil {
			t.Fatal(err)
		}
		if got := len(res.Msg.GetApiKeys()); got != 1 {
			t.Fatalf("listed %d keys, want 1", got)
		}
		return res.Msg.GetApiKeys()[0]
	}

	keyID := create(t, org)
	otherKeyID := create(t, otherOrg)

	for _, tc := range []struct {
		label   string
		keyID   string
		wantErr string
	}{
		{label: "empty", wantErr: "invalid api_key_id: is required"},
		{label: "malformed", keyID: "not-a-uuid", wantErr: "invalid api_key_id: must be a UUID v7"},
		{label: "other version", keyID: "f47ac10b-58cc-4372-a567-0e02b2c3d479", wantErr: "invalid api_key_id: must be a UUID v7"},
		{label: "non-hexadecimal", keyID: "zzzzzzzz-zzzz-7zzz-8zzz-zzzzzzzzzzzz", wantErr: "invalid api_key_id: must be a UUID v7"},
		{label: "without hyphens", keyID: strings.ReplaceAll(keyID, "-", ""), wantErr: "invalid api_key_id: must be a UUID v7"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			_, err := revoke(t, org, tc.keyID)
			assertInvalidListFilter(t, err, tc.wantErr)
			if got := only(t, org); got.GetState() != sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE || got.GetRevokedAt() != nil {
				t.Errorf("key after rejected revoke = %v, want active", got)
			}
		})
	}

	t.Run("unknown and foreign IDs", func(t *testing.T) {
		for _, missing := range []string{s.newID(), otherKeyID, strings.ToUpper(otherKeyID)} {
			if _, err := revoke(t, org, missing); connect.CodeOf(err) != connect.CodeNotFound {
				t.Errorf("revoke %q: %v, want not_found", missing, err)
			}
		}
		for organizationID := range map[string]struct{}{org: {}, otherOrg: {}} {
			if got := only(t, organizationID); got.GetState() != sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE {
				t.Errorf("key = %v, want active", got)
			}
		}
	})

	t.Run("any letter case", func(t *testing.T) {
		first, err := revoke(t, org, strings.ToUpper(keyID))
		if err != nil {
			t.Fatal(err)
		}
		if first.GetApiKeyId() != keyID || first.GetState() != sandrunv1.ApiKeyState_API_KEY_STATE_REVOKED || first.GetRevokedAt() == nil {
			t.Fatalf("uppercase revoke returned %v, want the revoked key %s", first, keyID)
		}
		for _, spelling := range []string{strings.ToUpper(keyID[:18]) + keyID[18:], keyID} {
			again, err := revoke(t, org, spelling)
			if err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(again, first) {
				t.Errorf("repeated revoke with %q = %v, want %v", spelling, again, first)
			}
		}
		if got := only(t, org); !proto.Equal(got, first) {
			t.Errorf("listed key = %v, want %v", got, first)
		}
	})

	t.Run("unknown and deleted organizations", func(t *testing.T) {
		orgs := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)
		if _, err := orgs.DeleteOrganization(t.Context(), listTestRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: otherOrg})); err != nil {
			t.Fatal(err)
		}
		for _, organizationID := range []string{s.newID(), otherOrg} {
			for _, badKeyID := range []string{"", "not-a-uuid"} {
				if _, err := revoke(t, organizationID, badKeyID); connect.CodeOf(err) != connect.CodeNotFound {
					t.Errorf("revoke %q in organization %s: %v, want not_found", badKeyID, organizationID, err)
				}
			}
		}
	})
}
