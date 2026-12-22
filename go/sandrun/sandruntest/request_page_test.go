// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestListRequestsOrderAcrossPages(t *testing.T) {
	t.Parallel()
	const (
		queued   = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		starting = sandrunv1.RequestState_REQUEST_STATE_STARTING
		running  = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		ended    = sandrunv1.RequestState_REQUEST_STATE_ENDED
		canceled = sandrunv1.RequestState_REQUEST_STATE_CANCELED
		expired  = sandrunv1.RequestState_REQUEST_STATE_EXPIRED
		failed   = sandrunv1.RequestState_REQUEST_STATE_FAILED
		high     = sandrunv1.Priority_PRIORITY_HIGH
		normal   = sandrunv1.Priority_PRIORITY_NORMAL
	)
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("queue").GetOrganizationId()
	earlier := timestamppb.New(time.Unix(100, 0))
	later := timestamppb.New(time.Unix(100, 1))
	// Seed in reverse of the production query order.
	for _, r := range []*sandrunv1.Request{
		{RequestId: "ended-old", State: ended, EndedAt: earlier},
		{RequestId: "ended-b", State: canceled, EndedAt: later},
		{RequestId: "ended-a", State: expired, EndedAt: later},
		{RequestId: "no-end", State: failed},
		{RequestId: "unknown-b", State: 99, Priority: high, QueuedAt: earlier},
		{RequestId: "unknown-a", State: sandrunv1.RequestState_REQUEST_STATE_UNSPECIFIED},
		{RequestId: "normal", State: queued, Priority: normal, QueuedAt: earlier},
		{RequestId: "no-queue", State: queued, Priority: high},
		{RequestId: "high-later", State: running, Priority: high, QueuedAt: later},
		{RequestId: "high-b", State: starting, Priority: high, QueuedAt: earlier},
		{RequestId: "high-a", State: queued, Priority: high, QueuedAt: earlier},
	} {
		r.OrganizationId = org
		r.RunnerProfileId = firstListProfile
		r.Kind = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
		s.AddRequest(r)
	}

	client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	want := []string{
		"high-a", "high-b", "high-later", "no-queue", "normal",
		"unknown-a", "unknown-b", "no-end", "ended-a", "ended-b", "ended-old",
	}
	var token string
	for i, id := range want {
		res, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
			OrganizationId: org,
			IncludeEnded:   true,
			PageSize:       1,
			PageToken:      token,
		}))
		if err != nil {
			t.Fatalf("page %d: %v", i+1, err)
		}
		rows := res.Msg.GetRequests()
		if len(rows) != 1 || rows[0].GetRequestId() != id {
			t.Fatalf("page %d: got %v, want request %q", i+1, rows, id)
		}
		token = res.Msg.GetNextPageToken()
		if (token == "") != (i == len(want)-1) {
			t.Fatalf("page %d returned unexpected next token %q", i+1, token)
		}
	}
}

func TestListRequestsActiveCursorPagesTimestampsOutsideInt64Nanos(t *testing.T) {
	t.Parallel()
	const (
		queued = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		high   = sandrunv1.Priority_PRIORITY_HIGH
	)
	// A Unix nanosecond count overflows int64 before 1678 and after 2262.
	utc := func(year int) *timestamppb.Timestamp {
		return timestamppb.New(time.Date(year, time.March, 4, 5, 6, 7, 8, time.UTC))
	}
	tests := []struct {
		name string
		rows []*sandrunv1.Request
		want []string
	}{
		{
			name: "equal priority requests queued in 2500",
			rows: []*sandrunv1.Request{
				{RequestId: "b", Priority: high, QueuedAt: utc(2500)},
				{RequestId: "a", Priority: high, QueuedAt: utc(2500)},
			},
			want: []string{"a", "b"},
		},
		{
			name: "equal priority requests queued in 1500",
			rows: []*sandrunv1.Request{
				{RequestId: "b", Priority: high, QueuedAt: utc(1500)},
				{RequestId: "a", Priority: high, QueuedAt: utc(1500)},
			},
			want: []string{"a", "b"},
		},
		{
			name: "times across the int64 nanosecond range sort by time",
			rows: []*sandrunv1.Request{
				{RequestId: "2500", Priority: high, QueuedAt: utc(2500)},
				{RequestId: "2026", Priority: high, QueuedAt: utc(2026)},
				{RequestId: "1500", Priority: high, QueuedAt: utc(1500)},
				{RequestId: "2300", Priority: high, QueuedAt: utc(2300)},
				{RequestId: "none", Priority: high},
			},
			want: []string{"1500", "2026", "2300", "2500", "none"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := New()
			t.Cleanup(s.Close)
			org := s.AddOrganization("far dates").GetOrganizationId()
			for _, r := range tt.rows {
				r.OrganizationId = org
				r.State = queued
				r.RunnerProfileId = firstListProfile
				r.Kind = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
				s.AddRequest(r)
			}
			client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
			var got []string
			token := ""
			for page := range len(tt.want) + 1 {
				res, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
					OrganizationId: org, PageSize: 1, PageToken: token,
				}))
				if err != nil {
					t.Fatalf("page %d: %v", page+1, err)
				}
				for _, r := range res.Msg.GetRequests() {
					got = append(got, r.GetRequestId())
				}
				token = res.Msg.GetNextPageToken()
				if token == "" {
					break
				}
			}
			if !slices.Equal(got, tt.want) || token != "" {
				t.Fatalf("got %v and final token %q, want %v and no token", got, token, tt.want)
			}
		})
	}
}

