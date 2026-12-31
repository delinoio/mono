// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestPersonalAPIKeyLifecycle(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, withFakeDevSessions())
	ctx := context.Background()
	org := env.NewOrg("alice")
	member := env.User(org.Member)

	resp, err := member.APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "claude"}))
	if err != nil {
		t.Fatal(err)
	}
	secret, key := resp.Msg.GetSecret(), resp.Msg.GetApiKey()
	if !strings.HasPrefix(secret, "sandrun_") || len(secret) != len("sandrun_")+43 || key.GetDisplayPrefix() != secret[:len("sandrun_")+4] ||
		key.GetState() != sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE || key.GetExpiresAt() != nil || key.GetLastUsedAt() != nil {
		t.Fatalf("key %v / secret of %d bytes", key, len(secret))
	}
	var storedDigest []byte
	if err := env.DB.Pool.QueryRow(ctx, "SELECT secret_sha256 FROM api_keys WHERE api_key_id = $1", key.GetApiKeyId()).Scan(&storedDigest); err != nil {
		t.Fatal("read stored API key digest")
	}
	wantDigest := sha256.Sum256([]byte(secret))
	if !bytes.Equal(storedDigest, wantDigest[:]) {
		t.Fatal("stored API key digest does not match SHA-256 of the returned secret")
	}

	for _, name := range []string{"", strings.Repeat("k", 65)} {
		_, err := member.APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: name}))
		wantCode(t, "name "+name, err, connect.CodeInvalidArgument)
	}
	_, err = member.APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "past", ExpiresAt: timestamppb.New(env.Clock.Now().Add(-time.Second))}))
	wantCode(t, "past expiry", err, connect.CodeInvalidArgument)
	_, err = member.APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{
		OrganizationId: org.ID, Name: "malformed", ExpiresAt: &timestamppb.Timestamp{Seconds: env.Clock.Now().Unix(), Nanos: -1},
	}))
	wantCode(t, "malformed expiry", err, connect.CodeInvalidArgument)

	lastUsed := func() *time.Time {
		var used *time.Time
		if err := env.DB.Pool.QueryRow(ctx, "SELECT last_used_time FROM api_keys WHERE api_key_id = $1", key.GetApiKeyId()).Scan(&used); err != nil {
			t.Fatal(err)
		}
		return used
	}

	keyClient := env.Bearer(secret)
	_, err = keyClient.Organization.GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: org.ID}))
	wantCode(t, "GetOrganization with key", err, connect.CodePermissionDenied)
	_, err = keyClient.APIKey.ListApiKeys(ctx, connect.NewRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: org.ID}))
	wantCode(t, "ListApiKeys with key", err, connect.CodePermissionDenied)
	other := env.NewOrg("bob")
	wantCode(t, "key with another organization", listProfiles(keyClient, other.ID), connect.CodeNotFound)
	if got := lastUsed(); got != nil {
		t.Fatalf("last use after denied calls = %v, want nil", got)
	}

	// The denied calls did not consume the write interval.
	if err := listProfiles(keyClient, org.ID); err != nil {
		t.Fatalf("dev session RPC with key: %v", err)
	}
	first := lastUsed()
	if first == nil || !first.Equal(env.Clock.Now()) {
		t.Fatalf("last use = %v, want %v", first, env.Clock.Now())
	}
	env.Clock.Advance(30 * time.Second)
	if err := listProfiles(keyClient, org.ID); err != nil {
		t.Fatal(err)
	}
	if got := lastUsed(); got == nil || !got.Equal(*first) {
		t.Fatalf("last use within a minute = %v, want %v", got, first)
	}
	env.Clock.Advance(30 * time.Second)
	wantCode(t, "key with another organization after a minute", listProfiles(keyClient, other.ID), connect.CodeNotFound)
	if got := lastUsed(); got == nil || !got.Equal(*first) {
		t.Fatalf("last use after denied call = %v, want %v", got, first)
	}
	if err := listProfiles(keyClient, org.ID); err != nil {
		t.Fatal(err)
	}
	if got := lastUsed(); got == nil || !got.Equal(env.Clock.Now()) {
		t.Fatalf("last use after a minute = %v, want %v", got, env.Clock.Now())
	}

	// Each user lists and revokes only their own keys.
	_, aliceSecret := env.NewAPIKey(org.ID, org.Owner)
	list, err := member.APIKey.ListApiKeys(ctx, connect.NewRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: org.ID}))
	if err != nil || len(list.Msg.GetApiKeys()) != 1 || list.Msg.GetApiKeys()[0].GetApiKeyId() != key.GetApiKeyId() || list.Msg.GetApiKeys()[0].GetLastUsedAt() == nil {
		t.Fatalf("member keys: %v %v", list, err)
	}
	ownerKeys, _ := env.User(org.Owner).APIKey.ListApiKeys(ctx, connect.NewRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: org.ID}))
	_, err = env.User(org.Owner).APIKey.RevokeApiKey(ctx, connect.NewRequest(&sandrunv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: key.GetApiKeyId()}))
	wantCode(t, "owner revokes a member key", err, connect.CodeNotFound)
	if len(ownerKeys.Msg.GetApiKeys()) != 1 || ownerKeys.Msg.GetApiKeys()[0].GetApiKeyId() == key.GetApiKeyId() {
		t.Fatalf("owner keys: %v", ownerKeys)
	}

	rev, err := member.APIKey.RevokeApiKey(ctx, connect.NewRequest(&sandrunv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: key.GetApiKeyId()}))
	if err != nil || rev.Msg.GetApiKey().GetState() != sandrunv1.ApiKeyState_API_KEY_STATE_REVOKED || rev.Msg.GetApiKey().GetRevokedAt() == nil {
		t.Fatalf("revoke: %v %v", rev, err)
	}
	if _, err := member.APIKey.RevokeApiKey(ctx, connect.NewRequest(&sandrunv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: key.GetApiKeyId()})); err != nil {
		t.Fatalf("second revoke: %v", err)
	}
	wantCode(t, "revoked key", listProfiles(keyClient, org.ID), connect.CodeUnauthenticated)
	if err := listProfiles(env.Bearer(aliceSecret), org.ID); err != nil {
		t.Fatalf("owner key: %v", err)
	}

	// Wrong shapes and unknown keys are unauthenticated, also on RPCs that
	// reject keys.
	for _, bad := range []string{"sandrun_short", "sandrun_" + strings.Repeat("A", 43), secret + "x"} {
		wantCode(t, "bad key "+bad, listProfiles(env.Bearer(bad), org.ID), connect.CodeUnauthenticated)
		_, err := env.Bearer(bad).Organization.ListOrganizations(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
		wantCode(t, "bad key on ListOrganizations", err, connect.CodeUnauthenticated)
	}

	actions := auditActions(t, env, org.ID)
	if countAction(actions, sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_CREATED) != 2 || countAction(actions, sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_REVOKED) != 1 {
		t.Fatalf("audit %v", actions)
	}
}

