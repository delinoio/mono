// SPDX-License-Identifier: FSL-1.1-ALv2

package accountstest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
)

func TestReportUsageRejectsMalformedReports(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.March, 31, 23, 30, 0, 0, time.UTC)
	f := New(t, func() time.Time { return now })
	client := f.Client()
	valid := &accountsv1.UsageReport{
		Service: accountsv1.ServiceId_SERVICE_ID_OWNSAND, OrganizationId: "org-1",
		Meter: accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC, WindowStart: timestamppb.New(now.Add(-time.Hour)),
	}
	for name, change := range map[string]func(*accountsv1.UsageReport){
		"missing service": func(r *accountsv1.UsageReport) { r.Service = accountsv1.ServiceId_SERVICE_ID_UNSPECIFIED },
		"unknown service": func(r *accountsv1.UsageReport) { r.Service = 99 },
		"missing meter":   func(r *accountsv1.UsageReport) { r.Meter = accountsv1.Meter_METER_UNSPECIFIED },
		"unknown meter":   func(r *accountsv1.UsageReport) { r.Meter = 99 },
		"empty org":       func(r *accountsv1.UsageReport) { r.OrganizationId = "" },
		"long org":        func(r *accountsv1.UsageReport) { r.OrganizationId = strings.Repeat("a", 129) },
		"non-ASCII org":   func(r *accountsv1.UsageReport) { r.OrganizationId = "org-é" },
		"ASCII DEL":       func(r *accountsv1.UsageReport) { r.OrganizationId = "org\x7f" },
		"ASCII control":   func(r *accountsv1.UsageReport) { r.OrganizationId = "org\n" },
		"missing window":  func(r *accountsv1.UsageReport) { r.WindowStart = nil },
		"invalid timestamp": func(r *accountsv1.UsageReport) {
			r.WindowStart = timestamppb.New(time.Date(0, time.December, 31, 0, 0, 0, 0, time.UTC))
		},
		"unaligned seconds": func(r *accountsv1.UsageReport) { r.WindowStart.Seconds++ },
		"unaligned nanos":   func(r *accountsv1.UsageReport) { r.WindowStart.Nanos++ },
		"future window":     func(r *accountsv1.UsageReport) { r.WindowStart = timestamppb.New(now) },
	} {
		t.Run(name, func(t *testing.T) {
			bad := proto.CloneOf(valid)
			change(bad)
			_, err := client.ReportUsage(t.Context(), connect.NewRequest(&accountsv1.ReportUsageRequest{
				Reports: []*accountsv1.UsageReport{valid, bad, {}},
			}))
			if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "reports[1]") {
				t.Fatalf("ReportUsage error = %v, want InvalidArgument naming reports[1]", err)
			}
		})
	}
}

