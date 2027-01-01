// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/accounts-api/internal/testenv"
)

func productAccessLogRecords(t *testing.T, logs, message string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.SplitSeq(logs, "\n") {
		if !strings.Contains(line, `"msg":"`+message+`"`) {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("parse %s record %q: %v", message, line, err)
		}
		records = append(records, record)
	}
	return records
}

func TestProductAccessDenialLogged(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	owner := env.Organizations("alice")
	created, err := owner.CreateOrganization(ctx, connect.NewRequest(&v1.CreateOrganizationRequest{Slug: "acme", Name: "Acme"}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.Organization.OrganizationId
	membership := created.Msg.Organization.Membership.MembershipId

	_, err = env.ProductAccess("unmapped-product").CheckProductAccess(ctx, connect.NewRequest(&v1.CheckProductAccessRequest{
		OrganizationId: id, Product: v1.Product_PRODUCT_OWNSAND, UserId: "alice",
	}))
	assertCode(t, err, connect.CodePermissionDenied)

	run := env.ProductAccess("sandrun-test")
	_, err = run.CheckProductAccess(ctx, connect.NewRequest(&v1.CheckProductAccessRequest{
		OrganizationId: id, Product: v1.Product_PRODUCT_OWNSAND, UserId: "alice",
	}))
	assertCode(t, err, connect.CodePermissionDenied)

	_, err = run.CheckProductAccess(ctx, connect.NewRequest(&v1.CheckProductAccessRequest{
		OrganizationId: id, Product: v1.Product_PRODUCT_SANDRUN, UserId: "alice", DelegatingClientId: testenv.UsageClientID,
	}))
	assertCode(t, err, connect.CodePermissionDenied)

	ownsand := env.ProductAccess(testenv.UsageClientID)
	_, err = ownsand.CheckProductAccess(ctx, connect.NewRequest(&v1.CheckProductAccessRequest{
		OrganizationId: id, Product: v1.Product_PRODUCT_OWNSAND, DelegatingClientId: "sandcrew-test",
	}))
	assertCode(t, err, connect.CodePermissionDenied)

	allowed, err := ownsand.CheckProductAccess(ctx, connect.NewRequest(&v1.CheckProductAccessRequest{
		OrganizationId: id, Product: v1.Product_PRODUCT_OWNSAND, UserId: "alice",
	}))
	if err != nil || allowed.Msg.MembershipId != membership || allowed.Msg.Role != v1.ProductRole_PRODUCT_ROLE_ADMIN {
		t.Fatalf("allowed access: %v %v", allowed, err)
	}

	records := productAccessLogRecords(t, env.Logs.String(), "product_access_denied")
	want := []struct{ clientID, product string }{
		{"unmapped-product", "PRODUCT_OWNSAND"},
		{"sandrun-test", "PRODUCT_OWNSAND"},
		{"sandrun-test", "PRODUCT_SANDRUN"},
		{testenv.UsageClientID, "PRODUCT_OWNSAND"},
	}
	if len(records) != len(want) {
		t.Fatalf("got %d product_access_denied records, want %d: %v", len(records), len(want), records)
	}
	for i, expected := range want {
		record := records[i]
		if record["level"] != "WARN" || record["client_id"] != expected.clientID || record["product"] != expected.product {
			t.Errorf("denial %d = %v, want WARN client_id=%s product=%s", i, record, expected.clientID, expected.product)
		}
		if len(record) != 5 {
			t.Errorf("denial %d has fields %v, want only time, level, msg, client_id and product", i, record)
		}
	}
}

func TestProductActivationRecordedOnce(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := t.Context()
	owner := env.Organizations("alice")
	created, err := owner.CreateOrganization(ctx, connect.NewRequest(&v1.CreateOrganizationRequest{Slug: "acme", Name: "Acme"}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.Organization.OrganizationId
	membership := created.Msg.Organization.Membership.MembershipId
	service := env.ProductAccess("sandrun-test")
	activation := connect.NewRequest(&v1.RecordProductActivationRequest{
		OrganizationId: id, MembershipId: membership, Product: v1.Product_PRODUCT_SANDRUN,
	})
	first, err := service.RecordProductActivation(ctx, activation)
	if err != nil {
		t.Fatal(err)
	}
	env.Clock.Advance(time.Hour)
	retry, err := service.RecordProductActivation(ctx, activation)
	if err != nil || !retry.Msg.Activation.ActivateTime.AsTime().Equal(first.Msg.Activation.ActivateTime.AsTime()) {
		t.Fatalf("activation retry: %v %v", retry, err)
	}

	records := productAccessLogRecords(t, env.Logs.String(), "product_activation_recorded")
	if len(records) != 1 {
		t.Fatalf("got %d product_activation_recorded records, want 1: %v", len(records), records)
	}
	record := records[0]
	if record["level"] != "INFO" || record["client_id"] != "sandrun-test" || record["product"] != "PRODUCT_SANDRUN" ||
		record["organization_id"] != id || record["membership_id"] != membership {
		t.Errorf("activation record = %v, want INFO client_id=sandrun-test product=PRODUCT_SANDRUN organization_id=%s membership_id=%s", record, id, membership)
	}
	if len(record) != 7 {
		t.Errorf("activation record has fields %v, want only time, level, msg, client_id, product, organization_id and membership_id", record)
	}
}
