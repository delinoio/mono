// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

// newTestClient starts a fake server and returns a client with short
// delays and one organization.
func newTestClient(t *testing.T, cred string) (*Client, *sandruntest.Server, string) {
	t.Helper()
	srv := sandruntest.New()
	t.Cleanup(srv.Close)
	org := srv.AddOrganization("test").GetOrganizationId()
	if cred == "" {
		cred = srv.AccessToken
	}
	c, err := New(Options{BaseURL: srv.URL, APIKey: cred})
	if err != nil {
		t.Fatal(err)
	}
	// The retry budget is only a hang guard here. It bounds one write chunk and
	// the pause between read bytes, and a busy Windows runner needed more than
	// 2 seconds for one of them in CI. A test that must exhaust the budget sets
	// its own.
	c.timing = timing{backoffMin: 5 * time.Millisecond, backoffMax: 20 * time.Millisecond, retryBudget: 30 * time.Second, waitInterval: 5 * time.Millisecond}
	return c, srv, org
}

func TestNewValidatesOptions(t *testing.T) {
	t.Parallel()
	for _, base := range []string{"ftp://x", "https://x/path", "https://x?q", "https://u@x", "https://x#f"} {
		if _, err := New(Options{BaseURL: base, APIKey: "k"}); err == nil {
			t.Errorf("New(%q) accepted an invalid origin", base)
		}
	}
	if _, err := New(Options{}); !errors.Is(err, ErrNoCredential) {
		t.Errorf("New without credential: %v", err)
	}
	if _, err := New(Options{APIKey: "a", TokenSource: func(context.Context) (string, error) { return "b", nil }}); err == nil {
		t.Error("New accepted two credentials")
	}
	c, err := New(Options{APIKey: "k"})
	if err != nil {
		t.Fatalf("New with defaults: %v", err)
	}
	if got := c.BaseURL(); got != DefaultBaseURL {
		t.Errorf("default base URL = %q, want %q", got, DefaultBaseURL)
	}
}

func TestTokenSourceAndErrorMapping(t *testing.T) {
	t.Parallel()
	srv := sandruntest.New()
	defer srv.Close()
	calls := 0
	var logs bytes.Buffer
	c, err := New(Options{BaseURL: srv.URL, Logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})), TokenSource: func(context.Context) (string, error) {
		calls++
		return srv.AccessToken, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	_, err = c.Organizations().GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: "missing"}))
	if connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("code = %v, want not_found", connect.CodeOf(err))
	}
	if calls != 1 || srv.LastCredential() != sandruntest.CredentialAccessToken {
		t.Fatalf("token source calls %d, credential %v", calls, srv.LastCredential())
	}
	if strings.Contains(logs.String(), srv.AccessToken) || !strings.Contains(logs.String(), "not_found") {
		t.Fatalf("logs: %s", logs.String())
	}

	// A server message that echoes the token is redacted, and the code
	// and details stay.
	echo := connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("bad token %s", srv.AccessToken))
	detail, err := connect.NewErrorDetail(wrapperspb.String("benign detail"))
	if err != nil {
		t.Fatal(err)
	}
	echo.AddDetail(detail)
	srv.Fail("/delino.sandrun.v1.OrganizationService/ListOrganizations", echo)
	_, err = c.Organizations().ListOrganizations(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument || strings.Contains(err.Error(), srv.AccessToken) || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("redacted error: %v", err)
	}
	if !connect.IsWireError(err) {
		t.Fatal("the redacted error lost its wire flag")
	}
	var redacted *connect.Error
	if !errors.As(err, &redacted) || len(redacted.Details()) != 1 {
		t.Fatalf("redacted error details: %v", err)
	}
	value, err := redacted.Details()[0].Value()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := value.(*wrapperspb.StringValue); !ok || got.GetValue() != "benign detail" {
		t.Fatalf("redacted error detail = %T %v", value, value)
	}

	// A token source failure never reaches the server.
	failing, _ := New(Options{BaseURL: srv.URL, TokenSource: func(context.Context) (string, error) { return "", errors.New("signed out") }})
	if _, err := failing.Organizations().ListOrganizations(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{})); err == nil || !strings.Contains(err.Error(), "signed out") {
		t.Fatalf("token source error: %v", err)
	}
}

func TestAPIKeyOnlyOnDevSessionService(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, sandruntest.DefaultAPIKey)
	ctx := context.Background()
	_, err := c.Organizations().GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: org}))
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("code = %v, want permission_denied", connect.CodeOf(err))
	}
	if _, err := c.DevSessions().ListDevSessions(ctx, connect.NewRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: org})); err != nil {
		t.Fatal(err)
	}
	if srv.LastCredential() != sandruntest.CredentialAPIKey || !c.UsesAPIKey() {
		t.Fatal("the API key was not used")
	}
}

