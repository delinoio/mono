// SPDX-License-Identifier: Apache-2.0

package ownsandcmd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"connectrpc.com/connect"
	pb "github.com/delinoio/mono/protos/delino/ownsand/v1"
	rpc "github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

type fakePool struct {
	rpc.UnimplementedWarmPoolServiceHandler
	f *fakeServer
}

func (h *fakePool) pool() *pb.WarmPool {
	return &pb.WarmPool{WarmPoolId: h.f.sb, OrganizationId: h.f.org, Name: "build", TargetCount: 3, ReadyCount: 2}
}
func (h *fakePool) CreateWarmPool(_ context.Context, r *connect.Request[pb.CreateWarmPoolRequest]) (*connect.Response[pb.CreateWarmPoolResponse], error) {
	m := r.Msg
	if m.OrganizationId != h.f.org || m.Name != "build" || m.TargetCount != 3 || m.Source.GetBaseImage() != pb.BaseImage_BASE_IMAGE_LINUX || m.Resources.GetVcpuCount() != 2 || m.Labels["team"] != "test" {
		return nil, errors.New("invalid create")
	}
	return connect.NewResponse(&pb.CreateWarmPoolResponse{WarmPool: h.pool()}), nil
}
func (h *fakePool) GetWarmPool(_ context.Context, r *connect.Request[pb.GetWarmPoolRequest]) (*connect.Response[pb.GetWarmPoolResponse], error) {
	if r.Msg.WarmPoolId != h.f.sb {
		return nil, errors.New("invalid ID")
	}
	return connect.NewResponse(&pb.GetWarmPoolResponse{WarmPool: h.pool()}), nil
}
func (h *fakePool) ListWarmPools(_ context.Context, r *connect.Request[pb.ListWarmPoolsRequest]) (*connect.Response[pb.ListWarmPoolsResponse], error) {
	if r.Msg.PageSize != 1 {
		return nil, errors.New("invalid page size")
	}
	return connect.NewResponse(&pb.ListWarmPoolsResponse{WarmPools: []*pb.WarmPool{h.pool()}}), nil
}
func (h *fakePool) UpdateWarmPool(_ context.Context, r *connect.Request[pb.UpdateWarmPoolRequest]) (*connect.Response[pb.UpdateWarmPoolResponse], error) {
	m := r.Msg
	if m.WarmPoolId != h.f.sb || m.TargetCount == nil || *m.TargetCount != 0 || !m.ClearMaxTtl || m.Labels == nil || len(m.Labels.Labels) != 0 {
		return nil, errors.New("invalid update")
	}
	p := h.pool()
	p.TargetCount = 0
	return connect.NewResponse(&pb.UpdateWarmPoolResponse{WarmPool: p}), nil
}
func TestPoolCommands(t *testing.T) {
	t.Parallel()
	r := newRunner(t)
	for _, args := range [][]string{
		{"create", "--name", "build", "--target-count", "3", "--image", "linux", "--vcpu", "2", "--memory", "1024", "--disk", "10", "--idle-ttl", "1h", "--label", "team=test"},
		{"get", r.f.sb}, {"list", "--page-size", "1"}, {"update", r.f.sb, "--target-count", "0", "--clear-labels", "--clear-max-ttl"},
	} {
		for _, mode := range []string{"text", "json"} {
			res := r.run(append([]string{"--output", mode, "pool"}, args...)...)
			if res.code != ExitOK || !strings.Contains(res.stdout, "build") || (mode == "json") != json.Valid([]byte(res.stdout)) {
				t.Fatal(args, res)
			}
		}
	}
	for _, args := range [][]string{{"update", r.f.sb}, {"update", r.f.sb, "--target-count", "51"}, {"update", r.f.sb, "--idle-ttl", "0s"}, {"update", r.f.sb, "--clear-max-ttl", "--max-ttl", "1h"}, {"get", "bad"}, {"create", "--name", "x"}} {
		if res := r.run(append([]string{"pool"}, args...)...); res.code != ExitUsage {
			t.Fatal(args, res)
		}
	}
}
