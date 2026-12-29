// SPDX-License-Identifier: FSL-1.1-ALv2

package membership

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	rpc "github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
)

type testDirectory struct {
	rpc.UnimplementedProductAccessServiceHandler
	member             atomic.Value
	granted, deleted   atomic.Bool
	attempts, cleanups atomic.Int32
}

func (directory *testDirectory) CheckProductAccess(_ context.Context, req *connect.Request[accounts.CheckProductAccessRequest]) (*connect.Response[accounts.CheckProductAccessResponse], error) {
	if req.Msg.Product != accounts.Product_PRODUCT_SANDCREW || (!directory.granted.Load() && req.Msg.DelegatingClientId != "flow") {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("denied"))
	}
	return connect.NewResponse(&accounts.CheckProductAccessResponse{MembershipId: directory.member.Load().(string), Role: accounts.ProductRole_PRODUCT_ROLE_MEMBER}), nil
}

func (directory *testDirectory) GetMembershipState(context.Context, *connect.Request[accounts.GetMembershipStateRequest]) (*connect.Response[accounts.GetMembershipStateResponse], error) {
	if directory.deleted.Load() {
		return connect.NewResponse(&accounts.GetMembershipStateResponse{State: accounts.MembershipState_MEMBERSHIP_STATE_ORGANIZATION_DELETED}), nil
	}
	return connect.NewResponse(&accounts.GetMembershipStateResponse{State: accounts.MembershipState_MEMBERSHIP_STATE_CURRENT, MembershipId: directory.member.Load().(string)}), nil
}

func (directory *testDirectory) RecordProductActivation(_ context.Context, req *connect.Request[accounts.RecordProductActivationRequest]) (*connect.Response[accounts.RecordProductActivationResponse], error) {
	if directory.attempts.Add(1) == 1 {
		return nil, connect.NewError(connect.CodeUnavailable, errors.New("retry"))
	}
	return connect.NewResponse(&accounts.RecordProductActivationResponse{Activation: &accounts.ProductActivation{Product: req.Msg.Product, ActivateTime: timestamppb.Now()}}), nil
}

func (directory *testDirectory) DeleteAll(context.Context, string, string) (int, error) {
	directory.cleanups.Add(1)
	return 0, nil
}

func TestDirectoryMembership(t *testing.T) {
	database := dbtest.New(t)
	ctx := t.Context()
	org, member := dbtest.ID(t), dbtest.ID(t)
	upstream := new(testDirectory)
	upstream.member.Store(member)
	mux := http.NewServeMux()
	mux.Handle(rpc.NewProductAccessServiceHandler(upstream))
	mux.HandleFunc("/token", func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(writer, `{"access_token":"machine","expires_in":3600,"token_type":"Bearer"}`)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	directory := &Directory{DB: database, Client: productaccess.New(server.URL, server.URL+"/token", "crew", "secret", accounts.Product_PRODUCT_SANDCREW)}
	reconciler := &Reconciler{DB: database, Directory: directory, Sessions: upstream, Log: slog.Default()}
	check := func(delegate, expected string, access Access, want error) {
		t.Helper()
		got, err := directory.Require(ctx, "user", org, delegate, expected, access)
		if !errors.Is(err, want) || err == nil && got != upstream.member.Load().(string) {
			t.Fatalf("access: %s %v, want %v", got, err, want)
		}
	}
	check("", "", Member, ErrNotMember)
	check("flow", "", Member, nil)
	check("flow", "", Manager, errRole)
	upstream.granted.Store(true)
	check("", member, Member, nil)
	if err := database.InTx(ctx, func(tx pgx.Tx) error { return QueueActivation(ctx, tx, member) }); err != nil {
		t.Fatal(err)
	}
	if err := directory.Activate(ctx); !errors.Is(err, productaccess.ErrUnavailable) {
		t.Fatal(err)
	}
	for range 2 {
		if err := directory.Activate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if upstream.attempts.Load() != 2 {
		t.Fatal("activation retry count")
	}
	if _, err := database.Pool.Exec(ctx, `INSERT INTO organization_settings(organization_id,updated_by) VALUES ($1,'user')`, org); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Pool.Exec(ctx, `INSERT INTO delegated_cancellations(organization_id,owner_user_id,delegate_client_id,client_request_id) VALUES ($1,'user','delegate',$2)`, org, dbtest.ID(t)); err != nil {
		t.Fatal(err)
	}
	checkCancellation := func(want bool) {
		t.Helper()
		var present bool
		if err := database.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM delegated_cancellations WHERE organization_id=$1 AND owner_user_id='user')`, org).Scan(&present); err != nil || present != want {
			t.Fatalf("delegated cancellation present=%t, want %t, err=%v", present, want, err)
		}
	}
	reconcile := func(cleanups int32, settings bool) {
		t.Helper()
		if err := reconciler.Run(ctx); err != nil {
			t.Fatal(err)
		}
		var present bool
		if err := database.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM organization_settings WHERE organization_id=$1)`, org).Scan(&present); err != nil || present != settings || upstream.cleanups.Load() != cleanups {
			t.Fatalf("settings=%t cleanup=%d err=%v", present, upstream.cleanups.Load(), err)
		}
	}
	upstream.granted.Store(false)
	check("", member, Member, ErrNotMember)
	reconcile(0, true)
	checkCancellation(true)
	upstream.granted.Store(true)
	upstream.member.Store(dbtest.ID(t))
	check("", "", Member, ErrNotMember)
	reconcile(1, true)
	checkCancellation(false)
	check("", "", Member, nil)
	check("", member, Member, ErrNotMember)
	upstream.deleted.Store(true)
	reconcile(2, false)
}