func TestIssuedPersonalAPIKey(t *testing.T) {
	t.Parallel()
	admin, srv, org := newTestClient(t, "")
	ctx := t.Context()
	issue := func(expiresAt *timestamppb.Timestamp) (*Client, string) {
		t.Helper()
		res, err := admin.APIKeys().CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{
			OrganizationId: org, Name: "dev session", ExpiresAt: expiresAt,
		}))
		if err != nil {
			t.Fatal(err)
		}
		client, err := New(Options{BaseURL: srv.URL, APIKey: res.Msg.GetSecret()})
		if err != nil {
			t.Fatal(err)
		}
		return client, res.Msg.GetApiKey().GetApiKeyId()
	}
	list := func(client *Client, orgID string) error {
		_, err := client.DevSessions().ListDevSessions(ctx, connect.NewRequest(&sandrunv1.ListDevSessionsRequest{OrganizationId: orgID}))
		return err
	}

	key, keyID := issue(nil)
	if err := list(key, org); err != nil {
		t.Fatalf("list with issued key: %v", err)
	}
	if srv.LastCredential() != sandruntest.CredentialAPIKey {
		t.Fatal("the issued key was not recorded as an API key")
	}
	_, err := key.Organizations().GetOrganization(ctx, connect.NewRequest(&sandrunv1.GetOrganizationRequest{OrganizationId: org}))
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("get organization with issued key: %v, want permission_denied", err)
	}
	otherOrg := srv.AddOrganization("other").GetOrganizationId()
	if err := list(key, otherOrg); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("list with issued key from another organization: %v, want not_found", err)
	}

	t.Run("stream in another organization", func(t *testing.T) {
		profile := srv.AddDevSessionProfile(otherOrg, "test", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
		session, err := admin.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{
			OrganizationId: otherOrg, RunnerProfileId: profile.GetRunnerProfileId(),
		}))
		if err != nil {
			t.Fatal(err)
		}
		read := func(client *Client) error {
			stream, err := client.DevSessions().ReadDevSessionFile(ctx, connect.NewRequest(&sandrunv1.ReadDevSessionFileRequest{
				OrganizationId: otherOrg, DevSessionId: session.Msg.GetDevSession().GetDevSessionId(),
			}))
			if err != nil {
				return err
			}
			defer stream.Close()
			stream.Receive()
			return stream.Err()
		}
		if err := read(admin); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("stream with access token and missing read ID: %v, want invalid_argument", err)
		}
		if err := read(key); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("stream with issued key from another organization: %v, want not_found", err)
		}
	})

	_, err = admin.APIKeys().RevokeApiKey(ctx, connect.NewRequest(&sandrunv1.RevokeApiKeyRequest{
		OrganizationId: org, ApiKeyId: keyID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := list(key, org); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("list with revoked key: %v, want unauthenticated", err)
	}

	now := time.Now()
	unexpired, _ := issue(timestamppb.New(now.Add(time.Hour)))
	if err := list(unexpired, org); err != nil {
		t.Fatalf("list with unexpired key: %v", err)
	}
	_, err = admin.APIKeys().CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{
		OrganizationId: org, Name: "dev session", ExpiresAt: timestamppb.New(now.Add(-time.Hour)),
	}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("create key with past expiry: %v, want invalid_argument", err)
	}

	unknown, err := New(Options{BaseURL: srv.URL, APIKey: "sandrun_secret-unknown"})
	if err != nil {
		t.Fatal(err)
	}
	if err := list(unknown, org); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("list with unknown key: %v, want unauthenticated", err)
	}
}

