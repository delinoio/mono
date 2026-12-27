// SPDX-License-Identifier: FSL-1.1-ALv2

package productaccess

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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

func (directory) CheckProductAccess(_ context.Context, req *connect.Request[v1.CheckProductAccessRequest]) (*connect.Response[v1.CheckProductAccessResponse], error) {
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
