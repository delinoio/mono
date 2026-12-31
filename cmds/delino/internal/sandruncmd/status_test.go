// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func seedLink(t *testing.T, f *fixture, org string) {
	t.Helper()
	if !f.srv.AddOwnSandLink(org) {
		t.Fatalf("could not seed the OwnSand link for %s", org)
	}
}

func TestStatusHostLoad(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	seedLink(t, f, f.org)
	f.srv.AddDevice(&sandrunv1.DeviceCapacity{Name: "busy", NewWorkPaused: true, HostLoad: &sandrunv1.DeviceHostLoad{
		CpuBusyPerMille: proto.Uint32(324), AvailableMemoryMib: proto.Int64(8123), SampleTime: &timestamppb.Timestamp{Seconds: 1},
	}})
	f.srv.AddDevice(&sandrunv1.DeviceCapacity{Name: "idle", HostLoad: &sandrunv1.DeviceHostLoad{CpuBusyPerMille: proto.Uint32(0)}})
	text := f.ok("", "--org", f.org, "status").stdout
	for _, want := range []string{"cpu busy", "available memory", "new work paused", "32.4%", "8123 MiB", "true", "0.0%", "false"} {
		if !strings.Contains(text, want) {
			t.Errorf("status lacks %q: %s", want, text)
		}
	}
	out := f.ok("", "--org", f.org, "--output", "json", "status").stdout
	var got struct{ Devices []map[string]any }
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"name": "busy", "new_work_paused": true, "host_load": map[string]any{"cpu_busy_per_mille": float64(324), "available_memory_mib": "8123", "sample_time": "1970-01-01T00:00:01Z"}},
		{"name": "idle", "host_load": map[string]any{"cpu_busy_per_mille": float64(0)}},
	}
	if !reflect.DeepEqual(got.Devices, want) {
		t.Errorf("status JSON = %s, want devices %v", out, want)
	}
}

