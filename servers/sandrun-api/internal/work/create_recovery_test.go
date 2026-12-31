// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
)

func TestCreateReplayCutoff(t *testing.T) {
	t.Parallel()
	// The literals below come from the sandrun-api contract (idempotency keys are
	// kept 24h; a create replays only while the full default 15s RPC budget fits
	// before 23h after the stored creation time). They are deliberately
	// independent of the production constants so that changing either constant
	// fails this test instead of silently moving the asserted boundary.
	const (
		contractWindow  = 23 * time.Hour
		contractTimeout = 15 * time.Second
	)
	if createReplayWindow != contractWindow {
		t.Fatalf("createReplayWindow = %v, want %v", createReplayWindow, contractWindow)
	}
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	e := &Engine{svc: &api.Service{Now: func() time.Time { return now }}}
	if got := e.timing.createTimeout(); got != contractTimeout {
		t.Fatalf("default createTimeout() = %v, want %v", got, contractTimeout)
	}
	cutoff := now.Add(contractTimeout - contractWindow)
	for _, tc := range []struct {
		name       string
		createTime time.Time
		want       bool
	}{
		{name: "one microsecond before the cutoff", createTime: cutoff.Add(time.Microsecond), want: true},
		{name: "exactly at the cutoff", createTime: cutoff, want: false},
		{name: "one microsecond after the cutoff", createTime: cutoff.Add(-time.Microsecond), want: false},
		{name: "24 hours old", createTime: now.Add(-24 * time.Hour), want: false},
	} {
		if got := e.canReplayCreate(&Runner{CreateTime: tc.createTime}); got != tc.want {
			t.Errorf("%s: canReplayCreate = %v, want %v", tc.name, got, tc.want)
		}
	}
}

type sandboxPageClient struct {
	ownsandclient.Client
	list    func(string) (*ownsandv1.ListSandboxesResponse, error)
	ctxList func(context.Context, string) (*ownsandv1.ListSandboxesResponse, error)
}

func (c sandboxPageClient) ListSandboxPage(ctx context.Context, token string) (*ownsandv1.ListSandboxesResponse, error) {
	if c.ctxList != nil {
		return c.ctxList(ctx, token)
	}
	return c.list(token)
}

