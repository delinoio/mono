// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/cmds/delino/internal/protoview"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestRequestCancel(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.srv.AddRequest(&sandrunv1.Request{RequestId: "r1", OrganizationId: f.org, State: sandrunv1.RequestState_REQUEST_STATE_QUEUED, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB})
	if r := f.run("", "--org", f.org, "request", "cancel", "r1"); r.code != 0 {
		t.Fatalf("cancel = %d %s", r.code, r.stderr)
	}
	// The exit code alone passes for a no-op command, so read the request back
	// through the CLI and check the state change.
	got := f.ok("", "--org", f.org, "--output", "json", "request", "get", "r1")
	var request sandrunv1.Request
	if err := protojson.Unmarshal([]byte(got.stdout), &request); err != nil {
		t.Fatalf("decode request get output %q: %v", got.stdout, err)
	}
	if request.GetState() != sandrunv1.RequestState_REQUEST_STATE_CANCELED ||
		request.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_USER {
		t.Fatalf("request after cancel: state = %s, end reason = %s", request.GetState(), request.GetEndReason())
	}
}

type pagedRequestsFixture struct {
	sandrunv1connect.UnimplementedWorkServiceHandler
	pages map[string]*sandrunv1.ListRequestsResponse
}

func (f pagedRequestsFixture) ListRequests(_ context.Context, req *connect.Request[sandrunv1.ListRequestsRequest]) (*connect.Response[sandrunv1.ListRequestsResponse], error) {
	page, ok := f.pages[req.Msg.GetPageToken()]
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("unknown page token"))
	}
	return connect.NewResponse(page), nil
}

func TestRequestListMergesPages(t *testing.T) {
	t.Parallel()
	const (
		queued  = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		running = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		ended   = sandrunv1.RequestState_REQUEST_STATE_ENDED
	)
	request := func(id string, state sandrunv1.RequestState) *sandrunv1.Request {
		r := &sandrunv1.Request{RequestId: id, State: state}
		if state == ended {
			r.EndReason = sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED
		}
		return r
	}
	for _, tc := range []struct {
		name  string
		pages map[string]*sandrunv1.ListRequestsResponse
		want  []*sandrunv1.Request
	}{
		{
			// r1 ends between the two page reads, so the server returns it
			// again in the ended section.
			name: "ended between pages",
			pages: map[string]*sandrunv1.ListRequestsResponse{
				"":   {Requests: []*sandrunv1.Request{request("r1", running), request("r2", queued)}, NextPageToken: "p2"},
				"p2": {Requests: []*sandrunv1.Request{request("r3", ended), request("r1", ended)}},
			},
			want: []*sandrunv1.Request{request("r2", queued), request("r3", ended), request("r1", ended)},
		},
		{
			// A newly ended request shifts an offset page, so the next page
			// repeats the last row.
			name: "shifted ended page",
			pages: map[string]*sandrunv1.ListRequestsResponse{
				"":   {Requests: []*sandrunv1.Request{request("r1", ended), request("r2", ended)}, NextPageToken: "p2"},
				"p2": {Requests: []*sandrunv1.Request{request("r2", ended), request("r3", ended)}},
			},
			want: []*sandrunv1.Request{request("r1", ended), request("r2", ended), request("r3", ended)},
		},
		{
			name: "single page",
			pages: map[string]*sandrunv1.ListRequestsResponse{
				"": {Requests: []*sandrunv1.Request{request("r2", queued), request("r1", running)}},
			},
			want: []*sandrunv1.Request{request("r2", queued), request("r1", running)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			_, handler := sandrunv1connect.NewWorkServiceHandler(pagedRequestsFixture{pages: tc.pages})
			srv := httptest.NewServer(handler)
			t.Cleanup(srv.Close)
			f.env[EnvAPIURL] = srv.URL
			f.httpClient = srv.Client()

			got := f.ok("", "--org", f.org, "--output", "json", "request", "list", "--include-ended")
			var list sandrunv1.ListRequestsResponse
			if err := protojson.Unmarshal([]byte(got.stdout), &list); err != nil {
				t.Fatalf("decode request list output %q: %v", got.stdout, err)
			}
			if want := (&sandrunv1.ListRequestsResponse{Requests: tc.want}); !proto.Equal(&list, want) {
				t.Errorf("JSON requests = %v, want %v", list.GetRequests(), tc.want)
			}

			text := f.ok("", "--org", f.org, "request", "list", "--include-ended")
			lines := strings.Split(strings.TrimSuffix(text.stdout, "\n"), "\n")
			var rows, wantRows []string
			for _, line := range lines[1:] {
				fields := strings.Fields(line)
				rows = append(rows, fields[0]+" "+fields[2])
			}
			for _, r := range tc.want {
				wantRows = append(wantRows, r.GetRequestId()+" "+protoview.EnumName(r.GetState()))
			}
			if !slices.Equal(rows, wantRows) {
				t.Errorf("table rows = %q, want %q:\n%s", rows, wantRows, text.stdout)
			}
		})
	}
}