func TestPagination(t *testing.T) {
	t.Parallel()
	c, srv, first := newTestClient(t, "")
	wantIDs := []string{first}
	for i := range 119 {
		wantIDs = append(wantIDs, srv.AddOrganization(fmt.Sprintf("org-%d", i)).GetOrganizationId())
	}
	// The server lists organizations in ascending ID order.
	slices.Sort(wantIDs)
	orgs, err := Collect(c.AllOrganizations(context.Background(), &sandrunv1.ListOrganizationsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	var gotIDs []string
	for _, org := range orgs {
		gotIDs = append(gotIDs, org.GetOrganizationId())
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("organization IDs = %q, want %q", gotIDs, wantIDs)
	}
	if n := srv.Calls("/delino.sandrun.v1.OrganizationService/ListOrganizations"); n != 3 {
		t.Fatalf("ListOrganizations calls = %d, want 3", n)
	}
	// An early break stops paging.
	for range c.AllOrganizations(context.Background(), &sandrunv1.ListOrganizationsRequest{PageSize: 10}) {
		break
	}
	if n := srv.Calls("/delino.sandrun.v1.OrganizationService/ListOrganizations"); n != 4 {
		t.Fatalf("calls after break = %d, want 4", n)
	}
	// An error ends the iteration.
	srv.Fail("/delino.sandrun.v1.OrganizationService/ListOrganizations", nil, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	_, err = Collect(c.AllOrganizations(context.Background(), &sandrunv1.ListOrganizationsRequest{}))
	if connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("pagination error = %v", err)
	}
}

func TestPaginationConcurrentNilRequest(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	tokenCounts := make(map[string]int)
	handler := connect.NewUnaryHandler(sandrunv1connect.OrganizationServiceListOrganizationsProcedure,
		func(_ context.Context, req *connect.Request[sandrunv1.ListOrganizationsRequest]) (*connect.Response[sandrunv1.ListOrganizationsResponse], error) {
			token := req.Msg.GetPageToken()
			mu.Lock()
			tokenCounts[token]++
			mu.Unlock()

			var id, next string
			switch token {
			case "":
				id, next = "org-1", "next"
			case "next":
				id = "org-2"
			default:
				return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("unexpected page token %q", token))
			}
			return connect.NewResponse(&sandrunv1.ListOrganizationsResponse{
				Organizations: []*sandrunv1.Organization{{OrganizationId: id}},
				NextPageToken: next,
			}), nil
		})
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	client, err := New(Options{BaseURL: srv.URL, HTTPClient: srv.Client(), APIKey: sandruntest.DefaultAccessToken})
	if err != nil {
		t.Fatal(err)
	}

	seq := client.AllOrganizations(t.Context(), nil)
	start := make(chan struct{})
	var traversals sync.WaitGroup
	for i := range 2 {
		traversals.Go(func() {
			<-start
			orgs, err := Collect(seq)
			if err != nil {
				t.Errorf("traversal %d: Collect: %v", i, err)
				return
			}
			var gotIDs []string
			for _, org := range orgs {
				gotIDs = append(gotIDs, org.GetOrganizationId())
			}
			wantIDs := []string{"org-1", "org-2"}
			t.Logf("traversal %d: collected organization IDs = %q", i, gotIDs)
			if !slices.Equal(gotIDs, wantIDs) {
				t.Errorf("traversal %d: got %q, want %q", i, gotIDs, wantIDs)
			}
		})
	}
	close(start)
	traversals.Wait()

	mu.Lock()
	defer mu.Unlock()
	t.Logf("request counts by token = %v", tokenCounts)
	if len(tokenCounts) != 2 || tokenCounts[""] != 2 || tokenCounts["next"] != 2 {
		t.Errorf("request counts by token = %v, want two requests each for the empty token and next", tokenCounts)
	}
}

func TestFakePageSizeValidation(t *testing.T) {
	t.Parallel()
	c, srv, _ := newTestClient(t, "")
	for i := range 200 {
		srv.AddOrganization(fmt.Sprintf("org-%d", i))
	}
	ctx := t.Context()
	list := c.Organizations().ListOrganizations

	if _, err := list(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{PageSize: -1})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("negative page size: got %v, want invalid_argument", err)
	}
	if _, err := list(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{PageSize: 1, PageToken: "malformed"})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("malformed page token: got %v, want invalid_argument", err)
	}

	first, err := list(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(first.Msg.GetOrganizations()); got != 50 {
		t.Fatalf("default page size: got %d, want 50", got)
	}
	token := first.Msg.GetNextPageToken()
	if token == "" {
		t.Fatal("default page is missing a continuation token")
	}
	next, err := list(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{PageToken: token}))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(next.Msg.GetOrganizations()); got != 50 {
		t.Fatalf("next page size: got %d, want 50", got)
	}
	firstIDs := make(map[string]bool, 50)
	for _, org := range first.Msg.GetOrganizations() {
		firstIDs[org.GetOrganizationId()] = true
	}
	for _, org := range next.Msg.GetOrganizations() {
		if firstIDs[org.GetOrganizationId()] {
			t.Fatalf("next page repeated organization %q", org.GetOrganizationId())
		}
	}

	capped, err := list(ctx, connect.NewRequest(&sandrunv1.ListOrganizationsRequest{PageSize: 201}))
	if err != nil {
		t.Fatal(err)
	}
	if got := len(capped.Msg.GetOrganizations()); got != 200 {
		t.Fatalf("capped page size: got %d, want 200", got)
	}
}

