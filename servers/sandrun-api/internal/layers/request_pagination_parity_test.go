// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

func TestWorkServiceRequestPaginationParity(t *testing.T) {
	t.Parallel()
	var services layers.Layers
	env := testenv.New(t, testenv.WithLayers(ownsandfake.New(), &services))
	org := env.NewOrg("queue")
	fake := sandruntest.New()
	t.Cleanup(fake.Close)
	fakeOrgID := fake.AddOrganization("queue").GetOrganizationId()
	queuedAt := env.Clock.Now().Truncate(time.Microsecond)
	const (
		profileID = "0193b000-0000-7000-8000-000000000100"
		kind      = sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION
		priority  = sandrunv1.Priority_PRIORITY_NORMAL
		queued    = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		running   = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		paused    = sandrunv1.RequestState_REQUEST_STATE_PAUSED
		ended     = sandrunv1.RequestState_REQUEST_STATE_ENDED
	)
	openStates := []sandrunv1.RequestState{
		queued, sandrunv1.RequestState_REQUEST_STATE_STARTING, running,
		sandrunv1.RequestState_REQUEST_STATE_PAUSING, paused,
		sandrunv1.RequestState_REQUEST_STATE_RESUME_QUEUED, sandrunv1.RequestState_REQUEST_STATE_RESUMING,
	}
	terminalStates := []sandrunv1.RequestState{
		ended, sandrunv1.RequestState_REQUEST_STATE_CANCELED,
		sandrunv1.RequestState_REQUEST_STATE_EXPIRED, sandrunv1.RequestState_REQUEST_STATE_FAILED,
	}
	idsByState := make(map[sandrunv1.RequestState][]string)
	var defaultIDs []string
	for i, state := range slices.Concat(openStates, terminalStates) {
		isOpen := i < len(openStates)
		var endTime *time.Time
		var endedAt *timestamppb.Timestamp
		if !isOpen {
			endTime = ptr(queuedAt.Add(time.Second))
			endedAt = timestamppb.New(*endTime)
		}
		// Both rows share the same priority and times. Insert the higher ID first
		// so a traversal must use the ID tie-breaker to return them in order.
		ids := make([]string, 2)
		for j := len(ids) - 1; j >= 0; j-- {
			id := seedListRequestState(t, env, org.ID, profileID, 2*i+j+1, kind, priority, queuedAt, state, endTime)
			ids[j] = id
			fake.AddRequest(&sandrunv1.Request{
				RequestId: id, OrganizationId: fakeOrgID, RunnerProfileId: profileID,
				Kind: kind, State: state, Priority: priority, QueuedAt: timestamppb.New(queuedAt), EndedAt: endedAt,
			})
		}
		idsByState[state] = ids
		if isOpen {
			defaultIDs = append(defaultIDs, ids...)
		}
	}

	for _, backend := range []struct {
		name, orgID, authorization, queuePrefix, offsetPrefix string
		client                                                sandrunv1connect.WorkServiceClient
	}{
		{name: "server", orgID: org.ID, queuePrefix: "q1:", offsetPrefix: "o1:", client: env.User(org.Admin).Work},
		{name: "fake", orgID: fakeOrgID, authorization: "Bearer " + sandruntest.DefaultAccessToken, queuePrefix: "q2:",
			client: sandrunv1connect.NewWorkServiceClient(http.DefaultClient, fake.URL)},
	} {
		t.Run(backend.name, func(t *testing.T) {
			list := func(t *testing.T, states []sandrunv1.RequestState, size int32, token string, want []string) string {
				t.Helper()
				req := connect.NewRequest(&sandrunv1.ListRequestsRequest{
					OrganizationId: backend.orgID, States: states, PageSize: size, PageToken: token,
				})
				req.Header().Set("Authorization", backend.authorization)
				resp, err := backend.client.ListRequests(t.Context(), req)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, row := range resp.Msg.GetRequests() {
					got = append(got, row.GetRequestId())
				}
				if !slices.Equal(got, want) {
					t.Fatalf("requests = %v, want %v", got, want)
				}
				return resp.Msg.GetNextPageToken()
			}
			walk := func(name string, states []sandrunv1.RequestState, size int, want []string, queue bool) {
				t.Run(name, func(t *testing.T) {
					token := ""
					for page := range slices.Chunk(want, size) {
						token = list(t, states, int32(size), token, page)
						if token == "" && page[len(page)-1] != want[len(want)-1] {
							t.Fatal("missing continuation before all requests were returned")
						}
						if token == "" {
							continue
						}
						payload, _ := base64.RawURLEncoding.DecodeString(token)
						if queue {
							if !strings.HasPrefix(string(payload), backend.queuePrefix) {
								t.Fatalf("next token = %q, want a queue sort key", token)
							}
						} else {
							offset := token
							if backend.offsetPrefix != "" {
								offset, _ = strings.CutPrefix(string(payload), backend.offsetPrefix)
							}
							if _, err := strconv.Atoi(offset); err != nil {
								t.Fatalf("next token = %q, want an offset", token)
							}
						}
					}
					// The server emits a continuation after every full page.
					if token != "" {
						token = list(t, states, int32(size), token, nil)
					}
					if token != "" {
						t.Fatalf("empty page should have no continuation, got %q", token)
					}
				})
			}
			for _, state := range openStates {
				walk(state.String(), []sandrunv1.RequestState{state}, 1, idsByState[state], true)
			}
			for _, state := range terminalStates {
				walk(state.String(), []sandrunv1.RequestState{state}, 1, idsByState[state], false)
			}
			walk("running and paused", []sandrunv1.RequestState{running, paused}, 1, slices.Concat(idsByState[running], idsByState[paused]), true)
			walk("default states", nil, 2, defaultIDs, true)

			states := []sandrunv1.RequestState{queued, running}
			queueIDs := slices.Concat(idsByState[queued], idsByState[running])
			first := list(t, states, 1, "", queueIDs[:1])
			for _, filter := range []struct {
				states []sandrunv1.RequestState
				token  string
			}{
				{states: states, token: "!"},
				{states: []sandrunv1.RequestState{ended}, token: first},
			} {
				req := connect.NewRequest(&sandrunv1.ListRequestsRequest{
					OrganizationId: backend.orgID, States: filter.states, PageToken: filter.token,
				})
				req.Header().Set("Authorization", backend.authorization)
				_, err := backend.client.ListRequests(t.Context(), req)
				wantCode(t, "invalid token", err, connect.CodeInvalidArgument)
			}
			cancel := connect.NewRequest(&sandrunv1.CancelRequestRequest{OrganizationId: backend.orgID, RequestId: queueIDs[0]})
			cancel.Header().Set("Authorization", backend.authorization)
			if _, err := backend.client.CancelRequest(t.Context(), cancel); err != nil {
				t.Fatal(err)
			}
			if token := list(t, states, 4, first, queueIDs[1:]); token != "" {
				t.Fatalf("last page after cancellation should have no continuation, got %q", token)
			}
		})
	}
}
