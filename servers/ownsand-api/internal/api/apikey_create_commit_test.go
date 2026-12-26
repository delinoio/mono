// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/prototext"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// apiKeyCreateCounts returns the number of API key rows and of
// API_KEY_CREATED audit events of the organization.
func apiKeyCreateCounts(t *testing.T, env *testenv.Env, orgID string) (keys, audits int) {
	t.Helper()
	if err := env.DB.Pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM api_keys WHERE organization_id = $1),
		(SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2)`,
		orgID, int16(ownsandv1.AuditAction_AUDIT_ACTION_API_KEY_CREATED)).Scan(&keys, &audits); err != nil {
		t.Fatal(err)
	}
	return keys, audits
}

type createAPIKeyResult struct {
	resp *connect.Response[ownsandv1.CreateApiKeyResponse]
	err  error
}

func TestCreateApiKeyCommitRecovery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		rollback bool
		// early drops the API connection first and holds COMMIT, so the
		// original transaction is still settling when recovery starts.
		early bool
		// stayHeld keeps COMMIT held until the RPC has returned, so the
		// recovery wait outlasts its budget.
		stayHeld  bool
		budget    time.Duration
		wantStore int
	}{
		{name: "lost commit reply returns the committed key and its secret", wantStore: 1},
		{name: "acknowledged rollback fails", rollback: true},
		{name: "delayed commit returns the committed key and its secret", early: true, wantStore: 1},
		{name: "delayed rollback fails", early: true, rollback: true},
		{name: "settlement beyond the budget is unresolved", early: true, stayHeld: true, budget: 400 * time.Millisecond, wantStore: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// The fixture creates its own API key with the organization, so the
			// fault stays off until then.
			var armed atomic.Bool
			fault := newCommitReplyFault(t, func(query string) bool {
				return armed.Load() && strings.HasPrefix(query, "INSERT INTO api_keys (")
			}, tc.early, tc.rollback)
			fault.deliverReply = tc.rollback && !tc.early
			budget := tc.budget
			if budget == 0 {
				budget = 8 * time.Second
			}
			env := testenv.New(t, createFailTiming(budget, 20*time.Millisecond), func(o *app.Options) { fault.install(t, o) })
			org := env.NewOrg("alice")
			ctx := t.Context()
			beforeKeys, beforeAudits := apiKeyCreateCounts(t, env, org.ID)
			armed.Store(true)

			done := make(chan createAPIKeyResult, 1)
			go func() {
				resp, err := org.OwnerClient.APIKey.CreateApiKey(ctx, connect.NewRequest(&ownsandv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "recovered"}))
				done <- createAPIKeyResult{resp, err}
			}()
			wait := func() createAPIKeyResult {
				select {
				case got := <-done:
					return got
				case <-time.After(10 * time.Second):
					t.Fatal("CreateApiKey did not return")
					return createAPIKeyResult{}
				}
			}
			outcome := "COMMIT"
			if tc.rollback {
				outcome = "ROLLBACK"
			}
			var got createAPIKeyResult
			switch {
			case tc.stayHeld:
				got = wait()
				fault.release()
				fault.wantOutcome(t, outcome)
			case tc.early:
				// Release the held COMMIT only after the recovery waits
				// for the lock of the original transaction.
				waitForCreateKeyLock(t, env)
				fault.release()
				fault.wantOutcome(t, outcome)
				got = wait()
			default:
				fault.wantOutcome(t, outcome)
				if !tc.rollback {
					fault.release()
				}
				got = wait()
			}

			stored, audits := apiKeyCreateCounts(t, env, org.ID)
			if stored-beforeKeys != tc.wantStore || audits-beforeAudits != tc.wantStore {
				t.Fatalf("new keys/creation audits = %d/%d, want %d each", stored-beforeKeys, audits-beforeAudits, tc.wantStore)
			}
			logs := env.Logs.String()
			if tc.rollback || tc.stayHeld {
				if connect.CodeOf(got.err) != connect.CodeInternal || got.resp != nil {
					t.Fatalf("CreateApiKey: response %t, error %v, want only internal", got.resp != nil, got.err)
				}
				if strings.Contains(got.err.Error(), "osk_") {
					t.Fatal("the error carries a secret")
				}
				if tc.stayHeld && !strings.Contains(logs, `"msg":"api_key_create_commit_lookup_failed"`) {
					t.Fatalf("unresolved settlement was not logged as lookup_failed:\n%s", logs)
				}
				if tc.rollback && !tc.early && strings.Contains(logs, "api_key_create_commit_") {
					t.Fatalf("a confirmed rollback started a lookup:\n%s", logs)
				}
				if tc.rollback && tc.early && !strings.Contains(logs, `"msg":"api_key_create_commit_not_found"`) {
					t.Fatalf("the settled rollback was not logged as not_found:\n%s", logs)
				}
				return
			}
			if got.err != nil {
				t.Fatalf("CreateApiKey after lost COMMIT reply: %v", got.err)
			}
			key, secret := got.resp.Msg.GetApiKey(), got.resp.Msg.GetApiKeySecret()
			if key.GetOrganizationId() != org.ID || key.GetName() != "recovered" || key.GetState() != ownsandv1.ApiKeyState_API_KEY_STATE_ACTIVE {
				t.Fatal("the response does not identify the committed active key")
			}
			var storedID string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT api_key_id::text FROM api_keys WHERE organization_id = $1 AND secret_sha256 = $2 AND key_prefix = $3",
				org.ID, auth.HashSecret(secret), key.GetKeyPrefix()).Scan(&storedID); err != nil || storedID != key.GetApiKeyId() {
				t.Fatalf("no stored key matches the response secret hash and prefix: id %q, error %v, want %q", storedID, err, key.GetApiKeyId())
			}
			if !strings.Contains(logs, `"msg":"api_key_create_commit_recovered"`) {
				t.Fatalf("recovery was not logged:\n%s", logs)
			}
			if strings.Contains(logs, secret) {
				t.Fatal("the logs contain the API key secret")
			}
			listed, err := org.OwnerClient.APIKey.ListApiKeys(ctx, connect.NewRequest(&ownsandv1.ListApiKeysRequest{OrganizationId: org.ID}))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(prototext.Format(listed.Msg), secret) {
				t.Fatal("the list response carries the secret")
			}
			revoked, err := org.OwnerClient.APIKey.RevokeApiKey(ctx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: key.GetApiKeyId()}))
			if err != nil || revoked.Msg.GetApiKey().GetState() != ownsandv1.ApiKeyState_API_KEY_STATE_REVOKED {
				t.Fatalf("RevokeApiKey of the recovered key: %v", err)
			}
		})
	}
}