func TestPaginationRepeatedStartingToken(t *testing.T) {
	t.Parallel()
	const loopError = "sandrun: the server returned the page token of an earlier page again"
	const pageSize = 10
	for _, tc := range []struct {
		name       string
		startToken string
		nextTokens map[string]string
		wantTokens []string
		wantIDs    []string
		wantError  string
	}{
		{
			name:       "continuation repeats after an empty starting token",
			startToken: "",
			nextTokens: map[string]string{"": "later", "later": "later"},
			wantTokens: []string{"", "later"},
			wantIDs:    []string{"org-0", "org-2"},
			wantError:  loopError,
		},
		{
			name:       "starting token repeats immediately",
			startToken: "resume",
			nextTokens: map[string]string{"resume": "resume"},
			wantTokens: []string{"resume"},
			wantIDs:    []string{"org-1"},
			wantError:  loopError,
		},
		{
			name:       "cycle returns to starting token",
			startToken: "resume",
			nextTokens: map[string]string{"resume": "later", "later": "resume"},
			wantTokens: []string{"resume", "later"},
			wantIDs:    []string{"org-1", "org-2"},
			wantError:  loopError,
		},
		{
			name:       "distinct continuation ends with empty token",
			startToken: "resume",
			nextTokens: map[string]string{"resume": "later", "later": ""},
			wantTokens: []string{"resume", "later"},
			wantIDs:    []string{"org-1", "org-2"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var tokens []string
			ids := map[string]string{"": "org-0", "resume": "org-1", "later": "org-2"}
			handler := connect.NewUnaryHandler(sandrunv1connect.OrganizationServiceListOrganizationsProcedure,
				func(_ context.Context, req *connect.Request[sandrunv1.ListOrganizationsRequest]) (*connect.Response[sandrunv1.ListOrganizationsResponse], error) {
					token := req.Msg.GetPageToken()
					if got := req.Msg.GetPageSize(); got != pageSize {
						t.Errorf("page size for token %q = %d, want %d", token, got, pageSize)
					}
					mu.Lock()
					// Keep the expected requests and the first excess token for diagnostics.
					if len(tokens) <= len(tc.wantTokens) {
						tokens = append(tokens, token)
					}
					exceededBudget := len(tokens) > len(tc.wantTokens)
					mu.Unlock()
					if exceededBudget {
						return nil, connect.NewError(connect.CodeResourceExhausted, fmt.Errorf("pagination fixture request budget exceeded at token %q", token))
					}
					next, ok := tc.nextTokens[token]
					if !ok {
						return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("unexpected page token %q", token))
					}
					return connect.NewResponse(&sandrunv1.ListOrganizationsResponse{
						Organizations: []*sandrunv1.Organization{{OrganizationId: ids[token]}},
						NextPageToken: next,
					}), nil
				})
			srv := httptest.NewTLSServer(handler)
			t.Cleanup(srv.Close)
			client, err := New(Options{BaseURL: srv.URL, HTTPClient: srv.Client(), APIKey: sandruntest.DefaultAccessToken})
			if err != nil {
				t.Fatal(err)
			}

			req := &sandrunv1.ListOrganizationsRequest{PageToken: tc.startToken, PageSize: pageSize}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			// Range over the whole sequence, not Collect, to count every yielded error.
			var gotIDs, gotErrors []string
			for org, err := range client.AllOrganizations(ctx, req) {
				if err != nil {
					gotErrors = append(gotErrors, err.Error())
					continue
				}
				gotIDs = append(gotIDs, org.GetOrganizationId())
			}
			mu.Lock()
			gotTokens := slices.Clone(tokens)
			mu.Unlock()
			t.Logf("requested tokens = %q, collected organization IDs = %q, errors = %q", gotTokens, gotIDs, gotErrors)
			if !slices.Equal(gotTokens, tc.wantTokens) {
				t.Errorf("requested tokens = %q, want %q", gotTokens, tc.wantTokens)
			}
			if !slices.Equal(gotIDs, tc.wantIDs) {
				t.Errorf("collected organization IDs = %q, want %q", gotIDs, tc.wantIDs)
			}
			var wantErrors []string
			if tc.wantError != "" {
				wantErrors = []string{tc.wantError}
			}
			if !slices.Equal(gotErrors, wantErrors) {
				t.Errorf("iteration errors = %q, want %q", gotErrors, wantErrors)
			}
			if req.GetPageToken() != tc.startToken {
				t.Errorf("caller request token = %q, want %q", req.GetPageToken(), tc.startToken)
			}
			if req.GetPageSize() != pageSize {
				t.Errorf("caller request page size = %d, want %d", req.GetPageSize(), pageSize)
			}
		})
	}
}