func TestListRequestsActiveCursorPreservesCommasInRequestIDs(t *testing.T) {
	t.Parallel()
	const queued = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	s := New()
	t.Cleanup(s.Close)
	org := s.AddOrganization("commas").GetOrganizationId()
	at := timestamppb.New(time.Unix(100, 0))
	// Equal priority and queue time, so the request ID orders the rows.
	want := []string{"a,1", "b,,2", "c,3,4"}
	for _, id := range slices.Backward(want) {
		s.AddRequest(&sandrunv1.Request{
			OrganizationId:  org,
			RunnerProfileId: firstListProfile,
			Kind:            sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB,
			RequestId:       id,
			State:           queued,
			Priority:        sandrunv1.Priority_PRIORITY_HIGH,
			QueuedAt:        at,
		})
	}
	client := sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	var got []string
	token := ""
	for page := range len(want) {
		res, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
			OrganizationId: org, PageSize: 1, PageToken: token,
		}))
		if err != nil {
			t.Fatalf("page %d: %v", page+1, err)
		}
		for _, r := range res.Msg.GetRequests() {
			got = append(got, r.GetRequestId())
		}
		token = res.Msg.GetNextPageToken()
	}
	if !slices.Equal(got, want) || token != "" {
		t.Fatalf("paged IDs = %q with final token %q, want %q and no token", got, token, want)
	}
}

