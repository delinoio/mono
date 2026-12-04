// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"net/http"
	"strings"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// These tests check that the fake applies the validation and lifetime rules of
// sandrun-api, so that a caller cannot pass against the fake and fail against
// the real server.

func TestCreateOrganizationName(t *testing.T) {
	t.Parallel()

	s := New()
	t.Cleanup(s.Close)
	client := sandrunv1connect.NewOrganizationServiceClient(http.DefaultClient, s.URL)

	for _, tc := range []struct {
		label   string
		name    string
		wantErr string
	}{
		{label: "100 ASCII", name: strings.Repeat("a", 100)},
		{label: "101 ASCII", name: strings.Repeat("a", 101), wantErr: "invalid name: must be at most 100 characters"},
		{label: "100 Hangul", name: strings.Repeat("한", 100)},
		{label: "101 Hangul", name: strings.Repeat("한", 101), wantErr: "invalid name: must be at most 100 characters"},
		{label: "preserve surrounding spaces", name: "  한  "},
		{label: "empty", wantErr: "invalid name: is required"},
		{label: "whitespace only", name: " \t　", wantErr: "invalid name: is required"},
		{label: "C0 control", name: "a\x1fb", wantErr: "invalid name: must not contain control characters"},
		{label: "DEL control", name: "a\x7fb", wantErr: "invalid name: must not contain control characters"},
		{label: "C1 control", name: "a\u0085b", wantErr: "invalid name: must not contain control characters"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			before := len(s.Organizations())
			res, err := client.CreateOrganization(t.Context(), listTestRequest(&sandrunv1.CreateOrganizationRequest{Name: tc.name}))
			if tc.wantErr != "" {
				assertInvalidListFilter(t, err, tc.wantErr)
				if after := len(s.Organizations()); after != before {
					t.Errorf("organizations after rejected creation = %d, want %d", after, before)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Msg.GetOrganization().GetName(); got != tc.name {
				t.Errorf("created organization name = %q, want %q", got, tc.name)
			}
			if after := len(s.Organizations()); after != before+1 {
				t.Errorf("organizations after creation = %d, want %d", after, before+1)
			}
		})
	}

	t.Run("invalid UTF-8", func(t *testing.T) {
		// The protobuf codec rejects invalid UTF-8 before it reaches the handler.
		before := len(s.Organizations())
		_, err := (&orgService{s: s}).CreateOrganization(t.Context(), connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "a\xffb"}))
		assertInvalidListFilter(t, err, "invalid name: must be valid UTF-8")
		if after := len(s.Organizations()); after != before {
			t.Errorf("organizations after rejected creation = %d, want %d", after, before)
		}
	})

	t.Run("seeding helper keeps its name", func(t *testing.T) {
		long := strings.Repeat("a", 150)
		if got := s.AddOrganization(long).GetName(); got != long {
			t.Errorf("seeded organization name has %d characters, want %d", len(got), len(long))
		}
	})
}