func TestWatchQueueReconnects(t *testing.T) {
	t.Parallel()
	const timeout = 5 * time.Second
	c, srv, org := newTestClient(t, "")
	srv.AddRequest(&sandrunv1.Request{RequestId: "r1", OrganizationId: org, State: sandrunv1.RequestState_REQUEST_STATE_QUEUED})
	srv.WatchEventLimit = 2 // the request and the snapshot end

	t.Run("clean_end", func(t *testing.T) {
		// This subtest changes the queue rows, so it has its own server.
		c, srv, org := newTestClient(t, "")
		addRequest := func(id string) {
			srv.AddRequest(&sandrunv1.Request{RequestId: id, OrganizationId: org, State: sandrunv1.RequestState_REQUEST_STATE_QUEUED})
		}
		addRequest("r1")
		srv.WatchEventLimit = 2 // the one open request and the snapshot end

		ctx, cancel := context.WithTimeout(t.Context(), timeout)
		defer cancel()
		stop := errors.New("stop after clean ends")
		want := []QueueEventKind{
			QueueEventRequest, QueueEventSnapshotComplete, QueueEventGap,
			QueueEventRequest, QueueEventSnapshotComplete, QueueEventGap,
			QueueEventRequest, QueueEventSnapshotComplete,
		}
		calls := srv.Calls(sandrunv1connect.WorkServiceWatchQueueProcedure)
		var kinds []QueueEventKind
		var ids []string
		err := c.WatchQueue(ctx, org, func(ev QueueEvent) error {
			kinds = append(kinds, ev.Kind)
			switch ev.Kind {
			case QueueEventRequest:
				ids = append(ids, ev.Request.GetRequestId())
			case QueueEventGap:
				if ev.Err != nil {
					t.Errorf("gap after a normal end has error %v", ev.Err)
				}
				// Each stream delivered its snapshot, so the backoff resets
				// and every delay is the initial one with jitter.
				if initial := c.timing.backoffMin; ev.RetryIn < initial-initial/5 || ev.RetryIn > initial {
					t.Errorf("gap RetryIn = %v, want [%v, %v]", ev.RetryIn, initial-initial/5, initial)
				}
				// Replace the open request, so that the next snapshot differs.
				last := ids[len(ids)-1]
				if _, err := c.Work().CancelRequest(ctx, connect.NewRequest(&sandrunv1.CancelRequestRequest{OrganizationId: org, RequestId: last})); err != nil {
					return fmt.Errorf("cancel request %q: %w", last, err)
				}
				addRequest(fmt.Sprintf("r%d", len(ids)+1))
			}
			if len(kinds) == len(want) {
				return stop
			}
			return nil
		})
		if err != stop {
			t.Fatalf("WatchQueue = %v, want the handler error", err)
		}
		if !slices.Equal(kinds, want) {
			t.Fatalf("events = %v, want %v", kinds, want)
		}
		if wantIDs := []string{"r1", "r2", "r3"}; !slices.Equal(ids, wantIDs) {
			t.Errorf("request IDs = %v, want %v", ids, wantIDs)
		}
		if got := srv.Calls(sandrunv1connect.WorkServiceWatchQueueProcedure) - calls; got != 3 {
			t.Errorf("WatchQueue RPCs = %d, want 3", got)
		}
	})

	t.Run("transient_error", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), timeout)
		defer cancel()
		stop := errors.New("stop after retry snapshot")
		srv.Fail(sandrunv1connect.WorkServiceWatchQueueProcedure, connect.NewError(connect.CodeUnavailable, errors.New("restart")))
		var kinds []QueueEventKind
		err := c.WatchQueue(ctx, org, func(ev QueueEvent) error {
			kinds = append(kinds, ev.Kind)
			switch ev.Kind {
			case QueueEventGap:
				if connect.CodeOf(ev.Err) != connect.CodeUnavailable {
					t.Errorf("gap error = %v, want code %v", ev.Err, connect.CodeUnavailable)
				}
			case QueueEventRequest:
				if id := ev.Request.GetRequestId(); id != "r1" {
					t.Errorf("request ID = %q, want r1", id)
				}
			case QueueEventSnapshotComplete:
				return stop
			}
			return nil
		})
		want := []QueueEventKind{QueueEventGap, QueueEventRequest, QueueEventSnapshotComplete}
		if !slices.Equal(kinds, want) {
			t.Errorf("events = %v, want %v", kinds, want)
		}
		if err != stop {
			t.Errorf("WatchQueue = %v, want the snapshot handler's sentinel error", err)
		}
	})

	t.Run("terminal_error", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), timeout)
		defer cancel()
		err := c.WatchQueue(ctx, "missing-org", func(QueueEvent) error { return nil })
		if connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("terminal watch error = %v, want code %v", err, connect.CodeNotFound)
		}
	})
}

