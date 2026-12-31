// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

const (
	ok   connect.Code = 0
	deny              = connect.CodePermissionDenied
	nf                = connect.CodeNotFound
	// skip marks a caller that the matrix does not run for a case.
	skip connect.Code = 999
)

// matrixCase is one organization-scoped RPC with the expected code per
// caller. Outsiders and personal API keys of another organization always
// get not_found on DevSessionService and permission_denied (keys) or
// not_found (outsiders) elsewhere.
type matrixCase struct {
	name                         string
	call                         func(ctx context.Context, c *testenv.Clients, orgID string) error
	owner, admin, member, apiKey connect.Code
}

func matrixCases(org testenv.Org) []matrixCase {
	nonexistent := "01900000-0000-7000-8000-000000000000"
	mask := &fieldmaskpb.FieldMask{Paths: []string{"max_dev_sessions_per_user"}}
	return []matrixCase{
		{"GetOrganization", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.Organization.GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: o}))
			return err
		}, ok, ok, ok, deny},
		{"UpdateOrganizationSettings", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.Organization.UpdateOrganizationSettings(ctx, connect.NewRequest(&sandrunv1.UpdateOrganizationSettingsRequest{
				OrganizationId: o, Settings: &sandrunv1.OrganizationSettings{}, UpdateMask: mask}))
			return err
		}, ok, ok, deny, deny},
		{"TransferOwnership", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.Organization.TransferOwnership(ctx, connect.NewRequest(&sandrunv1.TransferOwnershipRequest{OrganizationId: o, UserId: "nobody"}))
			return err
		}, nf, deny, deny, deny},
		{"DeleteOrganization", func(ctx context.Context, c *testenv.Clients, o string) error {
			// The owner case is TestDeleteOrganizationHooks.
			_, err := c.Organization.DeleteOrganization(ctx, connect.NewRequest(&sandrunv1.DeleteOrganizationRequest{OrganizationId: o}))
			return err
		}, skip, deny, deny, deny},
		{"CreateInvitation", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.Member.CreateInvitation(ctx, connect.NewRequest(&sandrunv1.CreateInvitationRequest{OrganizationId: o, Role: sandrunv1.Role_ROLE_MEMBER}))
			return err
		}, ok, ok, deny, deny},
		{"ListInvitations", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.Member.ListInvitations(ctx, connect.NewRequest(&sandrunv1.ListInvitationsRequest{OrganizationId: o}))
			return err
		}, ok, ok, deny, deny},
		{"RevokeInvitation", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.Member.RevokeInvitation(ctx, connect.NewRequest(&sandrunv1.RevokeInvitationRequest{OrganizationId: o, InvitationId: nonexistent}))
			return err
		}, nf, nf, deny, deny},
		{"ListMembers", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.Member.ListMembers(ctx, connect.NewRequest(&sandrunv1.ListMembersRequest{OrganizationId: o}))
			return err
		}, ok, ok, ok, deny},
		{"UpdateMemberRole", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.Member.UpdateMemberRole(ctx, connect.NewRequest(&sandrunv1.UpdateMemberRoleRequest{OrganizationId: o, UserId: org.Member, Role: sandrunv1.Role_ROLE_MEMBER}))
			return err
		}, ok, ok, deny, deny},
		{"RemoveMember", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: o, UserId: "nobody"}))
			return err
		}, nf, nf, deny, deny},
		{"CreateApiKey", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: o, Name: "k"}))
			return err
		}, ok, ok, ok, deny},
		{"ListApiKeys", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.APIKey.ListApiKeys(ctx, connect.NewRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: o}))
			return err
		}, ok, ok, ok, deny},
		{"RevokeApiKey", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.APIKey.RevokeApiKey(ctx, connect.NewRequest(&sandrunv1.RevokeApiKeyRequest{OrganizationId: o, ApiKeyId: nonexistent}))
			return err
		}, nf, nf, nf, deny},
		{"ListAuditEvents", func(ctx context.Context, c *testenv.Clients, o string) error {
			_, err := c.Audit.ListAuditEvents(ctx, connect.NewRequest(&sandrunv1.ListAuditEventsRequest{OrganizationId: o}))
			return err
		}, ok, ok, ok, deny},
		{"DevSessionService (fake layer)", func(ctx context.Context, c *testenv.Clients, o string) error {
			return listProfiles(c, o)
		}, ok, ok, ok, ok},
	}
}

