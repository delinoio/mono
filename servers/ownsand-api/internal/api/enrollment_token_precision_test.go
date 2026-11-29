// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func requireEnrollmentToken(t *testing.T, token *ownsandv1.EnrollmentToken, create, expire time.Time, state ownsandv1.EnrollmentTokenState) {
	t.Helper()
	if token.GetCreateTime() == nil || token.GetExpireTime() == nil ||
		!token.GetCreateTime().AsTime().Equal(create) || !token.GetExpireTime().AsTime().Equal(expire) ||
		token.GetState() != state {
		t.Fatalf("token timestamps and state = (%v, %v, %v), want (%v, %v, %v)",
			token.GetCreateTime().AsTime(), token.GetExpireTime().AsTime(), token.GetState(), create, expire, state)
	}
}

func TestEnrollmentTokenNanosecondLifetimes(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	device := org.OwnerClient.Device
	agent := env.Clients("").Agent
	const pending = ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_PENDING
	const expired = ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_EXPIRED
	const used = ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_USED
	const revoked = ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_REVOKED

	create := func(ttl time.Duration) *ownsandv1.CreateEnrollmentTokenResponse {
		t.Helper()
		resp, err := device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{
			OrganizationId: org.ID, Ttl: durationpb.New(ttl),
		}))
		if err != nil {
			t.Fatal(err)
		}
		now := env.Clock.Now()
		requireEnrollmentToken(t, resp.Msg.GetToken(), now, now.Add(ttl), pending)
		return resp.Msg
	}
	list := func() []*ownsandv1.EnrollmentToken {
		t.Helper()
		resp, err := device.ListEnrollmentTokens(ctx, connect.NewRequest(&ownsandv1.ListEnrollmentTokensRequest{OrganizationId: org.ID}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetTokens()
	}
	requireListed := func(token *ownsandv1.EnrollmentToken, state ownsandv1.EnrollmentTokenState) {
		t.Helper()
		tokens := list()
		i := slices.IndexFunc(tokens, func(row *ownsandv1.EnrollmentToken) bool {
			return row.GetEnrollmentTokenId() == token.GetEnrollmentTokenId()
		})
		if i < 0 {
			t.Fatal("created token missing from list")
		}
		requireEnrollmentToken(t, tokens[i], token.GetCreateTime().AsTime(), token.GetExpireTime().AsTime(), state)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	enroll := func(secret string) (*connect.Response[ownsandv1.EnrollResponse], error) {
		return agent.Enroll(ctx, connect.NewRequest(&ownsandv1.EnrollRequest{
			EnrollmentToken: secret, PublicKey: pub, Name: "host", HostOs: ownsandv1.HostOs_HOST_OS_LINUX,
			Arch: ownsandv1.Arch_ARCH_AMD64, AgentVersion: "1.0.0",
		}))
	}

	toUse := create(time.Nanosecond)
	toExpire := create(time.Nanosecond)
	requireListed(toUse.GetToken(), pending)
	requireListed(toExpire.GetToken(), pending)
	first, err := enroll(toUse.GetEnrollmentToken())
	if err != nil || first.Msg.GetDeviceId() == "" {
		t.Fatalf("enroll one nanosecond before expiry: %v", err)
	}
	again, err := enroll(toUse.GetEnrollmentToken())
	if err != nil || again.Msg.GetDeviceId() != first.Msg.GetDeviceId() {
		t.Fatalf("retry one nanosecond before expiry: %v", err)
	}

	env.Clock.Advance(time.Nanosecond)
	requireListed(toUse.GetToken(), used)
	requireListed(toExpire.GetToken(), expired)
	for _, token := range []*ownsandv1.CreateEnrollmentTokenResponse{toExpire, toUse} {
		_, err := enroll(token.GetEnrollmentToken())
		var connectErr *connect.Error
		if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeUnauthenticated || connectErr.Message() != "invalid enrollment token" {
			t.Fatalf("enroll at exact expiry: %v", err)
		}
	}

	// The clock is now 900 ns into a microsecond. The expiry is 400 ns into a later microsecond.
	env.Clock.Advance(899 * time.Nanosecond)
	cross := create(1500 * time.Nanosecond).GetToken()
	toRevoke := create(1500 * time.Nanosecond).GetToken()
	req := connect.NewRequest(&ownsandv1.RevokeEnrollmentTokenRequest{
		OrganizationId: org.ID, EnrollmentTokenId: toRevoke.GetEnrollmentTokenId(),
	})
	response, err := device.RevokeEnrollmentToken(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	requireEnrollmentToken(t, response.Msg.GetToken(), toRevoke.GetCreateTime().AsTime(), toRevoke.GetExpireTime().AsTime(), revoked)
	requireListed(cross, pending)
	env.Clock.Advance(1499 * time.Nanosecond)
	requireListed(cross, pending)
	env.Clock.Advance(time.Nanosecond)
	requireListed(cross, expired)
	requireListed(toRevoke, revoked)
	response, err = device.RevokeEnrollmentToken(ctx, connect.NewRequest(req.Msg))
	if err != nil {
		t.Fatal(err)
	}
	requireEnrollmentToken(t, response.Msg.GetToken(), toRevoke.GetCreateTime().AsTime(), toRevoke.GetExpireTime().AsTime(), revoked)

	requireListed(create(500*time.Millisecond).GetToken(), pending)
	requireListed(create(24*time.Hour).GetToken(), pending)

	count := len(list())
	for _, ttl := range []*durationpb.Duration{nil, {}, {Nanos: 1_000_000_000}, durationpb.New(-time.Nanosecond), durationpb.New(24*time.Hour + time.Nanosecond)} {
		_, err := device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: org.ID, Ttl: ttl}))
		if testenv.Code(err) != connect.CodeInvalidArgument {
			t.Fatalf("create with invalid TTL %v: %v", ttl, err)
		}
	}
	if got := len(list()); got != count {
		t.Fatalf("list has %d tokens after invalid creates, want %d", got, count)
	}
}