func TestFindCreatedSandbox(t *testing.T) {
	t.Parallel()
	r := &Runner{ID: "runner", OrganizationID: "org", ProfileID: "profile"}
	req := &ownsandv1.CreateSandboxRequest{
		Source: &ownsandv1.SandboxSource{
			Source: &ownsandv1.SandboxSource_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX},
		},
		IdleTtl: durationpb.New(10 * time.Minute),
		MaxTtl:  durationpb.New(time.Hour),
		Network: &ownsandv1.Network{Mode: ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND},
	}
	sb := &ownsandv1.Sandbox{
		SandboxId: "original", DeviceId: "device", Source: req.GetSource(),
		IdleTtl: req.GetIdleTtl(), MaxTtl: req.GetMaxTtl(), Network: req.GetNetwork(),
		State: ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE,
		Labels: map[string]string{
			ownsandclient.LabelRunnerID: r.ID, ownsandclient.LabelOrganizationID: r.OrganizationID,
			ownsandclient.LabelRunnerProfileID: r.ProfileID,
		},
	}
	queued := proto.CloneOf(sb)
	queued.State, queued.DeviceId = ownsandv1.SandboxState_SANDBOX_STATE_QUEUED, ""
	missingDevice := proto.CloneOf(sb)
	missingDevice.DeviceId = ""
	duplicate := proto.CloneOf(sb)
	duplicate.SandboxId = "duplicate"
	conflict := proto.CloneOf(sb)
	delete(conflict.Labels, ownsandclient.LabelRunnerProfileID)
	// The next two sandboxes match the runner by labels and state and differ
	// from the stored create request in exactly one field, so each one fails
	// only the matching proto.Equal comparison in findCreatedSandbox.
	sourceMismatch := proto.CloneOf(sb)
	sourceMismatch.Source = &ownsandv1.SandboxSource{
		Source: &ownsandv1.SandboxSource_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_WINDOWS},
	}
	resourcesMismatch := proto.CloneOf(sb)
	resourcesMismatch.Resources = &ownsandv1.Resources{VcpuCount: 2, MemoryMib: 2048, DiskGib: 20}
	// Each of the next sandboxes differs from the stored create request in
	// one setting that the runner needs.
	networkMismatch := proto.CloneOf(sb)
	networkMismatch.Network = &ownsandv1.Network{Mode: ownsandv1.NetworkMode_NETWORK_MODE_NONE}
	idleTTLMismatch := proto.CloneOf(sb)
	idleTTLMismatch.IdleTtl = durationpb.New(11 * time.Minute)
	maxTTLMismatch := proto.CloneOf(sb)
	maxTTLMismatch.MaxTtl = durationpb.New(2 * time.Hour)
	missingTTLs := proto.CloneOf(sb)
	missingTTLs.IdleTtl, missingTTLs.MaxTtl = nil, nil
	// An absent network message means outbound, so it matches an outbound
	// request.
	absentNetwork := proto.CloneOf(sb)
	absentNetwork.Network = nil
	ended := proto.CloneOf(sb)
	ended.State = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
	other := &ownsandv1.Sandbox{SandboxId: "other"}
	e := &Engine{svc: &api.Service{Now: time.Now}}
	for _, tc := range []struct {
		name           string
		first, second  *ownsandv1.Sandbox
		secondToken    string
		secondErr      error
		wantID         string
		wantUnresolved bool
	}{
		{name: "second page match", first: other, second: sb, wantID: "original"},
		{name: "queued without device", first: other, second: queued, wantID: "original"},
		{name: "missing assigned device", first: other, second: missingDevice, wantUnresolved: true},
		{name: "complete absence", first: other, second: other},
		{name: "ended match", first: other, second: ended},
		{name: "second page error", first: sb, secondErr: errors.New("list unavailable"), wantUnresolved: true},
		{name: "multiple matches", first: sb, second: duplicate, wantUnresolved: true},
		{name: "conflicting labels", first: other, second: conflict, wantUnresolved: true},
		{name: "conflicting source", first: other, second: sourceMismatch, wantUnresolved: true},
		{name: "conflicting resources", first: other, second: resourcesMismatch, wantUnresolved: true},
		{name: "conflicting network mode", first: other, second: networkMismatch, wantUnresolved: true},
		{name: "conflicting idle lifetime", first: other, second: idleTTLMismatch, wantUnresolved: true},
		{name: "conflicting maximum lifetime", first: other, second: maxTTLMismatch, wantUnresolved: true},
		{name: "missing lifetimes", first: other, second: missingTTLs, wantUnresolved: true},
		{name: "absent network means outbound", first: other, second: absentNetwork, wantID: "original"},
		{name: "repeated page token", first: sb, second: other, secondToken: "next", wantUnresolved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client := sandboxPageClient{list: func(token string) (*ownsandv1.ListSandboxesResponse, error) {
				switch token {
				case "":
					return &ownsandv1.ListSandboxesResponse{Sandboxes: []*ownsandv1.Sandbox{tc.first}, NextPageToken: "next"}, nil
				case "next":
					if tc.secondErr != nil {
						return nil, tc.secondErr
					}
					return &ownsandv1.ListSandboxesResponse{Sandboxes: []*ownsandv1.Sandbox{tc.second}, NextPageToken: tc.secondToken}, nil
				default:
					t.Fatalf("unexpected page token %q", token)
					return nil, nil
				}
			}}
			got, err := e.findCreatedSandbox(t.Context(), client, r, req)
			if got != nil && tc.wantUnresolved {
				t.Fatalf("sandbox = %v, want nil for an unresolved lookup", got)
			}
			if got.GetSandboxId() != tc.wantID || (err != nil) != tc.wantUnresolved {
				t.Fatalf("sandbox ID = %q, error = %v, want %q, unresolved = %t", got.GetSandboxId(), err, tc.wantID, tc.wantUnresolved)
			}
		})
	}
}

// TestFindCreatedSandboxWithoutMaxTTL matches a sandbox without a maximum
// lifetime to a stored request without one, and to no other lifetime.
func TestFindCreatedSandboxWithoutMaxTTL(t *testing.T) {
	t.Parallel()
	r := &Runner{ID: "runner", OrganizationID: "org", ProfileID: "profile"}
	req := &ownsandv1.CreateSandboxRequest{IdleTtl: durationpb.New(time.Hour)}
	for _, tc := range []struct {
		maxTTL  *durationpb.Duration
		matches bool
	}{{nil, true}, {durationpb.New(7 * 24 * time.Hour), false}} {
		sb := &ownsandv1.Sandbox{SandboxId: "original", DeviceId: "device", IdleTtl: req.GetIdleTtl(), MaxTtl: tc.maxTTL, State: ownsandv1.SandboxState_SANDBOX_STATE_RUNNING,
			Labels: map[string]string{ownsandclient.LabelRunnerID: r.ID, ownsandclient.LabelOrganizationID: r.OrganizationID, ownsandclient.LabelRunnerProfileID: r.ProfileID}}
		client := sandboxPageClient{list: func(string) (*ownsandv1.ListSandboxesResponse, error) {
			return &ownsandv1.ListSandboxesResponse{Sandboxes: []*ownsandv1.Sandbox{sb}}, nil
		}}
		got, err := (&Engine{svc: &api.Service{Now: time.Now}}).findCreatedSandbox(t.Context(), client, r, req)
		if matched := err == nil && got.GetSandboxId() == "original"; matched != tc.matches {
			t.Errorf("max_ttl %v: sandbox %v, error %v, want a match: %t", tc.maxTTL, got, err, tc.matches)
		}
	}
}