func TestStatus(t *testing.T) {
	t.Parallel()
	const (
		active  = sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE
		invalid = sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID
	)
	for _, tc := range []struct {
		name      string
		state     sandrunv1.OwnSandLinkState
		hasDevice bool
		wantText  string
	}{
		{name: "absent", wantText: "Devices\n  Check OwnSand setup in the same organization in Delino Console."},
		{name: "invalid", state: invalid, wantText: "Devices\n  Ask an admin to check OwnSand access in Delino Console."},
		{name: "active with device", state: active, hasDevice: true, wantText: "mac-mini"},
		{name: "active without devices", state: active, wantText: "Devices (0)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.srv.AddRequest(&sandrunv1.Request{RequestId: "r1", OrganizationId: f.org, State: sandrunv1.RequestState_REQUEST_STATE_QUEUED, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB})
			// Non-queued requests are open too. The status queue must list only the
			// queued request, so dropping the QUEUED state filter fails this test.
			notQueued := []string{"r-starting", "r-running"}
			f.srv.AddRequest(&sandrunv1.Request{RequestId: notQueued[0], OrganizationId: f.org, State: sandrunv1.RequestState_REQUEST_STATE_STARTING, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB})
			f.srv.AddRequest(&sandrunv1.Request{RequestId: notQueued[1], OrganizationId: f.org, State: sandrunv1.RequestState_REQUEST_STATE_RUNNING, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB})
			f.srv.AddRunner(&sandrunv1.Runner{RunnerId: "n1", OrganizationId: f.org, State: sandrunv1.RunnerState_RUNNER_STATE_BUSY})
			switch tc.state {
			case active:
				seedLink(t, f, f.org)
			case invalid:
				// The shared fake provisions active links. Override the read to model an invalid link.
				proxyURL, err := url.Parse(f.srv.URL)
				if err != nil {
					t.Fatal(err)
				}
				const procedure = sandrunv1connect.OwnSandLinkServiceGetOwnSandLinkProcedure
				mux := http.NewServeMux()
				mux.Handle("/", httputil.NewSingleHostReverseProxy(proxyURL))
				mux.Handle(procedure, connect.NewUnaryHandler(procedure,
					func(context.Context, *connect.Request[sandrunv1.GetOwnSandLinkRequest]) (*connect.Response[sandrunv1.GetOwnSandLinkResponse], error) {
						return connect.NewResponse(&sandrunv1.GetOwnSandLinkResponse{
							Link: &sandrunv1.OwnSandLink{State: invalid},
						}), nil
					}))
				srv := httptest.NewUnstartedServer(mux)
				srv.Config.Protocols = new(http.Protocols)
				srv.Config.Protocols.SetUnencryptedHTTP2(true)
				srv.Start()
				t.Cleanup(srv.Close)
				f.env[EnvAPIURL] = srv.URL
			}
			if tc.hasDevice {
				f.srv.AddDevice(&sandrunv1.DeviceCapacity{OwnsandDeviceId: "d1", Name: "mac-mini", State: sandrunv1.DeviceState_DEVICE_STATE_ONLINE})
			}

			text := f.ok("", "--org", f.org, "status")
			for _, want := range []string{"1 queued", "busy: 1", "r1", "github-job", tc.wantText} {
				if !strings.Contains(text.stdout, want) {
					t.Errorf("status lacks %q: %s", want, text.stdout)
				}
			}
			for _, id := range notQueued {
				if strings.Contains(text.stdout, id) {
					t.Errorf("status lists non-queued request %q: %s", id, text.stdout)
				}
			}
			if tc.state == active && strings.Contains(text.stdout, "An admin") {
				t.Errorf("active status includes setup guidance: %s", text.stdout)
			}
			jsonResult := f.ok("", "--org", f.org, "--output", "json", "status")
			if text.stderr != "" || jsonResult.stderr != "" {
				t.Errorf("status wrote to stderr: text = %q, JSON = %q", text.stderr, jsonResult.stderr)
			}
			var got map[string]any
			if err := json.Unmarshal([]byte(jsonResult.stdout), &got); err != nil {
				t.Fatalf("decode status JSON %q: %v", jsonResult.stdout, err)
			}
			want := map[string]any{
				"queue": []any{map[string]any{
					"request_id": "r1", "organization_id": f.org, "state": "REQUEST_STATE_QUEUED", "kind": "WORKLOAD_KIND_GITHUB_JOB",
				}},
				"runners_by_state": map[string]any{"busy": float64(1)},
				"devices":          []any{},
			}
			wantCalls := 0
			if tc.state == active {
				wantCalls = 2
			} else {
				want["ownsand_link_required"] = true
			}
			if tc.hasDevice {
				want["devices"] = []any{map[string]any{"ownsand_device_id": "d1", "name": "mac-mini", "state": "DEVICE_STATE_ONLINE"}}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("status JSON = %s, want %v", jsonResult.stdout, want)
			}
			if got := f.srv.Calls(sandrunv1connect.WorkServiceGetCapacityProcedure); got != wantCalls {
				t.Errorf("capacity calls = %d, want %d", got, wantCalls)
			}
		})
	}
}

func TestStatusRPCError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		procedure string
		code      connect.Code
	}{
		{sandrunv1connect.WorkServiceListRequestsProcedure, connect.CodeUnavailable},
		{sandrunv1connect.WorkServiceListRunnersProcedure, connect.CodeUnavailable},
		{sandrunv1connect.OwnSandLinkServiceGetOwnSandLinkProcedure, connect.CodeUnavailable},
		{sandrunv1connect.WorkServiceGetCapacityProcedure, connect.CodeUnavailable},
		{sandrunv1connect.WorkServiceGetCapacityProcedure, connect.CodeFailedPrecondition},
	} {
		for _, output := range []string{"text", "json"} {
			t.Run(tc.procedure+"/"+tc.code.String()+"/"+output, func(t *testing.T) {
				f := newFixture(t)
				seedLink(t, f, f.org)
				const message = "status fixture failure"
				f.srv.Fail(tc.procedure, connect.NewError(tc.code, errors.New(message)))
				r := f.run("", "--org", f.org, "--output", output, "status")
				if r.code != ExitError || r.stdout != "" || !strings.Contains(r.stderr, tc.code.String()+": "+message) {
					t.Errorf("status exit = %d, stdout = %q, stderr = %q", r.code, r.stdout, r.stderr)
				}
			})
		}
	}
}
