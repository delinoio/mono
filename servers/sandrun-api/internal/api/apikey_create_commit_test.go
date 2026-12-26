// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"crypto/sha256"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// apiKeyCreatedAction is the audit action that CreateApiKey writes.
const apiKeyCreatedAction = int16(sandrunv1.AuditAction_AUDIT_ACTION_API_KEY_CREATED)

// installAPIKeyCreateTrigger adds a trigger on the API_KEY_CREATED audit event
// that announces the transaction to the commit fault by its marker.
func installAPIKeyCreateTrigger(t *testing.T, env *testenv.Env, marker string) {
	t.Helper()
	for _, stmt := range []string{
		`CREATE FUNCTION announce_api_key_create() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE NOTICE '` + marker + `'; RETURN NEW; END $$`,
		`CREATE TRIGGER announce_api_key_create AFTER INSERT ON audit_events FOR EACH ROW WHEN (NEW.action = ` + strconv.Itoa(int(apiKeyCreatedAction)) + `) EXECUTE FUNCTION announce_api_key_create()`,
	} {
		if _, err := env.DB.Pool.Exec(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// apiKeyCreateState returns the number of stored keys and of API_KEY_CREATED
// audit events of the organization.
func apiKeyCreateState(t *testing.T, env *testenv.Env, orgID string) (keys, events int) {
	t.Helper()
	if err := env.DB.Pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM api_keys WHERE organization_id = $1),
		(SELECT count(*) FROM audit_events WHERE organization_id = $1 AND action = $2)`,
		orgID, apiKeyCreatedAction).Scan(&keys, &events); err != nil {
		t.Fatal(err)
	}
	return keys, events
}

// TestCreateApiKeyUncertainCommit loses or prevents the COMMIT of CreateApiKey.
// A key whose creation committed must reach the caller with its original
// secret, because the secret exists nowhere else; a key that PostgreSQL
// aborted must leave no key and no audit event.
func TestCreateApiKeyUncertainCommit(t *testing.T) {
	t.Parallel()
	const marker = "create-api-key-commit-fault"
	for _, tc := range []struct {
		name     string
		mode     dbfixture.CommitFaultMode
		wantKeys int
	}{
		{name: "lost commit reply returns the committed key and its secret", mode: dbfixture.CommitFaultLoseReply, wantKeys: 1},
		{name: "connection lost before commit is retryable", mode: dbfixture.CommitFaultDropBeforeCommit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fault := dbfixture.NewCommitFault(marker)
			env := testenv.New(t, testenv.WithCommitFault(t, fault), withFakeDevSessions())
			ctx := t.Context()
			org := env.NewOrg("alice")
			member := env.User(org.Member)
			installAPIKeyCreateTrigger(t, env, marker)
			fault.Arm(tc.mode)
			resp, err := member.APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "claude"}))
			if fault.Fired() != 1 {
				t.Fatalf("faults fired = %d, want 1", fault.Fired())
			}
			keys, events := apiKeyCreateState(t, env, org.ID)
			if keys != tc.wantKeys || events != tc.wantKeys {
				t.Fatalf("stored keys = %d, creation audit events = %d, want %d each", keys, events, tc.wantKeys)
			}
			if tc.wantKeys == 0 {
				wantCode(t, "create API key without commit", err, connect.CodeUnavailable)
				if resp != nil {
					t.Fatalf("response without commit = %v, want none", resp)
				}
				// The retry creates exactly one key.
				retry, err := member.APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "claude"}))
				if err != nil {
					t.Fatalf("retry: %v", err)
				}
				if keys, events := apiKeyCreateState(t, env, org.ID); keys != 1 || events != 1 {
					t.Fatalf("after retry: keys = %d, creation audit events = %d, want 1 each", keys, events)
				}
				if !strings.HasPrefix(retry.Msg.GetSecret(), "sandrun_") {
					t.Fatalf("retry secret = %q, want a sandrun_ secret", retry.Msg.GetSecret())
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateApiKey after lost COMMIT reply: %v", err)
			}
			secret, key := resp.Msg.GetSecret(), resp.Msg.GetApiKey()
			if !strings.HasPrefix(secret, "sandrun_") || len(secret) != len("sandrun_")+43 || key.GetDisplayPrefix() != secret[:len("sandrun_")+4] ||
				key.GetName() != "claude" || key.GetOrganizationId() != org.ID || key.GetState() != sandrunv1.ApiKeyState_API_KEY_STATE_ACTIVE {
				t.Fatalf("response key %v with a secret of %d bytes", key, len(secret))
			}
			// The response describes the stored key: its ID, hash and creation
			// time match, so the returned secret is the original one.
			var storedID string
			var storedDigest []byte
			var storedCreate time.Time
			if err := env.DB.Pool.QueryRow(ctx, "SELECT api_key_id::text, secret_sha256, create_time FROM api_keys WHERE organization_id = $1", org.ID).Scan(&storedID, &storedDigest, &storedCreate); err != nil {
				t.Fatal(err)
			}
			wantDigest := sha256.Sum256([]byte(secret))
			if storedID != key.GetApiKeyId() || !bytes.Equal(storedDigest, wantDigest[:]) || !storedCreate.Equal(key.GetCreatedAt().AsTime()) {
				t.Fatalf("stored key %q created %v does not match the response key %q created %v or its secret", storedID, storedCreate, key.GetApiKeyId(), key.GetCreatedAt().AsTime())
			}
			// The returned secret authenticates as the key.
			if err := listProfiles(env.Bearer(secret), org.ID); err != nil {
				t.Fatalf("dev session RPC with the returned secret: %v", err)
			}
			// The list shows the key and no secret, and neither the audit
			// event nor the logs contain the secret.
			list, err := member.APIKey.ListApiKeys(ctx, connect.NewRequest(&sandrunv1.ListApiKeysRequest{OrganizationId: org.ID}))
			if err != nil {
				t.Fatal(err)
			}
			if got := list.Msg.GetApiKeys(); len(got) != 1 || got[0].GetApiKeyId() != storedID {
				t.Fatalf("listed keys = %v, want only %q", got, storedID)
			}
			if strings.Contains(list.Msg.String(), secret) {
				t.Fatal("ListApiKeys response contains the secret")
			}
			var auditText string
			if err := env.DB.Pool.QueryRow(ctx, "SELECT coalesce(string_agg(a::text, ' '), '') FROM audit_events a WHERE organization_id = $1", org.ID).Scan(&auditText); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(auditText, secret) {
				t.Fatal("audit events contain the secret")
			}
			logs := env.Logs.String()
			if strings.Contains(logs, secret) {
				t.Fatal("logs contain the secret")
			}
			if !strings.Contains(logs, "api_key_create_commit_recovered") {
				t.Fatal("logs do not record the recovered commit")
			}
		})
	}
}

// TestCreateApiKeyUnsettledCommitReturnsNoSecret keeps the COMMIT in progress
// after the client lost the connection, so PostgreSQL reports no final status
// within the settlement timeout. The create must fail without a secret and
// without a retry hint, because the transaction still commits later and a retry
// would create a second active key.
func TestCreateApiKeyUnsettledCommitReturnsNoSecret(t *testing.T) {
	t.Parallel()
	const marker = "create-api-key-unsettled-commit"
	const lockKey = 4403
	fault := dbfixture.NewCommitFault(marker)
	env := testenv.New(t, testenv.WithCommitFault(t, fault), withFakeDevSessions())
	ctx := t.Context()
	org := env.NewOrg("alice")
	member := env.User(org.Member)
	installAPIKeyCreateTrigger(t, env, marker)
	// A deferred trigger holds the COMMIT until the test releases the advisory
	// lock that it holds on its own connection.
	for _, stmt := range []string{
		`CREATE FUNCTION wait_for_api_key_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_lock(4403); PERFORM pg_advisory_unlock(4403); RETURN NULL; END $$`,
		`CREATE CONSTRAINT TRIGGER wait_for_api_key_commit AFTER INSERT ON api_keys DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION wait_for_api_key_commit()`,
	} {
		if _, err := env.DB.Pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	holder, err := env.DB.Pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		t.Fatal(err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		if _, err := holder.Exec(t.Context(), "SELECT pg_advisory_unlock($1)", lockKey); err != nil {
			t.Errorf("release the COMMIT hold: %v", err)
		}
	}
	defer release()

	fault.Arm(dbfixture.CommitFaultDropAfterSend)
	resp, err := member.APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "claude"}))
	if fault.Fired() != 1 {
		t.Fatalf("faults fired = %d, want 1", fault.Fired())
	}
	wantCode(t, "create API key with an unsettled commit", err, connect.CodeInternal)
	if resp != nil {
		t.Fatalf("response with an unsettled commit = %v, want none", resp)
	}
	if keys, events := apiKeyCreateState(t, env, org.ID); keys != 0 || events != 0 {
		t.Fatalf("while the COMMIT is held: keys = %d, creation audit events = %d, want 0 each", keys, events)
	}

	// The held COMMIT completes: exactly one key and one audit event exist,
	// which a client retry would have duplicated. The server never confirmed a
	// secret, so no log line carries one.
	release()
	deadline := time.Now().Add(10 * time.Second)
	for {
		keys, events := apiKeyCreateState(t, env, org.ID)
		if keys == 1 && events == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the held COMMIT did not complete: keys = %d, creation audit events = %d", keys, events)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if logs := env.Logs.String(); strings.Contains(logs, "sandrun_") {
		t.Fatal("logs contain a sandrun_ secret")
	}
}

// TestCreateApiKeyCreatesDistinctKeys checks that two successful creations of
// the same name give distinct keys, secrets and one audit event each.
func TestCreateApiKeyCreatesDistinctKeys(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, withFakeDevSessions())
	ctx := t.Context()
	org := env.NewOrg("alice")
	member := env.User(org.Member)
	var ids, secrets []string
	for range 2 {
		resp, err := member.APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "claude"}))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, resp.Msg.GetApiKey().GetApiKeyId())
		secrets = append(secrets, resp.Msg.GetSecret())
	}
	if ids[0] == ids[1] || secrets[0] == secrets[1] {
		t.Fatalf("keys %v and secrets %v are not distinct", ids, secrets)
	}
	if keys, events := apiKeyCreateState(t, env, org.ID); keys != 2 || events != 2 {
		t.Fatalf("keys = %d, creation audit events = %d, want 2 each", keys, events)
	}
}
