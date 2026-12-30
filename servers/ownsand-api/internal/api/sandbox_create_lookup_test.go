// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"bytes"
	"crypto/sha256"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestCreateIdempotencyCanonicalDigest(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env := testenv.New(t)
	org := env.NewOrg("alice")
	device, agent := setupAgent(t, env, org, nil)
	client := org.OwnerClient.Sandbox
	canonical := createReq(org.ID)
	canonical.IdempotencyKey = "01900000-0000-7000-8000-abcdefabcdef"
	canonical.Placement = &ownsandv1.Placement{DeviceId: proto.String(device.ID)}
	mixedCase := proto.CloneOf(canonical)
	mixedCase.IdempotencyKey = "01900000-0000-7000-8000-aBcDeFaBcDeF"

	digest := func(req *ownsandv1.CreateSandboxRequest) []byte {
		t.Helper()
		data, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		return sum[:]
	}
	created, err := client.CreateSandbox(ctx, connect.NewRequest(mixedCase))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	checkReplay := func(req *ownsandv1.CreateSandboxRequest) {
		t.Helper()
		replayed, err := client.CreateSandbox(ctx, connect.NewRequest(req))
		if err != nil || replayed.Msg.GetSandbox().GetSandboxId() != sandboxID {
			t.Fatalf("create replay = %v, %v, want sandbox %s", replayed, err, sandboxID)
		}
		found, err := client.GetSandboxByCreateRequest(ctx, connect.NewRequest(&ownsandv1.GetSandboxByCreateRequestRequest{CreateRequest: req}))
		if err != nil || found.Msg.GetSandbox().GetSandboxId() != sandboxID {
			t.Fatalf("lookup = %v, %v, want sandbox %s", found, err, sandboxID)
		}
	}
	var stored []byte
	if err := env.DB.Pool.QueryRow(ctx, "SELECT request_sha256 FROM sandbox_create_keys WHERE organization_id = $1 AND idempotency_key = $2", org.ID, canonical.GetIdempotencyKey()).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, digest(canonical)) {
		t.Fatal("new reservation did not store the canonical digest")
	}
	checkReplay(canonical)
	checkReplay(mixedCase)

	// A noncanonical digest must never match, even for its original spelling.
	tag, err := env.DB.Pool.Exec(ctx, "UPDATE sandbox_create_keys SET request_sha256 = $3 WHERE organization_id = $1 AND idempotency_key = $2",
		org.ID, canonical.GetIdempotencyKey(), digest(mixedCase))
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("seed noncanonical digest: %v, %v", tag, err)
	}

	changed := proto.CloneOf(mixedCase)
	changed.Resources.VcpuCount = 1
	for _, req := range []*ownsandv1.CreateSandboxRequest{changed, canonical, mixedCase} {
		if _, err := client.CreateSandbox(ctx, connect.NewRequest(req)); testenv.Code(err) != connect.CodeAlreadyExists {
			t.Fatalf("conflicting create = %v, want already_exists", err)
		}
		if _, err := client.GetSandboxByCreateRequest(ctx, connect.NewRequest(&ownsandv1.GetSandboxByCreateRequestRequest{CreateRequest: req})); testenv.Code(err) != connect.CodeAlreadyExists {
			t.Fatalf("conflicting lookup = %v, want already_exists", err)
		}
	}
	var sandboxes, keys int
	if err := env.DB.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM sandboxes WHERE organization_id = $1),
		(SELECT count(*) FROM sandbox_create_keys WHERE organization_id = $1)`, org.ID).Scan(&sandboxes, &keys); err != nil {
		t.Fatal(err)
	}
	if sandboxes != 1 || keys != 1 {
		t.Fatalf("after replay: %d sandboxes and %d keys, want one each", sandboxes, keys)
	}
	agent.Heartbeat(2)
	agent.WaitFor("heartbeat ack", func(e *ownsandv1.AgentEnvelope) bool { return e.GetHeartbeatAck().GetSequence() == 2 })
	var commands int
	for _, envelope := range agent.Received() {
		if envelope.GetCommand().GetCreateSandbox() != nil {
			commands++
		}
	}
	if commands != 1 {
		t.Fatalf("agent received %d create commands, want one", commands)
	}
}

func TestGetSandboxByCreateRequestWhileBillingBlocked(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env, accounts := billingEnv(t)
	// The lookup below spells the organization ID and the idempotency key in
	// uppercase, so both need a hex letter.
	org := retryCaseID(t, func(int) *testenv.Org {
		return linkedOrg(t, env, accounts, "alice", billingAccountA)
	}, func(o *testenv.Org) string { return o.ID })
	other := env.NewUnlinkedOrg("bob")
	setupAgent(t, env, org, nil)
	client := env.Clients(org.APIKey).Sandbox
	req := createReq(org.ID)
	req.IdempotencyKey = caseSandboxKey
	created, err := client.CreateSandbox(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	accounts.SetAccountStatus(billingAccountA, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, env.Clock.Now())
	pollBilling(t, env)
	for _, attempt := range []*ownsandv1.CreateSandboxRequest{req, createReq(org.ID)} {
		_, err := client.CreateSandbox(ctx, connect.NewRequest(attempt))
		if reason := billingReasonOf(t, "CreateSandbox", err); reason != ownsandv1.BillingReason_BILLING_REASON_BLOCKED {
			t.Fatalf("create error = %v, want billing rejection", err)
		}
	}

	lookup := func(c *testenv.Clients, r *ownsandv1.CreateSandboxRequest) (*connect.Response[ownsandv1.GetSandboxByCreateRequestResponse], error) {
		return c.Sandbox.GetSandboxByCreateRequest(ctx, connect.NewRequest(&ownsandv1.GetSandboxByCreateRequestRequest{CreateRequest: r}))
	}
	keyClient := env.Clients(org.APIKey)
	canonical := proto.CloneOf(req)
	canonical.OrganizationId = mustUpper(t, req.GetOrganizationId())
	canonical.IdempotencyKey = mustUpper(t, req.GetIdempotencyKey())
	found, err := lookup(keyClient, canonical)
	if err != nil || found.Msg.GetSandbox().GetSandboxId() != sandboxID {
		t.Fatalf("lookup = %v, %v, want sandbox %s", found, err, sandboxID)
	}

	sdk, err := ownsand.New(ownsand.Options{
		BaseURL: env.Server.URL, HTTPClient: env.Server.Client(), OrganizationID: org.ID, APIKey: org.APIKey,
		LookupEnv: func(string) (string, bool) { return "", false },
	})
	if err != nil {
		t.Fatal(err)
	}
	withoutOrg := proto.CloneOf(req)
	withoutOrg.OrganizationId = ""
	recovered, err := sdk.Sandboxes().GetByCreateRequest(ctx, withoutOrg)
	if err != nil || recovered.GetSandbox().GetSandboxId() != sandboxID || withoutOrg.GetOrganizationId() != "" {
		t.Fatalf("lookup with SDK default organization = %v, %v, want sandbox %s without mutating request", recovered, err, sandboxID)
	}

	mismatch := proto.CloneOf(req)
	mismatch.Labels = map[string]string{"purpose": "different request"}
	for _, tc := range []struct {
		name string
		c    *testenv.Clients
		req  *ownsandv1.CreateSandboxRequest
		code connect.Code
	}{
		{"missing", keyClient, createReq(org.ID), connect.CodeNotFound},
		{"different request", keyClient, mismatch, connect.CodeAlreadyExists},
		{"different organization key", env.Clients(other.APIKey), req, connect.CodeNotFound},
		{"different organization user", other.OwnerClient, req, connect.CodeNotFound},
	} {
		result, err := lookup(tc.c, tc.req)
		if result != nil || testenv.Code(err) != tc.code {
			t.Fatalf("%s lookup = %v, %v, want %s", tc.name, result, err, tc.code)
		}
	}

	deleted, err := client.DeleteSandbox(ctx, connect.NewRequest(&ownsandv1.DeleteSandboxRequest{OrganizationId: org.ID, SandboxId: sandboxID}))
	if err != nil || deleted.Msg.GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("delete original sandbox = %v, %v", deleted, err)
	}
	found, err = lookup(keyClient, req)
	if err != nil || found.Msg.GetSandbox().GetState() != ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		t.Fatalf("lookup ended sandbox = %v, %v", found, err)
	}
	var count int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM sandboxes WHERE organization_id = $1", org.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("sandbox count = %d, %v, want one", count, err)
	}

	env.Clock.Advance(24 * time.Hour)
	if result, err := lookup(keyClient, req); result != nil || testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("expired lookup = %v, %v, want not_found", result, err)
	}
}
