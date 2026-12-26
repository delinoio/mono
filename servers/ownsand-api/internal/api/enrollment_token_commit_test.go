// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// enrollmentTokenCounts returns the number of enrollment token rows and of
// ENROLLMENT_TOKEN_CREATED audit events of the organization.
func enrollmentTokenCounts(t *testing.T, env *testenv.Env, orgID string) (tokens, audits int) {
	t.Helper()
	if err := env.DB.Pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM enrollment_tokens WHERE organization_id = $1),
		(SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2)`,
		orgID, int16(ownsandv1.AuditAction_AUDIT_ACTION_ENROLLMENT_TOKEN_CREATED)).Scan(&tokens, &audits); err != nil {
		t.Fatal(err)
	}
	return tokens, audits
}

func TestCreateEnrollmentTokenCommitRecovery(t *testing.T) {
	t.Parallel()
	type result struct {
		resp *connect.Response[ownsandv1.CreateEnrollmentTokenResponse]
		err  error
	}
	for _, tc := range []struct {
		name     string
		rollback bool
		// early drops the API connection first and holds COMMIT, so the
		// original transaction is still settling when recovery starts.
		early bool
		// stayHeld keeps COMMIT held until the RPC has returned, so the
		// recovery wait outlasts its budget and the outcome is inconclusive.
		stayHeld  bool
		budget    time.Duration
		wantStore int
	}{
		// PostgreSQL commits, but the COMMIT reply never reaches the API.
		{name: "lost commit reply returns the committed token and its secret", wantStore: 1},
		// PostgreSQL confirms that COMMIT rolled the transaction back.
		{name: "acknowledged rollback fails", rollback: true},
		// The connection drops while COMMIT is still settling. Recovery
		// waits for it, so the first observation is not a rollback verdict.
		{name: "delayed commit returns the committed token and its secret", early: true, wantStore: 1},
		// The same wait ends in a rollback: the original error, no records.
		{name: "delayed rollback fails", early: true, rollback: true},
		// COMMIT settles after the recovery budget: the outcome is
		// inconclusive, so no secret is disclosed and no token is added.
		{name: "settlement beyond the budget is unresolved", early: true, stayHeld: true, budget: 400 * time.Millisecond, wantStore: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var armed atomic.Bool
			fault := newCommitReplyFault(t, func(query string) bool {
				return armed.Load() && strings.HasPrefix(query, "INSERT INTO enrollment_tokens (")
			}, tc.early, tc.rollback)
			fault.deliverReply = tc.rollback && !tc.early
			budget := tc.budget
			if budget == 0 {
				budget = 8 * time.Second
			}
			env := testenv.New(t, createFailTiming(budget, 20*time.Millisecond), func(o *app.Options) { fault.install(t, o) })
			org := env.NewOrg("alice")
			ctx := t.Context()
			c := org.OwnerClient
			armed.Store(true)

			done := make(chan result, 1)
			go func() {
				resp, err := c.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{
					OrganizationId: org.ID, Ttl: durationpb.New(time.Hour),
				}))
				done <- result{resp, err}
			}()
			wait := func() result {
				select {
				case got := <-done:
					return got
				case <-time.After(10 * time.Second):
					t.Fatal("CreateEnrollmentToken did not return")
					return result{}
				}
			}
			var got result
			switch {
			case tc.stayHeld:
				got = wait()
				fault.release()
				fault.wantOutcome(t, "COMMIT")
			case tc.early:
				// Release the held COMMIT only after the recovery waits
				// for the lock of the original transaction.
				waitForCreateKeyLock(t, env)
				fault.release()
				if tc.rollback {
					fault.wantOutcome(t, "ROLLBACK")
				} else {
					fault.wantOutcome(t, "COMMIT")
				}
				got = wait()
			default:
				if tc.rollback {
					fault.wantOutcome(t, "ROLLBACK")
				} else {
					fault.wantOutcome(t, "COMMIT")
					fault.release()
				}
				got = wait()
			}

			stored, audits := enrollmentTokenCounts(t, env, org.ID)
			if stored != tc.wantStore || audits != tc.wantStore {
				t.Fatalf("tokens/creation audits = %d/%d, want %d each", stored, audits, tc.wantStore)
			}
			logs := env.Logs.String()
			if strings.Contains(logs, auth.SecretEnrollmentToken.Prefix()) {
				t.Fatal("the logs contain an enrollment token")
			}
			if tc.rollback || tc.stayHeld {
				if connect.CodeOf(got.err) != connect.CodeInternal {
					t.Fatalf("CreateEnrollmentToken error = %v, want internal", got.err)
				}
				if got.resp != nil {
					t.Fatal("CreateEnrollmentToken returned a response with an error")
				}
				if tc.stayHeld && (!strings.Contains(logs, `"msg":"enrollment_token_create_commit_lookup_failed"`) || !strings.Contains(logs, `"outcome":"unresolved"`)) {
					t.Fatalf("unresolved settlement was not logged as lookup_failed:\n%s", logs)
				}
				return
			}
			if got.err != nil {
				t.Fatalf("CreateEnrollmentToken after lost COMMIT reply: %v", got.err)
			}
			token, secret := got.resp.Msg.GetToken(), got.resp.Msg.GetEnrollmentToken()
			var storedID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT enrollment_token_id::text FROM enrollment_tokens WHERE organization_id = $1 AND secret_sha256 = $2 AND token_prefix = $3",
				org.ID, auth.HashSecret(secret), token.GetTokenPrefix()).Scan(&storedID); err != nil || storedID != token.GetEnrollmentTokenId() {
				t.Fatalf("no stored token matches the response secret hash and prefix: id %q, error %v, want %q", storedID, err, token.GetEnrollmentTokenId())
			}
			if !auth.WellFormed(auth.SecretEnrollmentToken, secret) {
				t.Fatal("the response secret is malformed")
			}
			if !strings.Contains(logs, `"msg":"enrollment_token_create_commit_recovered"`) {
				t.Fatalf("recovery was not logged:\n%s", logs)
			}
			// The recovered token keeps the list, expiry and revocation rules.
			listed, err := c.Device.ListEnrollmentTokens(ctx, connect.NewRequest(&ownsandv1.ListEnrollmentTokensRequest{OrganizationId: org.ID}))
			if err != nil {
				t.Fatal(err)
			}
			if len(listed.Msg.GetTokens()) != 1 || strings.Contains(prototext.Format(listed.Msg), secret) {
				t.Fatal("the list response must hold the metadata of one token and no secret")
			}
			stateNow := listed.Msg.GetTokens()[0]
			if stateNow.GetState() != ownsandv1.EnrollmentTokenState_ENROLLMENT_TOKEN_STATE_PENDING ||
				!stateNow.GetExpireTime().AsTime().Equal(token.GetExpireTime().AsTime()) {
				t.Fatalf("listed token = %v, want a pending token with the expiry of the response", stateNow)
			}
			if _, err := c.Device.RevokeEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.RevokeEnrollmentTokenRequest{OrganizationId: org.ID, EnrollmentTokenId: storedID})); err != nil {
				t.Fatalf("RevokeEnrollmentToken: %v", err)
			}
		})
	}
}