// TestBillingRPCsRequireTheOwnsandService checks that the four RPCs that
// accounts-api scopes by service reject a missing, unknown or other service
// with the same error as accounts-api, and that a rejected call leaves the
// link state unchanged.
func TestBillingRPCsRequireTheOwnsandService(t *testing.T) {
	t.Parallel()
	const (
		user    = "fixture-user"
		account = "019b76da-a800-7000-8000-000000000001"
		org     = "synthetic-organization"
		newOrg  = "synthetic-new-organization"
	)
	const owner = accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER
	const ownsand = accountsv1.ServiceId_SERVICE_ID_OWNSAND

	newLinkedFixture := func(t *testing.T) *Server {
		t.Helper()
		f := New(t, nil)
		f.AddAccount(account, "Account", map[string]accountsv1.BillingAccountRole{user: owner})
		if _, err := f.Client().LinkOrganization(t.Context(), connect.NewRequest(&accountsv1.LinkOrganizationRequest{
			Service: ownsand, BillingAccountId: account, OrganizationId: org, OrganizationName: "Org", UserId: user,
		})); err != nil {
			t.Fatal(err)
		}
		return f
	}
	wantRejected := func(t *testing.T, rpc string, err error) {
		t.Helper()
		var connectErr *connect.Error
		if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeInvalidArgument ||
			connectErr.Message() != "service must be a known service" {
			t.Errorf("%s returned %v; want InvalidArgument with service must be a known service", rpc, err)
		}
	}

	for _, tc := range []struct {
		name    string
		service accountsv1.ServiceId
	}{
		{name: "omitted", service: accountsv1.ServiceId_SERVICE_ID_UNSPECIFIED},
		{name: "unknown", service: accountsv1.ServiceId(9999)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newLinkedFixture(t)
			client := f.Client()
			ctx := t.Context()
			wantStatus := f.Status(org)

			_, err := client.ListBillingStatusChanges(ctx, connect.NewRequest(&accountsv1.ListBillingStatusChangesRequest{Service: tc.service}))
			wantRejected(t, "ListBillingStatusChanges", err)

			_, err = client.GetOrganizationBilling(ctx, connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{Service: tc.service, OrganizationId: org}))
			wantRejected(t, "GetOrganizationBilling", err)

			// A rejected link must neither create a link nor rename a link.
			_, err = client.LinkOrganization(ctx, connect.NewRequest(&accountsv1.LinkOrganizationRequest{
				Service: tc.service, BillingAccountId: account, OrganizationId: newOrg, OrganizationName: "New", UserId: user,
			}))
			wantRejected(t, "LinkOrganization of a new organization", err)
			if _, _, linked := f.Link(newOrg); linked {
				t.Error("a rejected LinkOrganization linked the new organization")
			}
			_, err = client.LinkOrganization(ctx, connect.NewRequest(&accountsv1.LinkOrganizationRequest{
				Service: tc.service, BillingAccountId: account, OrganizationId: org, OrganizationName: "Renamed", UserId: user,
			}))
			wantRejected(t, "LinkOrganization of a linked organization", err)

			// A rejected unlink must keep the link.
			_, err = client.UnlinkOrganization(ctx, connect.NewRequest(&accountsv1.UnlinkOrganizationRequest{Service: tc.service, OrganizationId: org}))
			wantRejected(t, "UnlinkOrganization", err)

			if gotAccount, gotName, linked := f.Link(org); !linked || gotAccount != account || gotName != "Org" {
				t.Errorf("link after rejected calls = %q, %q, %t; want %q, %q, true", gotAccount, gotName, linked, account, "Org")
			}
			if got := f.Status(org); !proto.Equal(got, wantStatus) {
				t.Errorf("status after rejected calls = %v, want %v", got, wantStatus)
			}
		})
	}

	t.Run("ownsand", func(t *testing.T) {
		t.Parallel()
		f := newLinkedFixture(t)
		client := f.Client()
		ctx := t.Context()

		if _, err := client.ListBillingStatusChanges(ctx, connect.NewRequest(&accountsv1.ListBillingStatusChangesRequest{Service: ownsand})); err != nil {
			t.Errorf("ListBillingStatusChanges returned %v, want success", err)
		}
		if _, err := client.GetOrganizationBilling(ctx, connect.NewRequest(&accountsv1.GetOrganizationBillingRequest{Service: ownsand, OrganizationId: org})); err != nil {
			t.Errorf("GetOrganizationBilling returned %v, want success", err)
		}
		if _, err := client.LinkOrganization(ctx, connect.NewRequest(&accountsv1.LinkOrganizationRequest{
			Service: ownsand, BillingAccountId: account, OrganizationId: newOrg, OrganizationName: "New", UserId: user,
		})); err != nil {
			t.Errorf("LinkOrganization returned %v, want success", err)
		}
		if _, _, linked := f.Link(newOrg); !linked {
			t.Error("LinkOrganization did not link the new organization")
		}
		if _, err := client.UnlinkOrganization(ctx, connect.NewRequest(&accountsv1.UnlinkOrganizationRequest{Service: ownsand, OrganizationId: org})); err != nil {
			t.Errorf("UnlinkOrganization returned %v, want success", err)
		}
		if _, _, linked := f.Link(org); linked {
			t.Error("UnlinkOrganization kept the link")
		}
	})
}

func TestManageablePageTokenRequiresCreationTime(t *testing.T) {
	t.Parallel()
	token := manageablePageToken{RPC: MethodListManageableBillingAccounts, Scope: "owner", After: "account"}
	if _, err := decodeManageablePageToken(token.Scope, encodeManageablePageToken(token)); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("ID-only token = %v, want invalid_argument", err)
	}
	epoch := int64(0)
	token.AfterTime = &epoch
	got, err := decodeManageablePageToken(token.Scope, encodeManageablePageToken(token))
	if err != nil || got.AfterTime == nil || *got.AfterTime != epoch || got.After != token.After {
		t.Fatalf("epoch token = %+v, %v", got, err)
	}
}
