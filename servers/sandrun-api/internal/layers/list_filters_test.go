// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestListFilterEnums(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	// The lease holder runs the background components, which also read
	// requests and runners. While the tables below are locked, they wait on
	// the locks and keep their pool connections, and the pool has only
	// max(4, NumCPU) connections. So send the RPCs to a replica with its own
	// pool and make sure that the first instance holds the lease: an RPC then
	// gets a connection at once and can return the validation error before
	// its deadline. The replica cannot take the lease while the first
	// instance renews it, and the test ends long before the lease TTL.
	leaseCtx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := w.env.App.Lease.Wait(leaseCtx); err != nil {
		t.Fatalf("wait for the first instance to hold the lease: %v", err)
	}
	client := w.env.NewReplica(t, testenv.WithLayers(w.fake, &layers.Layers{})).User(w.org.Member)
	// A list query would wait on one of these tables until its context expires.
	holdTx(t, w.env, "LOCK TABLE runner_profiles, requests, runners IN ACCESS EXCLUSIVE MODE")

	kinds := []int32{4, 99, -1, 65536, 65537}
	requestStates := []int32{12, 99, -1, 65536, 65537, 65538}
	runnerStates := []int32{9, 99, -1, 65536, 65537, 65538}
	filters := []struct {
		method string
		field  string
		values []int32
		call   func(context.Context, int32) error
	}{
		{"ListRunnerProfiles", "workload_kind", kinds, func(ctx context.Context, value int32) error {
			_, err := client.Profile.ListRunnerProfiles(ctx, connect.NewRequest(&sandrunv1.ListRunnerProfilesRequest{
				OrganizationId: w.org.ID, WorkloadKind: sandrunv1.WorkloadKind(value),
			}))
			return err
		}},
		{"ListRequests", "kind", kinds, func(ctx context.Context, value int32) error {
			_, err := client.Work.ListRequests(ctx, connect.NewRequest(&sandrunv1.ListRequestsRequest{
				OrganizationId: w.org.ID, Kind: sandrunv1.WorkloadKind(value),
			}))
			return err
		}},
		{"ListRequests", "states", requestStates, func(ctx context.Context, value int32) error {
			_, err := client.Work.ListRequests(ctx, connect.NewRequest(&sandrunv1.ListRequestsRequest{
				OrganizationId: w.org.ID, States: []sandrunv1.RequestState{sandrunv1.RequestState_REQUEST_STATE_QUEUED, sandrunv1.RequestState(value)},
			}))
			return err
		}},
		{"ListRunners", "states", runnerStates, func(ctx context.Context, value int32) error {
			_, err := client.Work.ListRunners(ctx, connect.NewRequest(&sandrunv1.ListRunnersRequest{
				OrganizationId: w.org.ID, States: []sandrunv1.RunnerState{sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK, sandrunv1.RunnerState(value)},
			}))
			return err
		}},
		{"ListDevSessions", "states", requestStates, func(ctx context.Context, value int32) error {
			_, err := client.DevSession.ListDevSessions(ctx, connect.NewRequest(&sandrunv1.ListDevSessionsRequest{
				OrganizationId: w.org.ID, States: []sandrunv1.RequestState{sandrunv1.RequestState_REQUEST_STATE_ENDED, sandrunv1.RequestState(value)}, IncludeEnded: true,
			}))
			return err
		}},
	}
	for _, filter := range filters {
		for _, value := range filter.values {
			t.Run(fmt.Sprintf("%s/%s/%d", filter.method, filter.field, value), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				err := filter.call(ctx, value)
				wantCode(t, filter.field, err, connect.CodeInvalidArgument)
				if !strings.HasPrefix(err.(*connect.Error).Message(), "invalid "+filter.field+":") {
					t.Fatalf("error %q does not name %s", err, filter.field)
				}
			})
		}
	}
}