func TestEnrollmentTokenNanosecondMigrationKeepsLegacyWrites(t *testing.T) {
	t.Parallel()
	database, err := db.Open(t.Context(), dbtest.NewURLAtVersion(t, 19))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	const orgID = "018f0000-0000-7000-8000-000000000001"
	const memberID = "018f0000-0000-7000-8000-000000000002"
	const oldID = "018f0000-0000-7000-8000-000000000003"
	const newID = "018f0000-0000-7000-8000-000000000004"
	const userID = "alice"
	const userKind = ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER
	ctx := auth.WithPrincipal(t.Context(), auth.Principal{Kind: userKind, ID: userID})
	clock := testenv.NewClock()
	created := clock.Now().Add(-time.Microsecond)
	expires := clock.Now().Add(time.Microsecond)
	if _, err := database.Pool.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'org', $2)", orgID, created); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Pool.Exec(ctx, "INSERT INTO memberships (membership_id, organization_id, user_id, role, join_time) VALUES ($1, $2, $3, $4, $5)",
		memberID, orgID, userID, int16(ownsandv1.Role_ROLE_OWNER), created); err != nil {
		t.Fatal(err)
	}
	insertLegacy := func(id string) {
		t.Helper()
		if _, err := database.Pool.Exec(ctx, `INSERT INTO enrollment_tokens (enrollment_token_id, organization_id, secret_sha256, token_prefix, created_by_kind, created_by_id, create_time, expire_time)
			VALUES ($1, $2, $3, 'ose_legacy', $4, $5, $6, $7)`, id, orgID, auth.HashSecret(id), int16(userKind), userID, created, expires); err != nil {
			t.Fatal(err)
		}
	}
	insertLegacy(oldID)
	logger := slog.New(slog.DiscardHandler)
	if err := database.Migrate(ctx, logger); err != nil {
		t.Fatal(err)
	}
	insertLegacy(newID)

	handler := api.DeviceHandler{Service: &api.Service{DB: database, Logger: logger, Now: clock.Now}}
	requireLegacyList := func(state ownsandv1.EnrollmentTokenState) {
		t.Helper()
		resp, err := handler.ListEnrollmentTokens(ctx, connect.NewRequest(&ownsandv1.ListEnrollmentTokensRequest{OrganizationId: orgID}))
		if err != nil {
			t.Fatal(err)
		}
		rows := resp.Msg.GetTokens()
		if len(rows) != 2 || rows[0].GetEnrollmentTokenId() != oldID || rows[1].GetEnrollmentTokenId() != newID {
			t.Fatal("list must contain the tokens written before and after migration")
		}
		for _, row := range rows {
			requireEnrollmentToken(t, row, created, expires, state)
		}
	}
	requireLegacyList(ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_PENDING)
	clock.Advance(time.Microsecond)
	requireLegacyList(ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_EXPIRED)
}