func TestWatchQueueContextAtGapDispatch(t *testing.T) {
	t.Parallel()

	handlerErr := errors.New("stop at gap")
	for _, tc := range []struct {
		name      string
		reconnect func(t *testing.T, fixtureCtx, logCtx context.Context, cancel context.CancelFunc)
		wantErr   error
		wantKinds []QueueEventKind
	}{
		{
			name:      "canceled_in_logger",
			reconnect: func(_ *testing.T, _, _ context.Context, cancel context.CancelFunc) { cancel() },
			wantErr:   context.Canceled,
			wantKinds: []QueueEventKind{QueueEventSnapshotComplete},
		},
		{
			name: "deadline_in_logger",
			reconnect: func(t *testing.T, fixtureCtx, logCtx context.Context, _ context.CancelFunc) {
				if err := awaitReconnectLogDeadline(fixtureCtx, logCtx); err != nil {
					t.Error(err)
				}
			},
			wantErr:   context.DeadlineExceeded,
			wantKinds: []QueueEventKind{QueueEventSnapshotComplete},
		},
		{
			name:      "canceled_in_callback",
			reconnect: func(*testing.T, context.Context, context.Context, context.CancelFunc) {},
			wantErr:   handlerErr,
			wantKinds: []QueueEventKind{QueueEventSnapshotComplete, QueueEventGap},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := sandruntest.New()
			t.Cleanup(srv.Close)
			org := srv.AddOrganization("test").GetOrganizationId()
			srv.WatchEventLimit = 1 // The empty snapshot has only its completion marker.

			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			var reconnectLogs int
			logger := slog.New(watchReconnectLogHandler{
				Handler: slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}),
				onReconnect: func(logCtx context.Context) {
					reconnectLogs++
					if err := logCtx.Err(); err != nil {
						t.Errorf("context at reconnect log entry = %v, want active", err)
					}
					tc.reconnect(t, ctx, logCtx, cancel)
				},
			})
			client, err := New(Options{BaseURL: srv.URL, APIKey: srv.AccessToken, Logger: logger})
			if err != nil {
				t.Fatal(err)
			}

			var kinds []QueueEventKind
			err = client.WatchQueue(ctx, org, func(event QueueEvent) error {
				kinds = append(kinds, event.Kind)
				if event.Kind != QueueEventGap {
					return nil
				}
				if err := ctx.Err(); err != nil {
					t.Errorf("context at gap callback entry = %v, want active", err)
				}
				const initial = time.Second
				if event.Err != nil || event.RetryIn < initial-initial/5 || event.RetryIn > initial {
					t.Errorf("gap = {Err: %v, RetryIn: %v}, want a clean end and the initial backoff with jitter", event.Err, event.RetryIn)
				}
				cancel()
				return handlerErr
			})
			if err != tc.wantErr {
				t.Errorf("WatchQueue = %v, want exact error %v", err, tc.wantErr)
			}
			if !slices.Equal(kinds, tc.wantKinds) {
				t.Errorf("events = %v, want %v", kinds, tc.wantKinds)
			}
			if calls := srv.Calls(sandrunv1connect.WorkServiceWatchQueueProcedure); calls != 1 || reconnectLogs != 1 {
				t.Errorf("watch RPCs = %d, reconnect logs = %d, want one each", calls, reconnectLogs)
			}
		})
	}
}

// awaitReconnectLogDeadline waits for logCtx to reach its deadline. The wait
// also ends with fixtureCtx, so a logCtx without cancellation cannot stall the
// test until the package timeout.
func awaitReconnectLogDeadline(fixtureCtx, logCtx context.Context) error {
	select {
	case <-logCtx.Done():
	case <-fixtureCtx.Done():
	}
	if err := logCtx.Err(); !errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("reconnect log context error = %v, want %v by the fixture deadline", err, context.DeadlineExceeded)
	}
	return nil
}

type watchReconnectLogHandler struct {
	slog.Handler
	onReconnect func(context.Context)
}

