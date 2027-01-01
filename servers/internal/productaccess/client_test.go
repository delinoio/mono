// SPDX-License-Identifier: FSL-1.1-ALv2

package productaccess

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	rpc "github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
)

const testMember = "01943da3-1122-7123-8abc-000000000001"

type directory struct {
	rpc.UnimplementedProductAccessServiceHandler
}

func (directory) ListProductOrganizations(_ context.Context, req *connect.Request[v1.ListProductOrganizationsRequest]) (*connect.Response[v1.ListProductOrganizationsResponse], error) {
	if req.Header().Get("Authorization") != "Bearer test-token" || req.Msg.UserId != "user" || req.Msg.Product != v1.Product_PRODUCT_SANDFLOW || req.Msg.PageToken != "page" || req.Msg.PageSize != 12 {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("unexpected list request"))
	}
	return connect.NewResponse(&v1.ListProductOrganizationsResponse{Organizations: []*v1.ProductOrganization{{OrganizationId: "01943da3-1122-7123-8abc-000000000002", Name: "Studio", MembershipId: testMember, CreateTime: timestamppb.Now(), Role: v1.ProductRole_PRODUCT_ROLE_ADMIN, Owner: true}}, NextPageToken: "next"}), nil
}

func (directory) CheckProductAccess(_ context.Context, req *connect.Request[v1.CheckProductAccessRequest]) (*connect.Response[v1.CheckProductAccessResponse], error) {
	if req.Header().Get("Authorization") == "Bearer test-token" && req.Msg.Product == v1.Product_PRODUCT_OWNSAND && req.Msg.UserId == "" && req.Msg.DelegatingClientId == "run" {
		return connect.NewResponse(&v1.CheckProductAccessResponse{CreateTime: timestamppb.Now()}), nil
	}
	if req.Msg.OrganizationId == "broken" {
		return nil, connect.NewError(connect.CodeInternal, errors.New("internal detail"))
	}
	// accounts-api answers these machine authorization and mapping failures
	// with permission_denied.
	if req.Msg.UserId == "" && req.Msg.DelegatingClientId == "unassigned" {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("unsupported service delegation"))
	}
	if req.Header().Get("Authorization") != "Bearer test-token" || req.Msg.Product != v1.Product_PRODUCT_SANDFLOW || req.Msg.OrganizationId != "team" || req.Msg.UserId != "user" {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no grant"))
	}
	return connect.NewResponse(&v1.CheckProductAccessResponse{MembershipId: testMember, Role: v1.ProductRole_PRODUCT_ROLE_MEMBER}), nil
}

func (directory) RecordProductActivation(_ context.Context, req *connect.Request[v1.RecordProductActivationRequest]) (*connect.Response[v1.RecordProductActivationResponse], error) {
	if req.Header().Get("Authorization") != "Bearer test-token" || req.Msg.MembershipId != testMember || req.Msg.OrganizationId != "team" || req.Msg.Product != v1.Product_PRODUCT_SANDFLOW {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("no grant"))
	}
	return connect.NewResponse(&v1.RecordProductActivationResponse{Activation: &v1.ProductActivation{Product: req.Msg.Product, ActivateTime: timestamppb.Now()}}), nil
}

func (directory) GetMembershipState(_ context.Context, req *connect.Request[v1.GetMembershipStateRequest]) (*connect.Response[v1.GetMembershipStateResponse], error) {
	if req.Header().Get("Authorization") != "Bearer test-token" || req.Msg.Product != v1.Product_PRODUCT_SANDFLOW || req.Msg.OrganizationId != "team" {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("unknown organization"))
	}
	out := new(v1.GetMembershipStateResponse)
	switch req.Msg.UserId {
	case "user":
		out.State, out.MembershipId = v1.MembershipState_MEMBERSHIP_STATE_CURRENT, testMember
	case "former":
		out.State = v1.MembershipState_MEMBERSHIP_STATE_ABSENT
	case "deleted":
		out.State = v1.MembershipState_MEMBERSHIP_STATE_ORGANIZATION_DELETED
	}
	return connect.NewResponse(out), nil
}