func TestPersonalAPIKeyExpiry(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, withFakeDevSessions())
	ctx := context.Background()
	org := env.NewOrg("alice")
	resp, err := env.User(org.Member).APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{
		OrganizationId: org.ID, Name: "short", ExpiresAt: timestamppb.New(env.Clock.Now().Add(time.Hour))}))
	if err != nil {
		t.Fatal(err)
	}
	if err := listProfiles(env.Bearer(resp.Msg.GetSecret()), org.ID); err != nil {
		t.Fatalf("before expiry: %v", err)
	}
	env.Clock.Advance(time.Hour)
	wantCode(t, "after expiry", listProfiles(env.Bearer(resp.Msg.GetSecret()), org.ID), connect.CodeUnauthenticated)
	list, _ := env.User(org.Member).APIKey.ListApiKeys(ctx, connect.NewRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: org.ID}))
	if s := list.Msg.GetApiKeys()[0].GetState(); s != sandrunv1.ApiKeyState_API_KEY_STATE_EXPIRED {
		t.Fatalf("state %v", s)
	}
}

func TestCreateApiKeyExpiryStoragePrecision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		expiry     time.Duration
		wantWrites int
	}{
		{name: "sub-microsecond expiry", expiry: time.Nanosecond},
		{name: "one microsecond expiry", expiry: time.Microsecond, wantWrites: 1},
		{name: "no expiry", wantWrites: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			org := env.NewOrg("alice")
			req := &sandrunv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "precision"}
			if tc.expiry != 0 {
				req.ExpiresAt = timestamppb.New(env.Clock.Now().Add(tc.expiry))
			}
			resp, err := env.User(org.Member).APIKey.CreateApiKey(t.Context(), connect.NewRequest(req))
			if tc.wantWrites == 0 {
				wantCode(t, "expiry at storage precision", err, connect.CodeInvalidArgument)
				if resp != nil {
					t.Error("expected no response for rejected expiry")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				key := resp.Msg.GetApiKey()
				if key.GetState() != sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE {
					t.Errorf("state = %v, want ACTIVE", key.GetState())
				}
				got := key.GetExpiresAt()
				if (got != nil) != (req.ExpiresAt != nil) || (got != nil && !got.AsTime().Equal(req.ExpiresAt.AsTime())) {
					t.Errorf("expiry = %v, want %v", got, req.ExpiresAt)
				}
			}
			wantAPIKeyCreationWrites(t, env, org, tc.wantWrites)
		})
	}
}