func (h watchReconnectLogHandler) Handle(ctx context.Context, record slog.Record) error {
	if record.Message == "sandrun watch queue reconnects" {
		h.onReconnect(ctx)
	}
	return nil
}

func TestBackoffBounds(t *testing.T) {
	t.Parallel()
	const initial = time.Second
	const capped = 30 * time.Second
	b := backoff{min: initial, max: capped}
	nominalDelays := []time.Duration{
		initial,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		capped,
	}
	checkDelay := func(call string, got, nominal time.Duration) {
		t.Helper()
		lower := nominal - nominal/5
		if got < lower || got > nominal {
			t.Fatalf("%s: delay = %v, want [%v, %v]", call, got, lower, nominal)
		}
	}
	for i := range 10 {
		nominal := nominalDelays[min(i, len(nominalDelays)-1)]
		checkDelay(fmt.Sprintf("call %d", i+1), b.next(), nominal)
	}
	b.reset()
	checkDelay("after reset", b.next(), initial)
}

func TestWaitDevSession(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, "")
	prof := srv.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	srv.NewSessionState = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	srv.PromoteAfterGets = 3
	// Bound every create and wait so a regression in fake promotion or wait
	// state acceptance fails with the last observed state instead of polling
	// until the package test timeout.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	res, err := c.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: prof.GetRunnerProfileId()}))
	if err != nil {
		t.Fatal(err)
	}
	id := res.Msg.GetDevSession().GetDevSessionId()
	ds, err := c.WaitDevSession(ctx, WaitDevSessionParams{OrganizationID: org, DevSessionID: id})
	if err != nil || ds.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING {
		t.Fatalf("wait = %v %v (last state before expiry)", ds.GetState(), err)
	}

	// A terminal session ends the wait.
	srv.PromoteAfterGets = 0
	res, err = c.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: prof.GetRunnerProfileId()}))
	if err != nil {
		t.Fatal(err)
	}
	id = res.Msg.GetDevSession().GetDevSessionId()
	srv.SetSessionState(id, sandrunv1.RequestState_REQUEST_STATE_EXPIRED)
	ds, err = c.WaitDevSession(ctx, WaitDevSessionParams{OrganizationID: org, DevSessionID: id})
	if err != nil || ds.GetState() != sandrunv1.RequestState_REQUEST_STATE_EXPIRED {
		t.Fatalf("wait terminal = %v %v", ds.GetState(), err)
	}
	if !IsTerminalState(sandrunv1.RequestState_REQUEST_STATE_FAILED) || IsTerminalState(sandrunv1.RequestState_REQUEST_STATE_RUNNING) {
		t.Fatal("IsTerminalState")
	}
}

type waitDevSessionClientStub struct {
	sandrunv1connect.DevSessionServiceClient
	get func(context.Context) (*connect.Response[sandrunv1.GetDevSessionResponse], error)
}

func (s waitDevSessionClientStub) GetDevSession(ctx context.Context, _ *connect.Request[sandrunv1.GetDevSessionRequest]) (*connect.Response[sandrunv1.GetDevSessionResponse], error) {
	return s.get(ctx)
}

func TestWaitDevSessionDeadline(t *testing.T) {
	t.Parallel()
	const (
		sessionID = "session"
		queued    = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	)
	for _, tt := range []struct {
		name        string
		wantSession *sandrunv1.DevSession
	}{
		{"after successful poll", &sandrunv1.DevSession{DevSessionId: sessionID, State: queued}},
		{"during first poll", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()

				polls := 0
				c := &Client{devSessions: waitDevSessionClientStub{
					get: func(ctx context.Context) (*connect.Response[sandrunv1.GetDevSessionResponse], error) {
						polls++
						if polls > 1 {
							t.Fatalf("unexpected poll %d", polls)
						}
						if tt.wantSession == nil {
							<-ctx.Done()
							return nil, ctx.Err()
						}
						return connect.NewResponse(&sandrunv1.GetDevSessionResponse{
							DevSession: &sandrunv1.DevSession{DevSessionId: sessionID, State: queued},
						}), nil
					},
				}}
				session, err := c.WaitDevSession(ctx, WaitDevSessionParams{
					OrganizationID: "org",
					DevSessionID:   sessionID,
					Interval:       2 * time.Second,
				})
				if !errors.Is(err, context.DeadlineExceeded) || !proto.Equal(session, tt.wantSession) || polls != 1 {
					t.Errorf("wait = (%v, %v) after %d polls, want (%v, %v) after one poll",
						session, err, polls, tt.wantSession, context.DeadlineExceeded)
				}
				// The wait must end at the caller's deadline, not before it
				// and not after the poll interval. It can return before the
				// context timer publishes its error, so let that timer run.
				synctest.Wait()
				if elapsed := time.Since(start); ctx.Err() == nil || elapsed != time.Second {
					t.Errorf("wait returned after %v with context error %v, want after %v with an ended context", elapsed, ctx.Err(), time.Second)
				}
			})
		})
	}
}