func TestMachineAccess(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.Handle(rpc.NewProductAccessServiceHandler(directory{}))
	mux.HandleFunc("/token", func(writer http.ResponseWriter, request *http.Request) {
		if request.FormValue("resource") != Audience || request.FormValue("scope") != "accounts:product-access" {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(writer, `{"access_token":"test-token","expires_in":3600,"token_type":"Bearer"}`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	client := New(server.URL, server.URL+"/token", "client", "secret", v1.Product_PRODUCT_SANDFLOW)
	own := New(server.URL, server.URL+"/token", "client", "secret", v1.Product_PRODUCT_OWNSAND)
	if err := own.CheckService(t.Context(), "team", "run"); err != nil {
		t.Fatal(err)
	}
	if err := own.CheckService(t.Context(), "team", "other"); !errors.Is(err, ErrDenied) {
		t.Fatalf("missing organization: %v", err)
	}
	if err := own.CheckService(t.Context(), "team", "unassigned"); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrDenied) {
		t.Fatalf("machine authorization failure: %v", err)
	}
	if _, err := own.CheckDelegated(t.Context(), "", "team", "run"); err == nil {
		t.Fatal("service check returned user grant")
	}
	for user, want := range map[string]Membership{"user": {ID: testMember}, "former": {}, "deleted": {OrganizationDeleted: true}} {
		if got, err := client.Membership(t.Context(), user, "team"); err != nil || got != want {
			t.Fatalf("membership %s: %+v %v", user, got, err)
		}
	}
	for _, org := range []string{"team", "unknown"} {
		if _, err := client.Membership(t.Context(), "invalid", org); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("expected unavailable: %v", err)
		}
	}
	items, next, err := client.List(t.Context(), "user", 12, "page")
	if err != nil || next != "next" || len(items) != 1 || items[0].Name != "Studio" || !items[0].Owner || items[0].MembershipID != testMember {
		t.Fatalf("list: %v %v %v", items, next, err)
	}
	if _, err := client.CheckDelegated(t.Context(), "user", "team", ""); !errors.Is(err, ErrDenied) {
		t.Fatalf("empty machine identity: %v", err)
	}
	grant, err := client.Check(t.Context(), "user", "team")
	if err != nil || grant.MembershipID != testMember {
		t.Fatalf("grant: %+v %v", grant, err)
	}
	if err := client.Activate(t.Context(), "team", grant.MembershipID); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Check(t.Context(), "other", "team"); !errors.Is(err, ErrDenied) {
		t.Fatalf("other user: %v", err)
	}
	server.Close()
	if _, err := client.Check(t.Context(), "user", "team"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("cached grant: %v", err)
	}
}

func TestFailureCodes(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	mux.Handle(rpc.NewProductAccessServiceHandler(directory{}))
	mux.HandleFunc("/token", func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(writer, `{"access_token":"test-token","expires_in":3600,"token_type":"Bearer"}`)
	})
	mux.HandleFunc("/token-failed", func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusInternalServerError)
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := New(server.URL, server.URL+"/token", "client", "secret", v1.Product_PRODUCT_SANDFLOW)
	for _, test := range []struct {
		name    string
		check   func() error
		outcome error
		code    Code
		message string
	}{
		{
			name:    "denied",
			check:   func() error { _, err := client.Check(t.Context(), "user", "other"); return err },
			outcome: ErrDenied,
			code:    Code(connect.CodeNotFound.String()),
			message: ErrDenied.Error(),
		},
		{
			name:    "accounts internal",
			check:   func() error { _, err := client.Check(t.Context(), "user", "broken"); return err },
			outcome: ErrUnavailable,
			code:    Code(connect.CodeInternal.String()),
			message: ErrUnavailable.Error(),
		},
		{
			name: "token fetch",
			check: func() error {
				failing := New(server.URL, server.URL+"/token-failed", "client", "secret", v1.Product_PRODUCT_SANDFLOW)
				_, err := failing.Check(t.Context(), "user", "team")
				return err
			},
			outcome: ErrUnavailable,
			code:    CodeTokenFetch,
			message: ErrUnavailable.Error(),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			err := test.check()
			if !errors.Is(err, test.outcome) {
				t.Fatalf("errors.Is(%v, %v) = false", err, test.outcome)
			}
			other := ErrUnavailable
			if test.outcome == ErrUnavailable {
				other = ErrDenied
			}
			if errors.Is(err, other) {
				t.Fatalf("%v also matches %v", err, other)
			}
			code, ok := CodeOf(err)
			if !ok || code != test.code {
				t.Fatalf("failure code = %q, %v; want %q", code, ok, test.code)
			}
			if err.Error() != test.message || strings.Contains(err.Error(), "internal detail") {
				t.Fatalf("failure message = %q, want %q", err.Error(), test.message)
			}
		})
	}
}
