// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

func TestGetSandboxByCreateRequestWhileBillingBlocked(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	env, accounts := billingEnv(t)
	org := linkedOrg(t, env, accounts, "alice", billingAccountA)
	other := env.NewUnlinkedOrg("bob")
	setupAgent(t, env, org, nil)
	client := env.Clients(org.APIKey).Sandbox
	req := createReq(org.ID)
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
	canonical.OrganizationId = strings.ToUpper(req.GetOrganizationId())
	canonical.IdempotencyKey = strings.ToUpper(req.GetIdempotencyKey())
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