func TestCreateApiKeyChecksExpiryAfterLockWait(t *testing.T) {
	t.Parallel()
	for _, lock := range []struct {
		name        string
		hold        func(*testing.T, *testenv.Env, testenv.Org) heldTx
		queryPrefix string
	}{
		{name: "membership", hold: func(t *testing.T, env *testenv.Env, org testenv.Org) heldTx {
			return holdTx(t, env, "SELECT 1 FROM memberships WHERE organization_id = $1 AND user_id = $2 FOR UPDATE", org.ID, org.Member)
		}, queryPrefix: "SELECT 1 FROM memberships WHERE organization_id = $1 AND user_id = $2 AND membership_id=$3 FOR KEY SHARE"},
		{name: "organization", hold: func(t *testing.T, env *testenv.Env, org testenv.Org) heldTx {
			return holdTx(t, env, "SELECT 1 FROM organizations WHERE organization_id = $1 FOR UPDATE", org.ID)
		}, queryPrefix: "SELECT 1 FROM organizations WHERE organization_id = $1 FOR KEY SHARE"},
	} {
		for _, tc := range []struct {
			name    string
			expiry  time.Duration
			elapsed time.Duration
			accept  bool
		}{
			{name: "before expiry", expiry: time.Hour, elapsed: 30 * time.Minute, accept: true},
			{name: "at expiry", expiry: time.Hour, elapsed: time.Hour},
			{name: "after expiry", expiry: time.Hour, elapsed: time.Hour + time.Second},
			{name: "at expiry at storage precision", expiry: time.Microsecond + time.Nanosecond, elapsed: time.Microsecond},
		} {
			t.Run(lock.name+"/"+tc.name, func(t *testing.T) {
				env := testenv.New(t)
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				org := env.NewOrg("alice")
				member := env.User(org.Member)
				expires := env.Clock.Now().Add(tc.expiry)
				holder := lock.hold(t, env, org)
				type result struct {
					response *connect.Response[sandrunv1.CreateApiKeyResponse]
					err      error
				}
				done := make(chan result, 1)
				go func() {
					resp, err := member.APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{
						OrganizationId: org.ID, Name: "locked", ExpiresAt: timestamppb.New(expires),
					}))
					done <- result{response: resp, err: err}
				}()
				waitForLockWaiter(t, ctx, env, lockWait{blockerPID: holder.pid, queryPrefix: lock.queryPrefix})
				env.Clock.Advance(tc.elapsed)
				checkTime := env.Clock.Now()
				holder.commit()
				got := <-done

				wantWrites := 0
				if tc.accept {
					if got.err != nil {
						t.Fatal(got.err)
					}
					key := got.response.Msg.GetApiKey()
					if key.GetState() != sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE || got.response.Msg.GetSecret() == "" ||
						!key.GetCreatedAt().AsTime().Equal(checkTime) || !key.GetExpiresAt().AsTime().Equal(expires) {
						t.Fatal("expected an active key with a secret, the post-lock creation time, and the requested expiry")
					}
					var storedTime time.Time
					if err := env.DB.Pool.QueryRow(ctx, "SELECT create_time FROM api_keys WHERE api_key_id = $1", key.GetApiKeyId()).Scan(&storedTime); err != nil {
						t.Fatal(err)
					}
					if !storedTime.Equal(checkTime) {
						t.Errorf("stored creation time = %v, want %v", storedTime, checkTime)
					}
					wantWrites = 1
				} else {
					wantCode(t, "expiry reached during lock wait", got.err, connect.CodeInvalidArgument)
					if got.err.Error() != "invalid_argument: invalid expires_at: must be in the future" || got.response != nil {
						t.Errorf("error = %v, response present = %v", got.err, got.response != nil)
					}
				}

				wantAPIKeyCreationWrites(t, env, org, wantWrites)
			})
		}
	}
}