func TestListRequestsActiveCursorSurvivesEndedRows(t *testing.T) {
	t.Parallel()
	const (
		queued   = sandrunv1.RequestState_REQUEST_STATE_QUEUED
		running  = sandrunv1.RequestState_REQUEST_STATE_RUNNING
		high     = sandrunv1.Priority_PRIORITY_HIGH
		normal   = sandrunv1.Priority_PRIORITY_NORMAL
		pageSize = 1
	)
	at := timestamppb.New(time.Unix(100, 0))
	// The seeded rows list in this order: a, b, c (equal priority and time,
	// so the request ID breaks the tie), d (lower priority) and e (no queue time).
	// The subtest for a boundary without a queue time adds f, which also has none.
	seed := func(t *testing.T) (*Server, string, sandrunv1connect.WorkServiceClient) {
		t.Helper()
		s := New()
		t.Cleanup(s.Close)
		org := s.AddOrganization("cursor").GetOrganizationId()
		for _, r := range []*sandrunv1.Request{
			{RequestId: "e", State: queued, Priority: normal},
			{RequestId: "d", State: queued, Priority: normal, QueuedAt: at},
			{RequestId: "c", State: queued, Priority: high, QueuedAt: at},
			{RequestId: "b", State: queued, Priority: high, QueuedAt: at},
			{RequestId: "a", State: queued, Priority: high, QueuedAt: at},
		} {
			r.OrganizationId = org
			r.RunnerProfileId = firstListProfile
			r.Kind = sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB
			s.AddRequest(r)
		}
		return s, org, sandrunv1connect.NewWorkServiceClient(http.DefaultClient, s.URL)
	}
	next := func(t *testing.T, client sandrunv1connect.WorkServiceClient, org, token string, states ...sandrunv1.RequestState) (string, string) {
		t.Helper()
		res, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
			OrganizationId: org, States: states, PageSize: pageSize, PageToken: token,
		}))
		if err != nil {
			t.Fatal(err)
		}
		rows := res.Msg.GetRequests()
		if len(rows) != 1 {
			t.Fatalf("got %d rows, want 1: %v", len(rows), rows)
		}
		return rows[0].GetRequestId(), res.Msg.GetNextPageToken()
	}
	cancel := func(t *testing.T, client sandrunv1connect.WorkServiceClient, org, id string) {
		t.Helper()
		if _, err := client.CancelRequest(t.Context(), listTestRequest(&sandrunv1.CancelRequestRequest{OrganizationId: org, RequestId: id})); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("unchanged list has no duplicates", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		var got []string
		token := ""
		for range 5 {
			var id string
			id, token = next(t, client, org, token)
			got = append(got, id)
		}
		if want := []string{"a", "b", "c", "d", "e"}; !slices.Equal(got, want) || token != "" {
			t.Fatalf("got %v and final token %q, want %v and no token", got, token, want)
		}
	})
	t.Run("first row ends between pages", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		id, token := next(t, client, org, "")
		if id != "a" || token == "" {
			t.Fatalf("page 1: got %q and token %q", id, token)
		}
		cancel(t, client, org, "a")
		if id, token = next(t, client, org, token); id != "b" || token == "" {
			t.Fatalf("page 2: got %q and token %q, want b", id, token)
		}
	})
	t.Run("equal priority and time tie-break by ID after the boundary ends", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		_, token := next(t, client, org, "")
		_, token = next(t, client, org, token) // b
		cancel(t, client, org, "b")
		cancel(t, client, org, "a")
		if id, _ := next(t, client, org, token); id != "c" {
			t.Fatalf("got %q, want c", id)
		}
	})
	t.Run("every earlier row ends and the boundary has no queue time", func(t *testing.T) {
		t.Parallel()
		s, org, client := seed(t)
		// f has no queue time either and sorts after e by request ID, so the
		// token issued for e is the one that encodes a missing queue time.
		s.AddRequest(&sandrunv1.Request{
			OrganizationId: org, RequestId: "f", State: queued, Priority: normal,
			RunnerProfileId: firstListProfile, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB,
		})
		var id, token string
		for range 5 { // a, b, c, d, e
			id, token = next(t, client, org, token)
		}
		if id != "e" || token == "" {
			t.Fatalf("boundary page: got %q and token %q, want e and a token", id, token)
		}
		if got, final := next(t, client, org, token); got != "f" || final != "" {
			t.Fatalf("while e is active: got %q and token %q, want f and no token", got, final)
		}
		for _, id := range []string{"a", "b", "c", "d", "e"} {
			cancel(t, client, org, id)
		}
		if got, final := next(t, client, org, token); got != "f" || final != "" {
			t.Fatalf("after canceling a through e: got %q and token %q, want f and no token", got, final)
		}
	})
	t.Run("a new request that sorts before the boundary is not returned again", func(t *testing.T) {
		t.Parallel()
		s, org, client := seed(t)
		_, token := next(t, client, org, "")
		s.AddRequest(&sandrunv1.Request{
			OrganizationId: org, RequestId: "0", State: queued, Priority: high, QueuedAt: at,
			RunnerProfileId: firstListProfile, Kind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB,
		})
		if id, _ := next(t, client, org, token); id != "b" {
			t.Fatalf("got %q, want b", id)
		}
	})
	t.Run("explicit open states use the sort-key token", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		_, token := next(t, client, org, "", queued, running)
		cancel(t, client, org, "a")
		if id, _ := next(t, client, org, token, queued, running); id != "b" {
			t.Fatalf("got %q, want b", id)
		}
	})
	t.Run("malformed tokens are invalid", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		for _, token := range []string{
			"!", "x", "-1",
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,2")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:x,,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,x,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,100,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,x:0,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,100:x,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,100:1000000000,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,100:-1,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,99999999999999:0,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,100:0,")),
			base64.RawURLEncoding.EncodeToString([]byte("q2:1,,")),
			base64.RawURLEncoding.EncodeToString([]byte("q1:1,2")),
			base64.RawURLEncoding.EncodeToString([]byte("q1:x,100000000000,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q1:1,x,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q1:1,100:0,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q1:1,99999999999999999999,a")),
			base64.RawURLEncoding.EncodeToString([]byte("q1:1,100000000000,")),
			base64.RawURLEncoding.EncodeToString([]byte("q1:1,,")),
		} {
			_, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{OrganizationId: org, PageToken: token}))
			assertInvalidListFilter(t, err, "invalid page token")
		}
	})
	t.Run("legacy q1 tokens resume after the same boundary", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		// The boundary is a (high priority, queued at 100 s): the first seeded
		// row. A legacy token carries the queue time as Unix nanoseconds.
		legacy := func(payload string) string {
			return base64.RawURLEncoding.EncodeToString([]byte(payload))
		}
		if id, _ := next(t, client, org, legacy("q1:"+strconv.Itoa(int(high))+",100000000000,a")); id != "b" {
			t.Fatalf("after a: got %q, want b", id)
		}
		// An empty queue time is the boundary of a request without one, so only
		// requests that sort after it remain: here none after e.
		res, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
			OrganizationId: org, PageSize: pageSize,
			PageToken: legacy("q1:" + strconv.Itoa(int(normal)) + ",,e"),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Msg.GetRequests()) != 0 || res.Msg.GetNextPageToken() != "" {
			t.Fatalf("after e: got %v and token %q, want no rows", res.Msg.GetRequests(), res.Msg.GetNextPageToken())
		}
	})
	t.Run("legacy q1 tokens are invalid for listings that include ended rows", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		token := base64.RawURLEncoding.EncodeToString([]byte("q1:" + strconv.Itoa(int(high)) + ",100000000000,a"))
		_, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
			OrganizationId: org, IncludeEnded: true, PageToken: token,
		}))
		assertInvalidListFilter(t, err, "invalid page token")
	})
	t.Run("sort-key tokens are invalid for listings that include ended rows", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		_, token := next(t, client, org, "")
		_, err := client.ListRequests(t.Context(), listTestRequest(&sandrunv1.ListRequestsRequest{
			OrganizationId: org, IncludeEnded: true, PageToken: token,
		}))
		assertInvalidListFilter(t, err, "invalid page token")
	})
	t.Run("numeric offset tokens still work", func(t *testing.T) {
		t.Parallel()
		_, org, client := seed(t)
		if id, _ := next(t, client, org, "2"); id != "c" {
			t.Fatalf("got %q, want c", id)
		}
	})
}
