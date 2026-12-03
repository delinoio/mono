// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestCreateOrganizationCommitRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		rollback  bool
		wantStore int
	}{
		// PostgreSQL commits, but the COMMIT reply never reaches the API.
		{name: "lost commit reply returns the committed organization", wantStore: 1},
		// PostgreSQL confirms that COMMIT rolled the transaction back.
		{name: "acknowledged rollback fails", rollback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := newCommitReplyFault(t, func(query string) bool {
				return strings.HasPrefix(query, "INSERT INTO organizations (")
			}, false, tc.rollback)
			fault.deliverReply = tc.rollback
			env := testenv.New(t, createFailTiming(8*time.Second, 20*time.Millisecond), func(o *app.Options) { fault.install(t, o) })
			ctx := t.Context()
			alice := env.User("alice")

			type result struct {
				resp *connect.Response[ownsandv1.CreateOrganizationResponse]
				err  error
			}
			done := make(chan result, 1)
			go func() {
				resp, err := alice.Organization.CreateOrganization(ctx, connect.NewRequest(&ownsandv1.CreateOrganizationRequest{Name: "Acme"}))
				done <- result{resp, err}
			}()
			if tc.rollback {
				fault.wantOutcome(t, "ROLLBACK")
			} else {
				fault.wantOutcome(t, "COMMIT")
				fault.release()
			}
			var got result
			select {
			case got = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("CreateOrganization did not return")
			}

			var stored, memberships, audits int
			var storedID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*), coalesce(min(organization_id::text), '') FROM organizations WHERE name = 'Acme'").Scan(&stored, &storedID); err != nil {
				t.Fatal(err)
			}
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM memberships m JOIN organizations o USING (organization_id) WHERE o.name = 'Acme'").Scan(&memberships); err != nil {
				t.Fatal(err)
			}
			if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM audit_events a JOIN organizations o USING (organization_id) WHERE o.name = 'Acme'").Scan(&audits); err != nil {
				t.Fatal(err)
			}
			if stored != tc.wantStore || memberships != tc.wantStore || audits != tc.wantStore {
				t.Fatalf("stored organizations/memberships/audits = %d/%d/%d, want %d each", stored, memberships, audits, tc.wantStore)
			}
			if tc.rollback {
				if connect.CodeOf(got.err) != connect.CodeInternal {
					t.Fatalf("CreateOrganization error = %v, want internal", got.err)
				}
				return
			}
			if got.err != nil {
				t.Fatalf("CreateOrganization after lost COMMIT reply: %v", got.err)
			}
			org := got.resp.Msg.GetOrganization()
			if org.GetOrganizationId() != storedID || org.GetName() != "Acme" || org.GetCallerRole() != ownsandv1.Role_ROLE_OWNER {
				t.Fatalf("response organization = %v, want stored id %q as OWNER", org, storedID)
			}
			listed, err := alice.Organization.GetOrganization(ctx, connect.NewRequest(&ownsandv1.GetOrganizationRequest{OrganizationId: storedID}))
			if err != nil {
				t.Fatal(err)
			}
			if !listed.Msg.GetOrganization().GetCreateTime().AsTime().Equal(org.GetCreateTime().AsTime()) {
				t.Fatalf("create_time differs: created %v, got %v", org.GetCreateTime(), listed.Msg.GetOrganization().GetCreateTime())
			}
		})
	}
}