func wantAPIKeyCreationWrites(t *testing.T, env *testenv.Env, org testenv.Org, want int) {
	t.Helper()
	var keys int
	if err := env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM api_keys WHERE organization_id = $1 AND user_id = $2", org.ID, org.Member).Scan(&keys); err != nil {
		t.Fatal(err)
	}
	if keys != want {
		t.Errorf("key rows = %d, want %d", keys, want)
	}
	if events := countAction(auditActions(t, env, org.ID), sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_CREATED); events != want {
		t.Errorf("key creation audit events = %d, want %d", events, want)
	}
}

// TestPersonalAPIKeyFollowsMembership checks that a key acts with its
// user's current membership: a demoted or removed user's key has no more
// access than the user.
func TestPersonalAPIKeyFollowsMembership(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, withFakeDevSessions())
	ctx := context.Background()
	org := env.NewOrg("alice")
	keyID, secret := env.NewAPIKey(org.ID, org.Admin)
	if err := listProfiles(env.Bearer(secret), org.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.User(org.Owner).Member.RemoveMember(ctx, connect.NewRequest(&sandrunv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Admin})); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "key after removal", listProfiles(env.Bearer(secret), org.ID), connect.CodeUnauthenticated)
	var revoked bool
	if err := env.DB.Pool.QueryRow(ctx, "SELECT revoke_time IS NOT NULL FROM api_keys WHERE api_key_id = $1", keyID).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("revoked %v, %v", revoked, err)
	}
	// A key whose membership row is gone without a revocation (defense in
	// depth) gets not_found.
	_, secret2 := env.NewAPIKey(org.ID, org.Member)
	if _, err := env.DB.Pool.Exec(ctx, "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", org.ID, org.Member); err != nil {
		t.Fatal(err)
	}
	wantCode(t, "key without membership", listProfiles(env.Bearer(secret2), org.ID), connect.CodeNotFound)
}

// An instance whose update matched no row because another instance wrote
// recently must not hold its own full-minute reservation. The next write is
// due one interval after the stored write.
func TestAPIKeyUseFollowsWriteOfAnotherInstance(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, withFakeDevSessions())
	replica := env.NewReplica(t, withFakeDevSessions())
	ctx := context.Background()
	org := env.NewOrg("alice")
	keyID, secret := env.NewAPIKey(org.ID, org.Member)
	lastUsed := func() *time.Time {
		var used *time.Time
		if err := env.DB.Pool.QueryRow(ctx, "SELECT last_used_time FROM api_keys WHERE api_key_id = $1", keyID).Scan(&used); err != nil {
			t.Fatal(err)
		}
		return used
	}
	wantLastUsed := func(what string, want time.Time) {
		t.Helper()
		if got := lastUsed(); got == nil || !got.Equal(want) {
			t.Fatalf("%s: last use = %v, want %v", what, got, want)
		}
	}

	t0 := env.Clock.Now()
	if err := listProfiles(replica.Bearer(secret), org.ID); err != nil {
		t.Fatal(err)
	}
	wantLastUsed("write by the replica", t0)

	// The first instance matches no row. Its reservation must follow t0.
	env.Clock.Advance(30 * time.Second)
	if err := listProfiles(env.Bearer(secret), org.ID); err != nil {
		t.Fatal(err)
	}
	wantLastUsed("skipped update", t0)

	// The stored write is now more than a minute old, but the skipped attempt
	// at t0+30s is not.
	env.Clock.Advance(31 * time.Second)
	if err := listProfiles(env.Bearer(secret), org.ID); err != nil {
		t.Fatal(err)
	}
	wantLastUsed("update one interval after the stored write", env.Clock.Now())
}