func TestAuthorizationMatrix(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, withFakeDevSessions())
	ctx := context.Background()
	org := env.NewOrg("alice")
	other := env.NewOrg("bob")
	_, memberKey := env.NewAPIKey(org.ID, org.Member)
	_, otherKey := env.NewAPIKey(other.ID, other.Owner)
	callers := []struct {
		name string
		c    *testenv.Clients
	}{
		{"owner", env.User(org.Owner)}, {"admin", env.User(org.Admin)}, {"member", env.User(org.Member)},
		{"api_key", env.Bearer(memberKey)}, {"outsider", env.User("outsider")}, {"other_org_api_key", env.Bearer(otherKey)},
	}
	for _, tc := range matrixCases(org) {
		for i, caller := range callers {
			want := [...]connect.Code{tc.owner, tc.admin, tc.member, tc.apiKey, nf, tc.apiKey}[i]
			if i == 5 && tc.apiKey == ok {
				// A key of another organization gets not_found where keys
				// are accepted.
				want = nf
			}
			if want == skip {
				continue
			}
			err := tc.call(ctx, caller.c, org.ID)
			if got := testenv.Code(err); got != want {
				t.Errorf("%s as %s: %v (%v), want %v", tc.name, caller.name, got, err, want)
			}
		}
	}
	// The three RPCs without organization_id reject personal API keys.
	key := env.Bearer(memberKey)
	_, err := key.Organization.CreateOrganization(ctx, connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "x"}))
	wantCode(t, "CreateOrganization with key", err, deny)
	_, err = key.Organization.ListOrganizations(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
	wantCode(t, "ListOrganizations with key", err, deny)
	_, err = key.Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{InvitationSecret: "sri_x"}))
	wantCode(t, "AcceptInvitation with key", err, deny)
	// An invitation secret is not a bearer credential.
	inv, _ := env.User(org.Owner).Member.CreateInvitation(ctx, connect.NewRequest(&sandrunv1.CreateInvitationRequest{OrganizationId: org.ID, Role: sandrunv1.Role_ROLE_MEMBER}))
	_, err = env.Bearer(inv.Msg.GetInvitationSecret()).Organization.ListOrganizations(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
	wantCode(t, "invitation secret as bearer", err, connect.CodeUnauthenticated)
}

func tightLimits(now func() time.Time) api.Limits {
	return api.Limits{
		PerPrefix:    ratelimit.New(10.0/60, 10, now),
		PerUser:      ratelimit.New(10.0/60, 10, now),
		PerClient:    ratelimit.New(1000, 1000, now),
		PerDelegated: ratelimit.New(1000, 1000, now),
	}
}

func TestAcceptInvitationRateLimits(t *testing.T) {
	t.Parallel()
	var env *testenv.Env
	clock := func() time.Time { return env.Clock.Now() }
	env = testenv.New(t, testenv.WithLimits(tightLimits(clock)))
	ctx := context.Background()
	// Per user: the 11th call in a minute is rejected, whatever the secret.
	u := env.User("u")
	for i := 0; i < 10; i++ {
		_, err := u.Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{InvitationSecret: "sri_" + string(rune('a'+i)) + "xyz"}))
		wantCode(t, "unknown invitation", err, nf)
	}
	_, err := u.Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{InvitationSecret: "sri_zzzz"}))
	wantCode(t, "11th call of one user", err, connect.CodeResourceExhausted)
	// Per invitation prefix: 10 users guessing one prefix exhaust it.
	for i := 0; i < 10; i++ {
		_, err := env.User(string(rune('a'+i))).Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{InvitationSecret: "sri_samepfx"}))
		wantCode(t, "guess", err, nf)
	}
	_, err = env.User("fresh").Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{InvitationSecret: "sri_samepfx2"}))
	wantCode(t, "11th call of one prefix", err, connect.CodeResourceExhausted)
	// Tokens refill over time.
	env.Clock.Advance(time.Minute)
	_, err = u.Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{InvitationSecret: "sri_zzzz"}))
	wantCode(t, "after a minute", err, nf)
}

