// SPDX-License-Identifier: Apache-2.0

package ownsand

import (
	"context"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	rpc "github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

func TestWarmPools(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	org := mustID(t)
	mux := http.NewServeMux()
	mux.Handle(rpc.NewWarmPoolServiceHandler(rpc.UnimplementedWarmPoolServiceHandler{}, connect.WithInterceptors(connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
		return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
			if req.Any().(interface{ GetOrganizationId() string }).GetOrganizationId() != org {
				t.Error("missing organization")
			}
			switch req.Any().(type) {
			case *pb.CreateWarmPoolRequest:
				return connect.NewResponse(&pb.CreateWarmPoolResponse{}), nil
			case *pb.GetWarmPoolRequest:
				return connect.NewResponse(&pb.GetWarmPoolResponse{}), nil
			case *pb.ListWarmPoolsRequest:
				return connect.NewResponse(&pb.ListWarmPoolsResponse{}), nil
			case *pb.UpdateWarmPoolRequest:
				return connect.NewResponse(&pb.UpdateWarmPoolResponse{}), nil
			case *pb.DeleteWarmPoolRequest:
				return connect.NewResponse(&pb.DeleteWarmPoolResponse{}), nil
			}
			return next(ctx, req)
		}
	}))))
	server := newFakeServer(mux)
	defer server.Close()
	c, err := New(Options{BaseURL: server.URL, APIKey: testAPIKey, OrganizationID: org})
	if err != nil {
		t.Fatal(err)
	}
	spec := CreateSandboxParams{BaseImage: pb.BaseImage_BASE_IMAGE_LINUX, Resources: Resources{VCPUCount: 2, MemoryMiB: 2048, DiskGiB: 10}, IdleTTL: time.Hour}
	req, err := spec.WarmPoolRequest("build", 2)
	if err != nil || req.TargetCount != 2 || req.IdleTtl.AsDuration() != time.Hour {
		t.Fatal(req, err)
	}
	ok := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pools := c.WarmPools()
	ok(pools.Create(ctx, req))
	if req.OrganizationId != "" {
		t.Fatal("mutated caller request")
	}
	ok(pools.List(ctx, nil))
	id := mustID(t)
	ok(pools.Get(ctx, &pb.GetWarmPoolRequest{WarmPoolId: id}))
	ok(pools.Update(ctx, &pb.UpdateWarmPoolRequest{WarmPoolId: id, TargetCount: proto.Int32(0)}))
	ok(pools.Delete(ctx, &pb.DeleteWarmPoolRequest{WarmPoolId: id}))
}