// An instance whose update waits for another instance's uncommitted write
// must read the committed time afterwards, not the snapshot from before the
// wait. Otherwise it keeps its own reservation and skips a write that is due
// one interval after the stored write.
func TestAPIKeyUseFollowsOverlappingWriteOfAnotherInstance(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, withFakeDevSessions())
	replica := env.NewReplica(t, withFakeDevSessions())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	org := env.NewOrg("alice")
	keyID, secret := env.NewAPIKey(org.ID, org.Member)
	lastUsed := func() *time.Time {
		var used *time.Time
		if err := env.DB.Pool.QueryRow(ctx, "SELECT last_used_time FROM api_keys WHERE api_key_id = $1", keyID).Scan(&used); err != nil {
			t.Fatal(err)
		}
		return used
	}
	wantLastUsed := func(what string, want time.Time) {
		t.Helper()
		if got := lastUsed(); got == nil || !got.Equal(want) {
			t.Fatalf("%s: last use = %v, want %v", what, got, want)
		}
	}

	// The first instance's first-use write is still uncommitted when the
	// replica starts its own update.
	t0 := env.Clock.Now()
	holder := holdTx(t, env, "UPDATE api_keys SET last_used_time = $2 WHERE api_key_id = $1", keyID, t0)
	env.Clock.Advance(30 * time.Second)
	done := make(chan error, 1)
	go func() { done <- listProfiles(replica.Bearer(secret), org.ID) }()
	waitForLockWaiter(t, ctx, env, lockWait{blockerPID: holder.pid, queryPrefix: "UPDATE api_keys SET last_used_time"})
	holder.commit()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	wantLastUsed("replica skipped its update", t0)

	// The replica's own attempt at t0+30s is not yet one interval old, but the
	// stored write at t0 is.
	env.Clock.Advance(31 * time.Second)
	if err := listProfiles(replica.Bearer(secret), org.ID); err != nil {
		t.Fatal(err)
	}
	wantLastUsed("update one interval after the stored write", env.Clock.Now())

	// Writes stay at least one interval apart.
	written := env.Clock.Now()
	env.Clock.Advance(59 * time.Second)
	for _, instance := range []*testenv.Env{replica, env} {
		if err := listProfiles(instance.Bearer(secret), org.ID); err != nil {
			t.Fatal(err)
		}
	}
	wantLastUsed("calls within one interval", written)
}

// A key creation that passed Authorize before a membership removal committed
// must not leave an unrevoked key behind.
func TestCreateApiKeyAfterConcurrentRemoval(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	org := env.NewOrg("alice")
	// The held deletion stands in for a RemoveMember that commits while the
	// creation runs.
	holder := holdTx(t, env, "DELETE FROM memberships WHERE organization_id = $1 AND user_id = $2", org.ID, org.Member)
	errc := make(chan error, 1)
	go func() {
		_, err := env.User(org.Member).APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "late"}))
		errc <- err
	}()
	waitForLockWaiter(t, ctx, env, lockWait{blockerPID: holder.pid, queryPrefix: "SELECT 1 FROM memberships WHERE organization_id = $1 AND user_id = $2 AND membership_id=$3 FOR KEY SHARE"})
	holder.commit()
	wantCode(t, "create after removal", <-errc, connect.CodeNotFound)
	var keys int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM api_keys WHERE organization_id = $1 AND user_id = $2", org.ID, org.Member).Scan(&keys); err != nil || keys != 0 {
		t.Fatalf("keys of the removed user = %d, %v", keys, err)
	}
}