func TestAPIKeyFailureRateLimit(t *testing.T) {
	t.Parallel()
	var env *testenv.Env
	clock := func() time.Time { return env.Clock.Now() }
	env = testenv.New(t, withFakeDevSessions(), testenv.WithLimits(tightLimits(clock)))
	orgID, secret := newRateLimitTestKey(t, env)
	// Successes take no tokens.
	for i := 0; i < 20; i++ {
		if err := listProfiles(env.Bearer(secret), orgID); err != nil {
			t.Fatal(err)
		}
	}
	prefix := auth.DisplayPrefix(auth.SecretAPIKey, secret)
	bad := prefix + "AAAA"
	for i := 0; i < 10; i++ {
		wantCode(t, "bad key", listProfiles(env.Bearer(bad), orgID), connect.CodeUnauthenticated)
	}
	err := listProfiles(env.Bearer(bad), orgID)
	wantCode(t, "11th failure", err, connect.CodeResourceExhausted)
	if err == nil || err.Error() != "resource_exhausted: rate limit exceeded; retry in 6 s" {
		t.Errorf("prefix limit retry: %v", err)
	}
	wantCode(t, "valid key with an exhausted prefix", listProfiles(env.Bearer(secret), orgID), ok)
	wantCode(t, "bare display prefix", listProfiles(env.Bearer(prefix), orgID), connect.CodeResourceExhausted)
	env.Clock.Advance(6 * time.Second)
	wantCode(t, "failure after prefix refill", listProfiles(env.Bearer(bad), orgID), connect.CodeUnauthenticated)
	wantCode(t, "rejection within the warning interval", listProfiles(env.Bearer(bad), orgID), connect.CodeResourceExhausted)
	env.Clock.Advance(4 * time.Second)
	wantCode(t, "bare display prefix after warning interval", listProfiles(env.Bearer(prefix), orgID), connect.CodeResourceExhausted)

	logs := env.Logs.String()
	if strings.Contains(logs, bad) || strings.Contains(logs, secret) {
		t.Fatal("RPC logs contain a presented key value")
	}
	var warnings []string
	var warningRPCs []string
	var limitedRPCs []string
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		var record struct {
			Message   string `json:"msg"`
			Level     string `json:"level"`
			KeyPrefix string `json:"key_prefix"`
			RPCID     string `json:"rpc_id"`
			Code      string `json:"code"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		switch {
		case record.Message == "api_key_prefix_rate_limited":
			if record.Level != "WARN" || record.RPCID == "" {
				t.Fatal("prefix warning must have WARN level and an RPC ID")
			}
			warnings = append(warnings, record.KeyPrefix)
			warningRPCs = append(warningRPCs, record.RPCID)
		case record.Message == "rpc" && record.Code == "resource_exhausted":
			limitedRPCs = append(limitedRPCs, record.RPCID)
		}
	}
	if len(warnings) != 2 || warnings[0] != prefix || warnings[1] != "[redacted]" {
		t.Fatal("expected one display prefix warning and one redacted warning 10 seconds later")
	}
	if len(limitedRPCs) != 4 || warningRPCs[0] != limitedRPCs[0] || warningRPCs[1] != limitedRPCs[3] {
		t.Fatal("prefix warnings must correlate with the first and last rate-limited RPCs")
	}
}

func TestAPIKeyClientLimitConcurrentFailures(t *testing.T) {
	t.Parallel()
	var env *testenv.Env
	clock := func() time.Time { return env.Clock.Now() }
	limits := tightLimits(clock)
	limits.PerPrefix = ratelimit.New(1000, 1000, clock)
	limits.PerClient = ratelimit.New(0.001, 5, clock)
	env = testenv.New(t, withFakeDevSessions(), testenv.WithLimits(limits))
	orgID, _ := newRateLimitTestKey(t, env)

	const requests = 40
	keys := make([]string, requests)
	for i := range keys {
		key, err := auth.NewSecret(auth.SecretAPIKey)
		if err != nil {
			t.Fatal(err)
		}
		keys[i] = key.Value
	}

	start := make(chan struct{})
	results := make(chan connect.Code, requests)
	for _, key := range keys {
		go func() {
			<-start
			results <- connect.CodeOf(listProfiles(env.Bearer(key), orgID))
		}()
	}
	close(start)
	counts := make(map[connect.Code]int)
	for range requests {
		counts[<-results]++
	}
	if counts[connect.CodeUnauthenticated] != 5 || counts[connect.CodeResourceExhausted] != 35 {
		t.Fatalf("Connect status counts: %v, want 5 unauthenticated and 35 resource_exhausted", counts)
	}
	t.Log("40 requests returned 5 unauthenticated and 35 resource_exhausted")
}

func TestValidAPIKeyRefundsClientToken(t *testing.T) {
	t.Parallel()
	var env *testenv.Env
	clock := func() time.Time { return env.Clock.Now() }
	limits := tightLimits(clock)
	limits.PerClient = ratelimit.New(0.001, 5, clock)
	env = testenv.New(t, withFakeDevSessions(), testenv.WithLimits(limits))
	orgID, secret := newRateLimitTestKey(t, env)

	for i := 0; i < 20; i++ {
		wantCode(t, "valid key", listProfiles(env.Bearer(secret), orgID), ok)
	}
	// Change the hash while keeping the key format and display prefix.
	bad := secret[:len(secret)-2] + "AA"
	if bad == secret {
		bad = secret[:len(secret)-2] + "BA"
	}
	for range 5 {
		wantCode(t, "bad key", listProfiles(env.Bearer(bad), orgID), connect.CodeUnauthenticated)
	}
	wantCode(t, "sixth invalid key", listProfiles(env.Bearer(bad), orgID), connect.CodeResourceExhausted)
	wantCode(t, "valid key with an exhausted client bucket", listProfiles(env.Bearer(secret), orgID), connect.CodeResourceExhausted)
	t.Log("20 valid calls succeeded, 5 invalid calls returned unauthenticated, and the empty bucket rejected both keys")
}

func TestAPIKeyLookupErrorRefundsClientToken(t *testing.T) {
	t.Parallel()
	var env *testenv.Env
	clock := func() time.Time { return env.Clock.Now() }
	limits := tightLimits(clock)
	limits.PerClient = ratelimit.New(0.001, 1, clock)
	env = testenv.New(t, withFakeDevSessions(), testenv.WithLimits(limits))
	orgID, secret := newRateLimitTestKey(t, env)
	client := env.Bearer(secret)

	// Make the key query fail while leaving the isolated fixture reachable.
	if _, err := env.DB.Pool.Exec(t.Context(), "ALTER TABLE api_keys RENAME TO unavailable_api_keys"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		wantCode(t, "key lookup storage error", listProfiles(client, orgID), connect.CodeInternal)
	}
	if _, err := env.DB.Pool.Exec(t.Context(), "ALTER TABLE unavailable_api_keys RENAME TO api_keys"); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "valid key after storage recovery", listProfiles(client, orgID), ok)
	t.Log("both failed reads returned internal and the valid call succeeded after storage recovered")
}

func TestAPIKeyFailureWithExhaustedPrefixTakesClientToken(t *testing.T) {
	t.Parallel()
	var env *testenv.Env
	clock := func() time.Time { return env.Clock.Now() }
	limits := tightLimits(clock)
	limits.PerPrefix = ratelimit.New(10.0/60, 2, clock)
	limits.PerClient = ratelimit.New(10.0/60, 5, clock)
	env = testenv.New(t, withFakeDevSessions(), testenv.WithLimits(limits))
	orgID, secret := newRateLimitTestKey(t, env)

	// Change the hash while keeping a well-formed value with the same prefix.
	bad := secret[:len(secret)-2] + "AA"
	if bad == secret {
		bad = secret[:len(secret)-2] + "BA"
	}
	for i := 0; i < 2; i++ {
		wantCode(t, "unknown key", listProfiles(env.Bearer(bad), orgID), connect.CodeUnauthenticated)
	}
	for i := 0; i < 3; i++ {
		wantCode(t, "unknown key with exhausted prefix", listProfiles(env.Bearer(bad), orgID), connect.CodeResourceExhausted)
	}
	wantCode(t, "different prefix from the same client", listProfiles(env.Bearer("sandrun_"), orgID), connect.CodeResourceExhausted)
}

func newRateLimitTestKey(t *testing.T, env *testenv.Env) (orgID, secret string) {
	t.Helper()
	// An owner-only organization keeps invitation acceptance from charging the client bucket.
	const owner = "alice"
	resp, err := env.User(owner).Organization.CreateOrganization(t.Context(),
		connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: "Rate limit test"}))
	if err != nil {
		t.Fatal(err)
	}
	orgID = resp.Msg.GetOrganization().GetOrganizationId()
	_, secret = env.NewAPIKey(orgID, owner)
	return orgID, secret
}

func TestClientAddressLimit(t *testing.T) {
	t.Parallel()
	var env *testenv.Env
	clock := func() time.Time { return env.Clock.Now() }
	limits := tightLimits(clock)
	limits.PerUser = ratelimit.New(1000, 1000, clock)
	limits.PerPrefix = ratelimit.New(1000, 1000, clock)
	limits.PerClient = ratelimit.New(2, 60, clock)
	env = testenv.New(t, testenv.WithLimits(limits))
	ctx := context.Background()
	// The shared client bucket: 60 at once from one address.
	for i := 0; i < 60; i++ {
		_, err := env.User("u").Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{InvitationSecret: "sri_x"}))
		wantCode(t, "call", err, nf)
	}
	_, err := env.User("v").Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{InvitationSecret: "sri_y"}))
	wantCode(t, "61st call of one address", err, connect.CodeResourceExhausted)
	// Outside an RPC there is no client address, so only the per-user
	// bucket of the OwnSand link validation applies.
	if err := env.App.Service.AllowOwnSandLinkValidation(ctx, "u"); err != nil {
		t.Fatalf("validation without a client address: %v", err)
	}
}