// TestPauseAndResumeDevSession pauses and resumes a dev session with a personal
// API key, and waits through the queue of the resume.
func TestPauseAndResumeDevSession(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, sandruntest.DefaultAPIKey)
	srv.PauseSettleAfterGets = 2
	prof := srv.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	ctx := t.Context()
	created, err := c.DevSessions().CreateDevSession(ctx, connect.NewRequest(&sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: prof.GetRunnerProfileId()}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetDevSession().GetDevSessionId()
	if _, err := c.DevSessions().PauseDevSession(ctx, connect.NewRequest(&sandrunv1.PauseDevSessionRequest{OrganizationId: org, DevSessionId: id})); err != nil {
		t.Fatal(err)
	}
	for _, want := range []sandrunv1.RequestState{sandrunv1.RequestState_REQUEST_STATE_PAUSING, sandrunv1.RequestState_REQUEST_STATE_PAUSED} {
		got, err := c.DevSessions().GetDevSession(ctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: id}))
		if err != nil || got.Msg.GetDevSession().GetState() != want {
			t.Fatalf("session %v (%v), want %v", got, err, want)
		}
	}
	// PAUSED is not a final state: a wait goes on until its context ends.
	if IsTerminalState(sandrunv1.RequestState_REQUEST_STATE_PAUSED) {
		t.Fatal("PAUSED is terminal")
	}
	// The context ends during the tenth poll, so the wait saw nine PAUSED
	// replies and polled again. A time limit can end before the first reply.
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	upstream := c.devSessions
	polls := 0
	c.devSessions = waitDevSessionClientStub{DevSessionServiceClient: upstream, get: func(ctx context.Context) (*connect.Response[sandrunv1.GetDevSessionResponse], error) {
		if polls++; polls == 10 {
			cancel()
		}
		return upstream.GetDevSession(ctx, connect.NewRequest(&sandrunv1.GetDevSessionRequest{OrganizationId: org, DevSessionId: id}))
	}}
	if got, err := c.WaitDevSession(waitCtx, WaitDevSessionParams{OrganizationID: org, DevSessionID: id}); !errors.Is(err, context.Canceled) || got.GetState() != sandrunv1.RequestState_REQUEST_STATE_PAUSED {
		t.Fatalf("wait on a paused session: %v (%v)", got, err)
	}
	c.devSessions = upstream
	if _, err := c.DevSessions().ResumeDevSession(ctx, connect.NewRequest(&sandrunv1.ResumeDevSessionRequest{OrganizationId: org, DevSessionId: id})); err != nil {
		t.Fatal(err)
	}
	if got, err := c.WaitDevSession(ctx, WaitDevSessionParams{OrganizationID: org, DevSessionID: id}); err != nil || got.GetState() != sandrunv1.RequestState_REQUEST_STATE_RUNNING || got.GetPausedAt() == nil {
		t.Fatalf("wait for the resume: %v (%v)", got, err)
	}
}

func TestCreateDevSessionRetry(t *testing.T) {
	t.Parallel()
	c, srv, org := newTestClient(t, "")
	p := srv.AddDevSessionProfile(org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
	req := &sandrunv1.CreateDevSessionRequest{OrganizationId: org, RunnerProfileId: p.RunnerProfileId, Label: "first", ClientRequestId: "0193a000-0000-7000-8000-000000000001"}
	create := func() (*connect.Response[sandrunv1.CreateDevSessionResponse], error) {
		return c.DevSessions().CreateDevSession(t.Context(), connect.NewRequest(req))
	}
	first, err := create()
	if err != nil {
		t.Fatal(err)
	}
	req.ClientRequestId = strings.ToUpper(req.ClientRequestId)
	second, err := create()
	if err != nil || !proto.Equal(first.Msg, second.Msg) || len(srv.Sessions()) != 1 {
		t.Fatalf("replay = %v, %v", second, err)
	}
	req.Label = "another"
	if _, err := create(); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal(err)
	}
	req.ClientRequestId = "invalid"
	if _, err := create(); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatal(err)
	}
	req.ClientRequestId = ""
	if _, err := create(); err != nil || len(srv.Sessions()) != 2 {
		t.Fatal(err)
	}
}