func TestCreateBillingBackoff(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	e := &Engine{svc: &api.Service{Now: func() time.Time { return now }}, timing: Timing{PassInterval: 15 * time.Second}}
	for failures, want := range map[int16]time.Duration{
		1: 15 * time.Second, 2: 30 * time.Second, 3: time.Minute, 5: 4 * time.Minute, 6: 5 * time.Minute, 63: 5 * time.Minute,
	} {
		if got := e.createBillingBackoff(failures); got != want {
			t.Errorf("backoff after %d rejections = %v, want %v", failures, got, want)
		}
	}
	if got := (&Engine{}).createBillingBackoff(1); got <= 0 {
		t.Errorf("backoff without a pass interval = %v, want a positive wait", got)
	}
	later, earlier := now.Add(time.Minute), now.Add(-time.Minute)
	for _, tc := range []struct {
		name       string
		retryAfter *time.Time
		want       time.Duration
	}{
		{name: "no rejection"},
		{name: "backoff running", retryAfter: &later, want: time.Minute},
		{name: "backoff over", retryAfter: &earlier},
	} {
		if got := e.createBillingWait(&Runner{createBillingRetryAfter: tc.retryAfter}); got != tc.want {
			t.Errorf("%s: wait = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestFindCreatedSandboxPageBudget checks that the RPC budget applies to each
// page and not to the whole listing.
func TestFindCreatedSandboxPageBudget(t *testing.T) {
	t.Parallel()
	r := &Runner{ID: "runner", OrganizationID: "org", ProfileID: "profile"}
	req := &ownsandv1.CreateSandboxRequest{Source: &ownsandv1.SandboxSource{
		Source: &ownsandv1.SandboxSource_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX},
	}}
	match := &ownsandv1.Sandbox{
		SandboxId: "original", DeviceId: "device", Source: req.GetSource(),
		State: ownsandv1.SandboxState_SANDBOX_STATE_UNREACHABLE,
		Labels: map[string]string{
			ownsandclient.LabelRunnerID: r.ID, ownsandclient.LabelOrganizationID: r.OrganizationID,
			ownsandclient.LabelRunnerProfileID: r.ProfileID,
		},
	}
	other := &ownsandv1.Sandbox{SandboxId: "other"}
	const (
		budget  = 10 * time.Second
		perPage = 4 * time.Second
		pages   = 6 // 24 seconds in total, above the budget
	)
	// slowClient serves pages that each take perPage unless the page's
	// context ends first. stallAt names a page that never answers.
	newClient := func(last *ownsandv1.Sandbox, stallAt int) sandboxPageClient {
		return sandboxPageClient{ctxList: func(ctx context.Context, token string) (*ownsandv1.ListSandboxesResponse, error) {
			n := 0
			if token != "" {
				n, _ = strconv.Atoi(token)
			}
			delay := perPage
			if n == stallAt {
				delay = time.Hour
			}
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			resp := &ownsandv1.ListSandboxesResponse{Sandboxes: []*ownsandv1.Sandbox{other}}
			if n == pages-1 {
				resp.Sandboxes = []*ownsandv1.Sandbox{last}
			} else {
				resp.NextPageToken = strconv.Itoa(n + 1)
			}
			return resp, nil
		}}
	}
	for _, tc := range []struct {
		name           string
		last           *ownsandv1.Sandbox
		stallAt        int
		wantID         string
		wantUnresolved bool
	}{
		{name: "match on the last page", last: match, stallAt: -1, wantID: "original"},
		{name: "complete absence", last: other, stallAt: -1},
		{name: "stalled page", last: match, stallAt: 3, wantUnresolved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := &Engine{svc: &api.Service{Now: time.Now}, timing: Timing{CreateTimeout: budget}}
				start := time.Now()
				got, err := e.findCreatedSandbox(t.Context(), newClient(tc.last, tc.stallAt), r, req)
				if got.GetSandboxId() != tc.wantID || (err != nil) != tc.wantUnresolved {
					t.Fatalf("sandbox ID = %q, error = %v, want %q, unresolved = %t", got.GetSandboxId(), err, tc.wantID, tc.wantUnresolved)
				}
				if tc.wantUnresolved && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("error = %v, want the page deadline", err)
				}
				if !tc.wantUnresolved && time.Since(start) <= budget {
					t.Fatalf("listing took %v, the test must exceed the %v budget", time.Since(start), budget)
				}
			})
		})
	}
}
