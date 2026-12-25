// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

const templateKeyRejection = "OwnSand rejected the organization's OwnSand API key"

func linuxDevProfile() *sandrunv1.RunnerProfile {
	return &sandrunv1.RunnerProfile{
		Name: "dev", WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, WorkspacePath: "/work",
		GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX},
		Resources: &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 32}, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(8 * time.Hour), MaxQueueWait: durationpb.New(30 * time.Minute),
	}
}

func wantTemplateError(t *testing.T, err error, code connect.Code, message string) {
	t.Helper()
	var got *connect.Error
	if !errors.As(err, &got) || got.Code() != code || got.Message() != message {
		t.Fatalf("template check: got %v, want %s: %s", err, code, message)
	}
}

func wantProfileLinkState(t *testing.T, admin *testenv.Clients, orgID string, state sandrunv1.OwnSandLinkState) {
	t.Helper()
	got, err := admin.OwnSandLink.GetOwnSandLink(context.Background(), connect.NewRequest(&sandrunv1.GetOwnSandLinkRequest{OrganizationId: orgID}))
	if err != nil || got.Msg.GetLink().GetState() != state {
		t.Fatalf("OwnSand link: got %v (%v), want %s", got, err, state)
	}
}

func TestRunnerProfileTemplateErrorsRevokedKey(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"create", "source", "guest_os"} {
		t.Run(action, func(t *testing.T) {
			w := newWorld(t)
			ctx := context.Background()
			admin := w.env.User(w.org.Admin)
			osOrg, templateID := api.NewID(), api.NewID()
			source := &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: templateID}
			key := ownsandKey('a')
			w.fake.AddOrg(osOrg, key)
			w.fake.SetTemplate(osOrg, templateID, ownsandv1.GuestOs_GUEST_OS_LINUX)
			if _, err := w.setLink(w.org.Admin, osOrg, key); err != nil {
				t.Fatal(err)
			}
			wantProfileLinkState(t, admin, w.org.ID, sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE)

			input := linuxDevProfile()
			create := func() (*connect.Response[sandrunv1.CreateRunnerProfileResponse], error) {
				return admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: input}))
			}
			if action == "create" {
				w.fake.RevokeKey(osOrg)
				input.Source = source
				_, err := create()
				wantTemplateError(t, err, connect.CodeFailedPrecondition, templateKeyRejection)
				wantProfileLinkState(t, admin, w.org.ID, sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID)
				list, err := admin.Profile.ListRunnerProfiles(ctx, connect.NewRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: w.org.ID}))
				if err != nil || len(list.Msg.GetProfiles()) != 0 {
					t.Fatalf("profiles after failed create: %v (%v)", list, err)
				}
				// An invalid link skips the check, even for an unknown template.
				input.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: api.NewID()}
				if _, err := create(); err != nil {
					t.Fatalf("template with invalid link: %v", err)
				}
				return
			}

			update := &sandrunv1.RunnerProfile{Source: source}
			if action == "guest_os" {
				// A guest_os-only update checks OwnSand when the stored source is a template.
				input.Source = source
				update = &sandrunv1.RunnerProfile{GuestOs: sandrunv1.GuestOs_GUEST_OS_MACOS}
			}
			created, err := create()
			if err != nil {
				t.Fatal(err)
			}
			before := created.Msg.GetProfile()
			id := before.GetRunnerProfileId()
			w.fake.RevokeKey(osOrg)
			_, err = admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
				OrganizationId: w.org.ID, RunnerProfileId: id, Profile: update, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{action}},
			}))
			wantTemplateError(t, err, connect.CodeFailedPrecondition, templateKeyRejection)
			wantProfileLinkState(t, admin, w.org.ID, sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_INVALID)
			got, err := admin.Profile.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: id}))
			if err != nil || !proto.Equal(got.Msg.GetProfile(), before) {
				t.Fatalf("profile after failed update: %v (%v), want %v", got, err, before)
			}
		})
	}
}

type templateErrorFactory struct {
	ownsandclient.Factory
	failures map[string]error
	// lookups scripts a lookup by template ID. It runs before failures and
	// its error is returned as is.
	lookups map[string]func(ctx context.Context) error
}

func (f templateErrorFactory) New(org, key string) (ownsandclient.Client, error) {
	client, err := f.Factory.New(org, key)
	if err != nil {
		return nil, err
	}
	return templateErrorClient{Client: client, failures: f.failures, lookups: f.lookups}, nil
}

type templateErrorClient struct {
	ownsandclient.Client
	failures map[string]error
	lookups  map[string]func(ctx context.Context) error
}

func (c templateErrorClient) TemplateGuestOS(ctx context.Context, id string) (ownsandv1.GuestOs, error) {
	if lookup := c.lookups[id]; lookup != nil {
		return 0, lookup(ctx)
	}
	if err := c.failures[id]; err != nil {
		return 0, err
	}
	return c.Client.TemplateGuestOS(ctx, id)
}

func TestRunnerProfileTemplateErrorsOwnSandCodes(t *testing.T) {
	t.Parallel()
	const detail = "scripted OwnSand detail"
	cases := []struct {
		upstream connect.Code
		want     connect.Code
		message  string
	}{
		{connect.CodePermissionDenied, connect.CodeFailedPrecondition, templateKeyRejection},
		{connect.CodeResourceExhausted, connect.CodeResourceExhausted, "OwnSand: " + detail},
		{connect.CodeInvalidArgument, connect.CodeInternal, "internal error"},
		{connect.CodeFailedPrecondition, connect.CodeInternal, "internal error"},
		{connect.CodeAborted, connect.CodeInternal, "internal error"},
		{connect.CodeInternal, connect.CodeInternal, "internal error"},
		{connect.CodeUnknown, connect.CodeInternal, "internal error"},
		{connect.CodeNotFound, connect.CodeInvalidArgument, "invalid source.ownsand_template_id: the linked OwnSand organization has no such template"},
		{connect.CodeUnavailable, connect.CodeUnavailable, "OwnSand is unavailable; try again"},
		{connect.CodeDeadlineExceeded, connect.CodeUnavailable, "OwnSand is unavailable; try again"},
	}
	fake := ownsandfake.New()
	factory := templateErrorFactory{Factory: fake, failures: make(map[string]error)}
	ids := make(map[connect.Code]string)
	for _, tc := range cases {
		id := api.NewID()
		ids[tc.upstream] = id
		factory.failures[id] = connect.NewWireError(tc.upstream, errors.New(detail))
	}
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: factory}, &layers.Layers{}))
	w := &world{env: env, org: env.NewOrg("alice")}
	ctx := context.Background()
	admin := env.User(w.org.Admin)
	osOrg, key := api.NewID(), ownsandKey('a')
	fake.AddOrg(osOrg, key)
	if _, err := w.setLink(w.org.Admin, osOrg, key); err != nil {
		t.Fatal(err)
	}
	for _, tc := range cases {
		t.Run(tc.upstream.String(), func(t *testing.T) {
			input := linuxDevProfile()
			input.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: ids[tc.upstream]}
			_, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: input}))
			wantTemplateError(t, err, tc.want, tc.message)
			wantProfileLinkState(t, admin, w.org.ID, sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE)
		})
	}
}

// TestRunnerProfileTemplateAbsenceClassification checks that profile create
// and update report invalid_argument only for a confirmed absence. A
// not_found that the client made without proof (the plain HTTP 404 of an
// intermediary) leaves the template state unknown, so it follows the rule for
// other OwnSand Connect errors and never says that the template is missing.
func TestRunnerProfileTemplateAbsenceClassification(t *testing.T) {
	t.Parallel()
	const missing = "invalid source.ownsand_template_id: the linked OwnSand organization has no such template"
	cases := []struct {
		name     string
		lookup   error
		wantCode connect.Code
		wantMsg  string
	}{
		{"wire not_found", connect.NewWireError(connect.CodeNotFound, errors.New("template not found")), connect.CodeInvalidArgument, missing},
		{"completed list without match", connect.NewError(connect.CodeNotFound, ownsandclient.ErrTemplateNotFound), connect.CodeInvalidArgument, missing},
		{"unconfirmed not_found", connect.NewError(connect.CodeNotFound, errors.New("404 from an intermediary")), connect.CodeInternal, "internal error"},
	}
	for _, tc := range cases {
		for _, action := range []string{"create", "update"} {
			t.Run(tc.name+"/"+action, func(t *testing.T) {
				t.Parallel()
				fake := ownsandfake.New()
				templateID := api.NewID()
				factory := templateErrorFactory{Factory: fake, failures: map[string]error{templateID: tc.lookup}}
				env := testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: factory}, &layers.Layers{}))
				w := &world{env: env, org: env.NewOrg("alice")}
				ctx := t.Context()
				admin := env.User(w.org.Admin)
				osOrg, key := api.NewID(), ownsandKey('a')
				fake.AddOrg(osOrg, key)
				if _, err := w.setLink(w.org.Admin, osOrg, key); err != nil {
					t.Fatal(err)
				}
				list := func() []*sandrunv1.RunnerProfile {
					got, err := admin.Profile.ListRunnerProfiles(ctx, connect.NewRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: w.org.ID}))
					if err != nil {
						t.Fatal(err)
					}
					return got.Msg.GetProfiles()
				}
				templateSource := &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: templateID}
				var err error
				switch action {
				case "create":
					input := linuxDevProfile()
					input.Source = templateSource
					_, err = admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: input}))
					wantTemplateError(t, err, tc.wantCode, tc.wantMsg)
					if got := list(); len(got) != 0 {
						t.Fatalf("profiles after rejected create = %v, want none", got)
					}
				case "update":
					created, createErr := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: linuxDevProfile()}))
					if createErr != nil {
						t.Fatal(createErr)
					}
					before := created.Msg.GetProfile()
					updateAction := sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_UPDATED
					auditBefore := countAudit(t, env, w.org.ID, updateAction)
					_, err = admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
						OrganizationId: w.org.ID, RunnerProfileId: before.GetRunnerProfileId(),
						Profile: &sandrunv1.RunnerProfile{Source: templateSource}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"source"}},
					}))
					wantTemplateError(t, err, tc.wantCode, tc.wantMsg)
					got := list()
					if len(got) != 1 || !proto.Equal(got[0], before) {
						t.Fatalf("profiles after rejected update = %v, want [%v]", got, before)
					}
					if n := countAudit(t, env, w.org.ID, updateAction); n != auditBefore {
						t.Fatalf("profile update audit count = %d, want %d", n, auditBefore)
					}
				}
				wantProfileLinkState(t, admin, w.org.ID, sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE)
			})
		}
	}
}

// TestRunnerProfileTemplateLookupDeadline checks who owns an expired
// deadline during the OwnSand template lookup. A deadline of the caller's own
// request is the caller's deadline_exceeded status. A provider deadline while
// the request is still live stays unavailable.
func TestRunnerProfileTemplateLookupDeadline(t *testing.T) {
	t.Parallel()
	const callerTimeoutMs = "2000"
	// The client timeout must stay longer than the caller's two-second
	// deadline, so that a regression that loses the deadline fails on the
	// client timeout and the deadline cases still see the header's deadline.
	const templateClientTimeout = 10 * time.Second
	cases := []struct {
		name string
		// lookup scripts the OwnSand lookup. entered is closed when it starts.
		// release is closed at the fixture cleanup and ends a lookup that
		// outlives the request context.
		lookup   func(entered chan<- struct{}, release <-chan struct{}) func(ctx context.Context) error
		wantCode connect.Code
		wantMsg  string
	}{
		{
			// The lookup holds until the Connect-Timeout-Ms deadline ends the
			// request context, as the SDK does when the caller's deadline
			// expires, and then reports it as a Connect deadline_exceeded
			// error.
			name: "caller deadline",
			lookup: func(entered chan<- struct{}, release <-chan struct{}) func(ctx context.Context) error {
				return func(ctx context.Context) error {
					close(entered)
					select {
					case <-ctx.Done():
						return connect.NewError(connect.CodeDeadlineExceeded, ctx.Err())
					case <-release:
						return connect.NewError(connect.CodeAborted, errors.New("the fixture released the lookup before the deadline ended the request"))
					}
				}
			},
			wantCode: connect.CodeDeadlineExceeded,
			wantMsg:  "request deadline exceeded",
		},
		{
			// OwnSand reports its own deadline while the request context is
			// still live.
			name: "provider deadline with live request",
			lookup: func(entered chan<- struct{}, _ <-chan struct{}) func(ctx context.Context) error {
				return func(ctx context.Context) error {
					close(entered)
					if err := ctx.Err(); err != nil {
						return err
					}
					return connect.NewWireError(connect.CodeDeadlineExceeded, errors.New("upstream deadline"))
				}
			},
			wantCode: connect.CodeUnavailable,
			wantMsg:  "OwnSand is unavailable; try again",
		},
	}
	for _, tc := range cases {
		for _, action := range []string{"create", "update"} {
			t.Run(tc.name+"/"+action, func(t *testing.T) {
				t.Parallel()
				fake := ownsandfake.New()
				factory := templateErrorFactory{Factory: fake, lookups: make(map[string]func(ctx context.Context) error)}
				env := testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: factory}, &layers.Layers{}))
				w := &world{env: env, org: env.NewOrg("alice")}
				// The client timeout is the fixture's own bound. It is longer than
				// the Connect-Timeout-Ms header, and the request context carries no
				// deadline, so the header is the only deadline the handler sees.
				admin := env.BearerWithTimeout(testenv.UserTokenPrefix+w.org.Admin, templateClientTimeout)
				osOrg, key := api.NewID(), ownsandKey('a')
				fake.AddOrg(osOrg, key)
				if _, err := w.setLink(w.org.Admin, osOrg, key); err != nil {
					t.Fatal(err)
				}
				templateID := api.NewID()
				entered := make(chan struct{})
				release := releaseOnCleanup(t)
				factory.lookups[templateID] = tc.lookup(entered, release)

				ctx := t.Context()
				templateSource := &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: templateID}
				var err error
				switch action {
				case "create":
					input := linuxDevProfile()
					input.Source = templateSource
					req := connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: input})
					req.Header().Set("Connect-Timeout-Ms", callerTimeoutMs)
					_, err = admin.Profile.CreateRunnerProfile(ctx, req)
				case "update":
					created, createErr := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: linuxDevProfile()}))
					if createErr != nil {
						t.Fatal(createErr)
					}
					req := connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
						OrganizationId: w.org.ID, RunnerProfileId: created.Msg.GetProfile().GetRunnerProfileId(),
						Profile: &sandrunv1.RunnerProfile{Source: templateSource}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"source"}},
					})
					req.Header().Set("Connect-Timeout-Ms", callerTimeoutMs)
					_, err = admin.Profile.UpdateRunnerProfile(ctx, req)
				}
				select {
				case <-entered:
				default:
					t.Fatalf("%s: the template lookup never ran (error %v)", action, err)
				}
				wantTemplateError(t, err, tc.wantCode, tc.wantMsg)
				wantProfileLinkState(t, admin, w.org.ID, sandrunv1.OwnSandLinkState_OWN_SAND_LINK_STATE_ACTIVE)
			})
		}
	}
}

// TestRunnerProfileTemplateLookupStallBounded injects the failure that the
// deadline fixture guards against: a lookup that waits on a context that never
// ends, as when the caller's deadline does not reach the handler. The client
// timeout must end the call, and the shutdown must finish once the fixture
// releases the lookup.
func TestRunnerProfileTemplateLookupStallBounded(t *testing.T) {
	t.Parallel()
	const (
		clientTimeout  = time.Second
		shutdownBudget = 5 * time.Second
	)
	fake := ownsandfake.New()
	factory := templateErrorFactory{Factory: fake, lookups: make(map[string]func(ctx context.Context) error)}
	env := testenv.New(t, testenv.WithLayerOptions(layers.Options{OwnSand: factory}, &layers.Layers{}))
	w := &world{env: env, org: env.NewOrg("alice")}
	admin := env.BearerWithTimeout(testenv.UserTokenPrefix+w.org.Admin, clientTimeout)
	osOrg, key := api.NewID(), ownsandKey('a')
	fake.AddOrg(osOrg, key)
	if _, err := w.setLink(w.org.Admin, osOrg, key); err != nil {
		t.Fatal(err)
	}
	templateID := api.NewID()
	entered := make(chan struct{})
	release := make(chan struct{})
	releaseLookup := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseLookup)
	factory.lookups[templateID] = func(context.Context) error {
		close(entered)
		<-release // ignores the request context, like a lookup that never sees a deadline
		return connect.NewError(connect.CodeAborted, errors.New("released"))
	}

	input := linuxDevProfile()
	input.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: templateID}
	start := time.Now()
	_, err := admin.Profile.CreateRunnerProfile(t.Context(), connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: input}))
	elapsed := time.Since(start)
	select {
	case <-entered:
	default:
		t.Fatalf("the template lookup never ran (error %v)", err)
	}
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("create with a stalled lookup: got %v, want the client timeout", err)
	}
	if elapsed < clientTimeout || elapsed > shutdownBudget {
		t.Fatalf("the client timeout fired after %v, want about %v", elapsed, clientTimeout)
	}

	releaseLookup()
	start = time.Now()
	env.Stop()
	if elapsed := time.Since(start); elapsed > shutdownBudget {
		t.Fatalf("shutdown took %v after the release, want at most %v", elapsed, shutdownBudget)
	}
}

// releaseOnCleanup returns a channel that the test cleanup closes. Call it
// after the test creates its environment: cleanups run in reverse order, so the
// channel is closed before the environment closes the server, which waits for
// its active handlers.
func releaseOnCleanup(t *testing.T) <-chan struct{} {
	t.Helper()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	return release
}

func TestRunnerProfiles(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	admin := w.env.User(w.org.Admin)
	base := func() *sandrunv1.RunnerProfile {
		return &sandrunv1.RunnerProfile{
			Name: "mac-dev", WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, WorkspacePath: "/work",
			GuestOs: sandrunv1.GuestOs_GUEST_OS_MACOS, Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_MACOS},
			Resources: &sandrunv1.Resources{VcpuCount: 4, MemoryMib: 8192, DiskGib: 64}, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
			IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(8 * time.Hour), MaxQueueWait: durationpb.New(30 * time.Minute), WarmCount: 1,
		}
	}
	resp, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: base()}))
	if err != nil {
		t.Fatal(err)
	}
	p := resp.Msg.GetProfile()
	if p.GetPriority() != sandrunv1.Priority_PRIORITY_NORMAL || p.GetGithubLabel() != "" || p.GetRunnerProfileId() == "" || p.GetBaseImage() != sandrunv1.GuestOs_GUEST_OS_MACOS {
		t.Fatalf("profile %v", p)
	}
	_, err = admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: base()}))
	wantCode(t, "duplicate name", err, connect.CodeAlreadyExists)
	gh := base()
	gh.Name, gh.WorkloadKind, gh.WorkspacePath = "mac-ci", sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB, ""
	ghResp, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: gh}))
	if err != nil || ghResp.Msg.GetProfile().GetPriority() != sandrunv1.Priority_PRIORITY_HIGH || ghResp.Msg.GetProfile().GetGithubLabel() != "sandrun-mac-ci" {
		t.Fatalf("github profile %v %v", ghResp, err)
	}
	_, err = w.env.User(w.org.Member).Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: base()}))
	wantCode(t, "member creates", err, connect.CodePermissionDenied)
	agent := base()
	agent.Name, agent.WorkloadKind, agent.WorkspacePath, agent.AgentIntegrationId = "agent", sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION, "", api.NewID()
	_, err = admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: agent}))
	wantCode(t, "unknown integration", err, connect.CodeNotFound)

	// List with a kind filter; members read.
	list, err := w.env.User(w.org.Member).Profile.ListRunnerProfiles(ctx, connect.NewRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: w.org.ID, WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION}))
	if err != nil || len(list.Msg.GetProfiles()) != 1 || list.Msg.GetProfiles()[0].GetRunnerProfileId() != p.GetRunnerProfileId() {
		t.Fatalf("list %v %v", list, err)
	}
	all, err := w.env.User(w.org.Member).Profile.ListRunnerProfiles(ctx, connect.NewRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: w.org.ID,
		WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_UNSPECIFIED}))
	if err != nil || len(all.Msg.GetProfiles()) != 2 {
		t.Fatalf("unfiltered profiles %v %v", all, err)
	}

	// Update: kind and integration cannot change.
	id := p.GetRunnerProfileId()
	upd := func(profile *sandrunv1.RunnerProfile, paths ...string) (*sandrunv1.RunnerProfile, error) {
		r, err := admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: id,
			Profile: profile, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}}))
		if err != nil {
			return nil, err
		}
		return r.Msg.GetProfile(), nil
	}
	_, err = upd(&sandrunv1.RunnerProfile{WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB}, "workload_kind")
	wantCode(t, "change kind", err, connect.CodeInvalidArgument)
	_, err = upd(&sandrunv1.RunnerProfile{}, "agent_integration_id")
	wantCode(t, "change integration", err, connect.CodeInvalidArgument)
	_, err = upd(&sandrunv1.RunnerProfile{GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX}, "guest_os")
	wantCode(t, "guest OS without a matching source", err, connect.CodeInvalidArgument)
	np, err := upd(&sandrunv1.RunnerProfile{GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, WorkspacePath: "/work", Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX},
		Priority: sandrunv1.Priority_PRIORITY_LOW}, "guest_os", "workspace_path", "source", "priority")
	if err != nil || np.GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_LINUX || np.GetPriority() != sandrunv1.Priority_PRIORITY_LOW || np.GetWarmCount() != 1 {
		t.Fatalf("update %v %v", np, err)
	}

	// Template sources: without a link, any template ID is accepted; with a
	// link, OwnSand checks it.
	tmplOK, tmplMac := api.NewID(), api.NewID()
	_, err = upd(&sandrunv1.RunnerProfile{Source: &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: tmplMac}}, "source")
	if err != nil {
		t.Fatalf("template without link: %v", err)
	}
	osOrg := api.NewID()
	w.fake.AddOrg(osOrg, ownsandKey('a'))
	w.fake.SetTemplate(osOrg, tmplOK, ownsandv1.GuestOs_GUEST_OS_LINUX)
	w.fake.SetTemplate(osOrg, tmplMac, ownsandv1.GuestOs_GUEST_OS_MACOS)
	if _, err := w.setLink(w.org.Admin, osOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}
	_, err = upd(&sandrunv1.RunnerProfile{Source: &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: api.NewID()}}, "source")
	wantCode(t, "unknown template", err, connect.CodeInvalidArgument)
	_, err = upd(&sandrunv1.RunnerProfile{GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX}, "guest_os")
	wantCode(t, "template of another guest OS", err, connect.CodeInvalidArgument)
	if _, err := upd(&sandrunv1.RunnerProfile{Source: &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: tmplOK}}, "source"); err != nil {
		t.Fatalf("template of the guest OS: %v", err)
	}

	// Personal API keys are rejected.
	_, secret := w.env.NewAPIKey(w.org.ID, w.org.Owner)
	_, err = w.env.Bearer(secret).Profile.ListRunnerProfiles(ctx, connect.NewRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: w.org.ID}))
	wantCode(t, "personal API key", err, connect.CodePermissionDenied)
	_, err = w.env.User("outsider").Profile.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: id}))
	wantCode(t, "outsider", err, connect.CodeNotFound)
	other := w.env.NewOrg("bob")
	_, err = w.env.User("bob").Profile.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: other.ID, RunnerProfileId: id}))
	wantCode(t, "profile of another organization", err, connect.CodeNotFound)

	if _, err := admin.Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: id})); err != nil {
		t.Fatal(err)
	}
	_, err = admin.Profile.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: id}))
	wantCode(t, "deleted profile", err, connect.CodeNotFound)
	if countAudit(t, w.env, w.org.ID, sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_CREATED) != 2 ||
		countAudit(t, w.env, w.org.ID, sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_UPDATED) != 3 ||
		countAudit(t, w.env, w.org.ID, sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_DELETED) != 1 {
		t.Fatal("audit events")
	}
}

func TestRunnerProfileRejectsWindowsBaseImage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := t.Context()
	admin := w.env.User(w.org.Admin).Profile
	orgID := w.org.ID
	linux := linuxDevProfile()
	windows := proto.CloneOf(linux)
	windows.GuestOs = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	windows.Source = &sandrunv1.RunnerProfile_BaseImage{BaseImage: windows.GuestOs}
	windows.WorkspacePath = `C:\work`
	windows.WarmCount = 1

	create := func(p *sandrunv1.RunnerProfile) (*connect.Response[sandrunv1.CreateRunnerProfileResponse], error) {
		return admin.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: orgID, Profile: p}))
	}
	assertRejected := func(err error) {
		t.Helper()
		const message = "invalid guest_os: WINDOWS runner profiles are not supported yet: OwnSand Windows guests require NONE networking, but SandRun requires OUTBOUND. Select LINUX or MACOS and a matching source."
		var got *connect.Error
		if !errors.As(err, &got) || got.Code() != connect.CodeInvalidArgument || got.Message() != message {
			t.Fatalf("got %v, want invalid_argument: %s", err, message)
		}
	}
	_, err := create(windows)
	assertRejected(err)
	created, err := create(linux)
	if err != nil {
		t.Fatalf("create Linux profile with the same name: %v", err)
	}
	before := created.Msg.GetProfile()
	id := before.GetRunnerProfileId()
	update := func(p *sandrunv1.RunnerProfile) (*connect.Response[sandrunv1.UpdateRunnerProfileResponse], error) {
		return admin.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
			OrganizationId: orgID, RunnerProfileId: id, Profile: p,
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"guest_os", "base_image", "workspace_path", "warm_count"}},
		}))
	}
	_, err = update(windows)
	assertRejected(err)
	stored, err := admin.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: orgID, RunnerProfileId: id}))
	if err != nil || !proto.Equal(stored.Msg.GetProfile(), before) {
		t.Fatalf("profile after rejected update: %v (%v), want %v", stored, err, before)
	}
	// An administrator can repair a previously persisted Windows base-image profile.
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runner_profiles SET guest_os = $2, base_image = $2, workspace_path = $3 WHERE runner_profile_id = $1",
		id, int16(windows.GuestOs), windows.WorkspacePath); err != nil {
		t.Fatal(err)
	}
	repaired, err := update(linux)
	if err != nil {
		t.Fatalf("repair Windows base-image profile: %v", err)
	}
	// The repair must replace the guest OS, the image source and the workspace
	// path together, in the response and in what is stored afterwards.
	got := repaired.Msg.GetProfile()
	if got.GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_LINUX ||
		got.GetBaseImage() != linux.GetBaseImage() ||
		got.GetWorkspacePath() != linux.GetWorkspacePath() {
		t.Fatalf("repaired profile: guest_os %v, base_image %v, workspace_path %q; want %v, %v, %q",
			got.GetGuestOs(), got.GetBaseImage(), got.GetWorkspacePath(),
			sandrunv1.GuestOs_GUEST_OS_LINUX, linux.GetBaseImage(), linux.GetWorkspacePath())
	}
	readBack, err := admin.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: orgID, RunnerProfileId: id}))
	if err != nil || !proto.Equal(readBack.Msg.GetProfile(), got) {
		t.Fatalf("profile after repair: %v (%v), want %v", readBack, err, got)
	}
	if countAudit(t, w.env, orgID, sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_CREATED) != 1 ||
		countAudit(t, w.env, orgID, sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_UPDATED) != 1 {
		t.Fatal("rejected saves must not record audit events")
	}
}

// TestRunnerProfileWindowsGuestRejectedBeforeOtherChecks covers the order of
// the checks: an unsupported guest OS is reported before any other field or
// integration error, on create and on update of a legacy WINDOWS profile.
func TestRunnerProfileWindowsGuestRejectedBeforeOtherChecks(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := t.Context()
	admin := w.env.User(w.org.Admin).Profile
	orgID := w.org.ID
	const guestMessage = "invalid guest_os: WINDOWS runner profiles are not supported yet: OwnSand Windows guests require NONE networking, but SandRun requires OUTBOUND. Select LINUX or MACOS and a matching source."
	wantMessage := func(err error, message string) {
		t.Helper()
		var got *connect.Error
		if !errors.As(err, &got) || got.Code() != connect.CodeInvalidArgument || got.Message() != message {
			t.Fatalf("got %v, want invalid_argument: %s", err, message)
		}
	}
	rows := func() (profiles int) {
		t.Helper()
		if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM runner_profiles WHERE organization_id = $1", orgID).Scan(&profiles); err != nil {
			t.Fatal(err)
		}
		return profiles
	}
	audits := func() [2]int {
		t.Helper()
		return [2]int{
			countAudit(t, w.env, orgID, sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_CREATED),
			countAudit(t, w.env, orgID, sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_UPDATED),
		}
	}
	create := func(p *sandrunv1.RunnerProfile) error {
		_, err := admin.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: orgID, Profile: p}))
		return err
	}

	linux := linuxDevProfile()
	windows := proto.CloneOf(linux)
	windows.GuestOs = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	windows.Source = &sandrunv1.RunnerProfile_BaseImage{BaseImage: windows.GuestOs}
	windows.WorkspacePath = `C:\work`

	noIdleTTL := proto.CloneOf(windows)
	noIdleTTL.IdleTtl = nil
	badName := proto.CloneOf(windows)
	badName.Name = "Not Kebab"
	missingIntegration := proto.CloneOf(windows)
	missingIntegration.Name = "agent"
	missingIntegration.WorkloadKind = sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION
	missingIntegration.AgentIntegrationId = api.NewID()
	missingIntegration.WorkspacePath = ""
	for name, p := range map[string]*sandrunv1.RunnerProfile{
		"valid":               windows,
		"missing idle_ttl":    noIdleTTL,
		"invalid name":        badName,
		"missing integration": missingIntegration,
	} {
		if err := create(p); err == nil {
			t.Fatalf("create %s Windows profile succeeded", name)
		} else {
			wantMessage(err, guestMessage)
		}
	}
	// A supported guest OS reaches the ordinary validation.
	noIdleTTLLinux := proto.CloneOf(linux)
	noIdleTTLLinux.IdleTtl = nil
	wantMessage(create(noIdleTTLLinux), "invalid idle_ttl: is required")
	badNameLinux := proto.CloneOf(linux)
	badNameLinux.Name = "Not Kebab"
	wantMessage(create(badNameLinux), "invalid name: must be lowercase kebab-case, 1 to 40 characters")
	if rows() != 0 || audits() != [2]int{} {
		t.Fatal("rejected creates must not write a profile or an audit event")
	}

	created, err := admin.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: orgID, Profile: linux}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetProfile().GetRunnerProfileId()
	// Persist a legacy Windows profile, which a production API can no longer create.
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runner_profiles SET guest_os = $2, base_image = $2, workspace_path = $3 WHERE runner_profile_id = $1",
		id, int16(windows.GuestOs), windows.WorkspacePath); err != nil {
		t.Fatal(err)
	}
	get := func() *sandrunv1.RunnerProfile {
		t.Helper()
		got, err := admin.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: orgID, RunnerProfileId: id}))
		if err != nil {
			t.Fatal(err)
		}
		return got.Msg.GetProfile()
	}
	before, auditsBefore := get(), audits()
	update := func(p *sandrunv1.RunnerProfile, paths ...string) error {
		_, err := admin.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
			OrganizationId: orgID, RunnerProfileId: id, Profile: p, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths},
		}))
		return err
	}
	// The mask does not name guest_os, so the stored WINDOWS guest stays in
	// effect even though the request carries LINUX.
	renamed := proto.CloneOf(linux)
	renamed.Name = "Not Kebab"
	wantMessage(update(renamed, "name"), guestMessage)
	wantMessage(update(noIdleTTLLinux, "idle_ttl"), guestMessage)
	wantMessage(update(noIdleTTL, "guest_os", "idle_ttl"), guestMessage)
	wantMessage(update(noIdleTTL, "idle_ttl", "guest_os"), guestMessage)
	wantMessage(update(windows, "guest_os", "base_image", "workspace_path"), guestMessage)
	// A mask that sets a supported guest OS reaches the ordinary validation.
	noIdleTTLLinux.GuestOs = sandrunv1.GuestOs_GUEST_OS_LINUX
	wantMessage(update(noIdleTTLLinux, "guest_os", "idle_ttl"), "invalid idle_ttl: is required")
	if !proto.Equal(get(), before) || audits() != auditsBefore {
		t.Fatal("rejected updates must not change the profile or record an audit event")
	}
	// An administrator can still repair the profile by setting a Linux guest.
	repaired := proto.CloneOf(linux)
	if err := update(repaired, "guest_os", "base_image", "workspace_path"); err != nil {
		t.Fatalf("repair Windows profile: %v", err)
	}
	if got := get(); got.GetGuestOs() != sandrunv1.GuestOs_GUEST_OS_LINUX || got.GetBaseImage() != sandrunv1.GuestOs_GUEST_OS_LINUX {
		t.Fatalf("repaired profile: %v", got)
	}
	if got := audits(); got != [2]int{auditsBefore[0], auditsBefore[1] + 1} {
		t.Fatalf("audit events after repair = %v", got)
	}
}

func TestRunnerProfileRejectsWindowsTemplate(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := t.Context()
	admin := w.env.User(w.org.Admin).Profile
	orgID := w.org.ID
	ownsandOrg, windowsTemplateID, linuxTemplateID := api.NewID(), api.NewID(), api.NewID()
	key := ownsandKey('a')
	w.fake.AddOrg(ownsandOrg, key)
	w.fake.SetTemplate(ownsandOrg, windowsTemplateID, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	w.fake.SetTemplate(ownsandOrg, linuxTemplateID, ownsandv1.GuestOs_GUEST_OS_LINUX)
	if _, err := w.setLink(w.org.Admin, ownsandOrg, key); err != nil {
		t.Fatal(err)
	}

	linux := linuxDevProfile()
	linux.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: linuxTemplateID}
	windows := proto.CloneOf(linux)
	windows.GuestOs = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	windows.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: windowsTemplateID}
	windows.WorkspacePath = `C:\work`

	assertRejected := func(err error) {
		t.Helper()
		wantTemplateError(t, err, connect.CodeInvalidArgument,
			"invalid guest_os: WINDOWS runner profiles are not supported yet: OwnSand Windows guests require NONE networking, but SandRun requires OUTBOUND. Select LINUX or MACOS and a matching source.")
	}
	_, err := admin.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: orgID, Profile: windows}))
	assertRejected(err)
	created, err := admin.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: orgID, Profile: linux}))
	if err != nil {
		t.Fatalf("create Linux template profile with the same name: %v", err)
	}
	before := created.Msg.GetProfile()
	id := before.GetRunnerProfileId()
	_, err = admin.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
		OrganizationId: orgID, RunnerProfileId: id, Profile: windows,
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"guest_os", "ownsand_template_id", "workspace_path"}},
	}))
	assertRejected(err)
	stored, err := admin.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: orgID, RunnerProfileId: id}))
	if err != nil || !proto.Equal(stored.Msg.GetProfile(), before) {
		t.Fatalf("profile after rejected update: %v (%v), want %v", stored, err, before)
	}
	if countAudit(t, w.env, orgID, sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_CREATED) != 1 ||
		countAudit(t, w.env, orgID, sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_UPDATED) != 0 {
		t.Fatal("rejected saves must not record audit events")
	}
}

func TestRunnerProfileWindowsWorkspacePath(t *testing.T) {
	t.Parallel()
	// The test covers the workspace path rules of a WINDOWS profile, which
	// the production rules reject.
	w := newWorldWithLayerOptions(t, layers.Options{WindowsGuests: true})
	ctx := t.Context()
	admin := w.env.User(w.org.Admin).Profile
	profile := linuxDevProfile()
	profile.GuestOs = sandrunv1.GuestOs_GUEST_OS_WINDOWS
	profile.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: api.NewID()}
	profile.WorkspacePath = `C:\work\NUL`

	_, err := admin.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
		OrganizationId: w.org.ID, Profile: profile,
	}))
	wantCode(t, "create with reserved device name", err, connect.CodeInvalidArgument)
	if !strings.Contains(err.Error(), "workspace_path") {
		t.Fatalf("create error does not name workspace_path: %v", err)
	}

	// Creating a profile with the same name confirms the rejected create did not save it.
	profile.WorkspacePath = `C:\work`
	created, err := admin.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
		OrganizationId: w.org.ID, Profile: profile,
	}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetProfile().GetRunnerProfileId()
	update := func(path string) (*connect.Response[sandrunv1.UpdateRunnerProfileResponse], error) {
		return admin.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: id,
			Profile:    &sandrunv1.RunnerProfile{WorkspacePath: path},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"workspace_path"}},
		}))
	}
	assertStoredPath := func(want string) {
		t.Helper()
		got, err := admin.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: id,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if path := got.Msg.GetProfile().GetWorkspacePath(); path != want {
			t.Fatalf("stored workspace path = %q, want %q", path, want)
		}
	}

	_, err = update(`C:\work\LPT9.log`)
	wantCode(t, "update with reserved device name", err, connect.CodeInvalidArgument)
	if !strings.Contains(err.Error(), "workspace_path") {
		t.Fatalf("update error does not name workspace_path: %v", err)
	}
	assertStoredPath(`C:\work`)

	// Simulate a profile saved before reserved device names were rejected.
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runner_profiles SET workspace_path = $2 WHERE runner_profile_id = $1", id, `C:\work\NUL`); err != nil {
		t.Fatal(err)
	}
	repaired, err := update(`C:\work\project`)
	if err != nil || repaired.Msg.GetProfile().GetWorkspacePath() != `C:\work\project` {
		t.Fatalf("repair workspace path: %v (%v)", repaired, err)
	}
	assertStoredPath(`C:\work\project`)
}

// TestRunnerProfileLinuxWorkspaceParentLimit: the Linux base image uses ext4,
// which rejects a file name over 255 bytes, so create and update return
// invalid_argument for workspace_path when a parent component is longer than
// 255 UTF-8 bytes, and an admin can replace a path that was saved before the
// limit in one update.
func TestRunnerProfileLinuxWorkspaceParentLimit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := t.Context()
	admin := w.env.User(w.org.Admin).Profile
	create := func(path string) error {
		profile := linuxDevProfile()
		profile.WorkspacePath = path
		_, err := admin.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
			OrganizationId: w.org.ID, Profile: profile,
		}))
		return err
	}

	for _, path := range []string{
		"/" + strings.Repeat("a", 256) + "/work",
		"/" + strings.Repeat("a", 300) + "/work",
		"/" + strings.Repeat("é", 128) + "/work",
		"/" + strings.Repeat("é", 150) + "/work",
	} {
		err := create(path)
		wantCode(t, "create with oversized parent", err, connect.CodeInvalidArgument)
		if !strings.Contains(err.Error(), "invalid workspace_path") || !strings.Contains(err.Error(), "255 UTF-8 bytes") {
			t.Fatalf("create error does not name the workspace_path limit: %v", err)
		}
	}
	// Creating a profile with the same name confirms the rejected creates did not save one.
	if err := create("/" + strings.Repeat("a", 255) + "/work"); err != nil {
		t.Fatalf("create with a 255 byte parent: %v", err)
	}
	listed, err := admin.ListRunnerProfiles(ctx, connect.NewRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: w.org.ID}))
	if err != nil || len(listed.Msg.GetProfiles()) != 1 {
		t.Fatalf("list profiles: %v (%v)", listed, err)
	}
	id := listed.Msg.GetProfiles()[0].GetRunnerProfileId()

	update := func(path string) (*connect.Response[sandrunv1.UpdateRunnerProfileResponse], error) {
		return admin.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: id,
			Profile:    &sandrunv1.RunnerProfile{WorkspacePath: path},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"workspace_path"}},
		}))
	}
	assertStoredPath := func(want string) {
		t.Helper()
		got, err := admin.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: id,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if path := got.Msg.GetProfile().GetWorkspacePath(); path != want {
			t.Fatalf("stored workspace path = %q, want %q", path, want)
		}
	}
	assertStoredPath("/" + strings.Repeat("a", 255) + "/work")

	_, err = update("/" + strings.Repeat("a", 256) + "/work")
	wantCode(t, "update with oversized parent", err, connect.CodeInvalidArgument)
	if !strings.Contains(err.Error(), "invalid workspace_path") || !strings.Contains(err.Error(), "255 UTF-8 bytes") {
		t.Fatalf("update error does not name the workspace_path limit: %v", err)
	}
	assertStoredPath("/" + strings.Repeat("a", 255) + "/work")

	// Simulate a profile saved before the Linux parent limit existed.
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runner_profiles SET workspace_path = $2 WHERE runner_profile_id = $1", id, "/"+strings.Repeat("a", 300)+"/work"); err != nil {
		t.Fatal(err)
	}
	repaired, err := update("/home/dev/work")
	if err != nil || repaired.Msg.GetProfile().GetWorkspacePath() != "/home/dev/work" {
		t.Fatalf("repair workspace path: %v (%v)", repaired, err)
	}
	assertStoredPath("/home/dev/work")
}

// macOSSyncWorkspacePath returns `/System/Volumes/Data/private/tmp` followed
// by four 228-byte ASCII parents and the leaf. A 10-byte leaf makes a path of
// 959 UTF-8 bytes, the macOS workspace limit.
func macOSSyncWorkspacePath(leaf string) string {
	path := "/System/Volumes/Data/private/tmp"
	for _, c := range "abcd" {
		path += "/" + strings.Repeat(string(c), 228)
	}
	return path + "/" + leaf
}

// TestRunnerProfileMacOSWorkspacePathLimit: the macOS guest looks a path up
// in a buffer of 1,024 bytes that includes the NUL, and sync appends up to 64
// bytes of sibling suffix to the workspace path, so create and update return
// invalid_argument for workspace_path above 959 UTF-8 bytes and name the limit.
// Linux keeps 1,024 bytes, and an admin can replace a saved over-limit macOS
// path in one update.
func TestRunnerProfileMacOSWorkspacePathLimit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := t.Context()
	admin := w.env.User(w.org.Admin).Profile
	macDev := func(name, path string) *sandrunv1.RunnerProfile {
		profile := linuxDevProfile()
		profile.Name, profile.WorkspacePath = name, path
		profile.GuestOs = sandrunv1.GuestOs_GUEST_OS_MACOS
		profile.Source = &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_MACOS}
		return profile
	}
	create := func(profile *sandrunv1.RunnerProfile) (*connect.Response[sandrunv1.CreateRunnerProfileResponse], error) {
		return admin.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
			OrganizationId: w.org.ID, Profile: profile,
		}))
	}
	wantLimitError := func(what string, err error) {
		t.Helper()
		wantCode(t, what, err, connect.CodeInvalidArgument)
		if !strings.Contains(err.Error(), "invalid workspace_path") || !strings.Contains(err.Error(), "959 UTF-8 bytes") {
			t.Fatalf("%s error does not name the workspace_path limit: %v", what, err)
		}
	}

	leaf959 := strings.Repeat("l", 10)
	for _, leaf := range []string{strings.Repeat("l", 11), strings.Repeat("l", 9) + "é"} {
		path := macOSSyncWorkspacePath(leaf)
		if len(path) != 960 {
			t.Fatalf("fixture has %d bytes, want 960", len(path))
		}
		_, err := create(macDev("mac-dev", path))
		wantLimitError("create with 960 bytes", err)
	}
	if len(macOSSyncWorkspacePath(leaf959)) != 959 {
		t.Fatal("fixture is not 959 bytes")
	}
	// Creating a profile with the same name confirms the rejected creates did not save one.
	created, err := create(macDev("mac-dev", macOSSyncWorkspacePath(leaf959)))
	if err != nil {
		t.Fatalf("create with 959 bytes: %v", err)
	}
	id := created.Msg.GetProfile().GetRunnerProfileId()

	update := func(id, path string) (*connect.Response[sandrunv1.UpdateRunnerProfileResponse], error) {
		return admin.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: id,
			Profile:    &sandrunv1.RunnerProfile{WorkspacePath: path},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"workspace_path"}},
		}))
	}
	assertStoredPath := func(id, want string) {
		t.Helper()
		got, err := admin.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: id,
		}))
		if err != nil {
			t.Fatal(err)
		}
		if path := got.Msg.GetProfile().GetWorkspacePath(); path != want {
			t.Fatalf("stored workspace path = %q, want %q", path, want)
		}
	}
	assertStoredPath(id, macOSSyncWorkspacePath(leaf959))

	for _, leaf := range []string{strings.Repeat("l", 11), strings.Repeat("l", 9) + "é"} {
		_, err = update(id, macOSSyncWorkspacePath(leaf))
		wantLimitError("update with 960 bytes", err)
		assertStoredPath(id, macOSSyncWorkspacePath(leaf959))
	}

	// Simulate a profile saved with the 1,008 byte workspace that the
	// 1,024 byte total limit accepted before the macOS limit existed.
	seeded := "/" + strings.Repeat("a", 249) + "/" + strings.Repeat("b", 249) + "/" + strings.Repeat("c", 249) + "/" + strings.Repeat("d", 249) + "/project"
	if len(seeded) != 1008 {
		t.Fatalf("seeded fixture has %d bytes, want 1008", len(seeded))
	}
	if _, err := w.env.DB.Pool.Exec(ctx, "UPDATE runner_profiles SET workspace_path = $2 WHERE runner_profile_id = $1", id, seeded); err != nil {
		t.Fatal(err)
	}
	// The saved profile stays visible.
	assertStoredPath(id, seeded)
	// One update replaces the over-limit path.
	repaired, err := update(id, macOSSyncWorkspacePath(leaf959))
	if err != nil || repaired.Msg.GetProfile().GetWorkspacePath() != macOSSyncWorkspacePath(leaf959) {
		t.Fatalf("repair workspace path: %v (%v)", repaired, err)
	}
	assertStoredPath(id, macOSSyncWorkspacePath(leaf959))

	// Linux keeps the 1,024 byte total limit: 1,024 bytes pass, 1,025 do not.
	linux1024 := linuxDevProfile()
	linux1024.Name, linux1024.WorkspacePath = "linux-1024", macOSSyncWorkspacePath(strings.Repeat("l", 75))
	if len(linux1024.WorkspacePath) != 1024 {
		t.Fatalf("Linux fixture has %d bytes, want 1024", len(linux1024.WorkspacePath))
	}
	linuxCreated, err := create(linux1024)
	if err != nil {
		t.Fatalf("Linux create with 1024 bytes: %v", err)
	}
	linuxID := linuxCreated.Msg.GetProfile().GetRunnerProfileId()
	assertStoredPath(linuxID, linux1024.WorkspacePath)
	_, err = update(linuxID, macOSSyncWorkspacePath(strings.Repeat("l", 76)))
	wantCode(t, "Linux update with 1025 bytes", err, connect.CodeInvalidArgument)
	if !strings.Contains(err.Error(), "invalid workspace_path") {
		t.Fatalf("Linux update error does not name workspace_path: %v", err)
	}
	assertStoredPath(linuxID, linux1024.WorkspacePath)
	linux1025 := linuxDevProfile()
	linux1025.Name, linux1025.WorkspacePath = "linux-1025", macOSSyncWorkspacePath(strings.Repeat("l", 76))
	_, err = create(linux1025)
	wantCode(t, "Linux create with 1025 bytes", err, connect.CodeInvalidArgument)
}

// Two updates of different masked fields of one profile that overlap both
// stay applied.
func TestRunnerProfileConcurrentUpdates(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	admin := w.env.User(w.org.Admin)
	resp, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: &sandrunv1.RunnerProfile{
		Name: "dev", WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, WorkspacePath: "/work",
		GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX},
		Resources: &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 32}, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(8 * time.Hour), MaxQueueWait: durationpb.New(30 * time.Minute), WarmCount: 1,
	}}))
	if err != nil {
		t.Fatal(err)
	}
	id := resp.Msg.GetProfile().GetRunnerProfileId()
	// The held update stands in for another admin's warm_count update that
	// commits after this name update read the profile.
	holder := holdTxOutsidePool(t, w.env, "UPDATE runner_profiles SET warm_count = 3 WHERE runner_profile_id = $1", id)
	staged := startStagedCall(t, holder.release, func(ctx context.Context) (*connect.Response[sandrunv1.UpdateRunnerProfileResponse], error) {
		return admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: id,
			Profile: &sandrunv1.RunnerProfile{Name: "renamed"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"name"}}}))
	})
	waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid,
		query: "FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR UPDATE"})
	holder.commit()
	if _, err := staged.await("name update after the lock release"); err != nil {
		t.Fatalf("name update: %v", err)
	}
	got, err := admin.Profile.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: id}))
	if err != nil || got.Msg.GetProfile().GetName() != "renamed" || got.Msg.GetProfile().GetWarmCount() != 3 {
		t.Fatalf("profile after both updates: %v %v", got, err)
	}
}

func TestRunnerProfileSourceMasks(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := t.Context()
	admin := w.env.User(w.org.Admin)
	ownsandOrg, linuxTemplateID, macTemplateID := api.NewID(), api.NewID(), api.NewID()
	w.fake.AddOrg(ownsandOrg, ownsandKey('a'))
	w.fake.SetTemplate(ownsandOrg, linuxTemplateID, ownsandv1.GuestOs_GUEST_OS_LINUX)
	w.fake.SetTemplate(ownsandOrg, macTemplateID, ownsandv1.GuestOs_GUEST_OS_MACOS)
	if _, err := w.setLink(w.org.Admin, ownsandOrg, ownsandKey('a')); err != nil {
		t.Fatal(err)
	}

	base := &sandrunv1.RunnerProfile{Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX}}
	template := &sandrunv1.RunnerProfile{Source: &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: linuxTemplateID}}
	mismatch := &sandrunv1.RunnerProfile{Source: &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: macTemplateID}}

	descriptorMask := func(paths ...string) *fieldmaskpb.FieldMask {
		t.Helper()
		mask, err := fieldmaskpb.New(&sandrunv1.RunnerProfile{}, paths...)
		if err != nil {
			t.Fatal(err)
		}
		return mask
	}
	legacyMask := &fieldmaskpb.FieldMask{Paths: []string{"source"}}
	baseMask := descriptorMask("base_image")
	templateMask := descriptorMask("ownsand_template_id")
	create := func(t *testing.T) *sandrunv1.RunnerProfile {
		t.Helper()
		input := linuxDevProfile()
		input.Name = t.Name()[strings.LastIndex(t.Name(), "/")+1:]
		input.Resources.VcpuCount = 4
		resp, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
			OrganizationId: w.org.ID, Profile: input,
		}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetProfile()
	}
	update := func(id string, input *sandrunv1.RunnerProfile, mask *fieldmaskpb.FieldMask) (*sandrunv1.RunnerProfile, error) {
		resp, err := admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: id, Profile: input, UpdateMask: mask,
		}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetProfile(), nil
	}
	assertStored := func(t *testing.T, want *sandrunv1.RunnerProfile) {
		t.Helper()
		resp, err := admin.Profile.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: want.GetRunnerProfileId(),
		}))
		if err != nil {
			t.Fatal(err)
		}
		if got := resp.Msg.GetProfile(); !proto.Equal(got, want) {
			t.Fatalf("stored profile = %v, want %v", got, want)
		}
	}

	for _, tc := range []struct {
		name                string
		toTemplate, toImage *fieldmaskpb.FieldMask
	}{
		{"canonical", templateMask, baseMask},
		{"legacy", legacyMask, legacyMask},
		{"both-members", descriptorMask("base_image", "ownsand_template_id"), descriptorMask("base_image", "ownsand_template_id")},
		{"both-members-reversed", descriptorMask("ownsand_template_id", "base_image"), descriptorMask("ownsand_template_id", "base_image")},
		{"member-and-alias", &fieldmaskpb.FieldMask{Paths: []string{"ownsand_template_id", "source"}}, &fieldmaskpb.FieldMask{Paths: []string{"base_image", "source"}}},
		{"alias-and-member", &fieldmaskpb.FieldMask{Paths: []string{"source", "ownsand_template_id"}}, &fieldmaskpb.FieldMask{Paths: []string{"source", "base_image"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := create(t)
			for _, step := range []struct {
				input *sandrunv1.RunnerProfile
				mask  *fieldmaskpb.FieldMask
			}{{template, tc.toTemplate}, {base, tc.toImage}} {
				got, err := update(original.GetRunnerProfileId(), step.input, step.mask)
				if err != nil {
					t.Fatal(err)
				}
				want := proto.CloneOf(original)
				want.Source = step.input.Source
				want.UpdateTime = got.GetUpdateTime()
				if !proto.Equal(got, want) {
					t.Fatalf("update response = %v, want %v", got, want)
				}
				assertStored(t, want)
			}
		})
	}

	t.Run("rejected", func(t *testing.T) {
		original := create(t)
		action := sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_UPDATED
		before := countAudit(t, w.env, w.org.ID, action)
		for _, tc := range []struct {
			name  string
			input *sandrunv1.RunnerProfile
			mask  *fieldmaskpb.FieldMask
		}{
			{"uncovered-source", template, baseMask},
			{"uncovered-source-with-alias", template, &fieldmaskpb.FieldMask{Paths: []string{"source", "base_image"}}},
			{"missing-source", &sandrunv1.RunnerProfile{}, templateMask},
			{"template-guest-os-mismatch", mismatch, templateMask},
			{"unknown-path", template, &fieldmaskpb.FieldMask{Paths: []string{"ownsand_template_id", "unknown"}}},
			{"empty-mask", template, &fieldmaskpb.FieldMask{}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := update(original.GetRunnerProfileId(), tc.input, tc.mask)
				wantCode(t, tc.name, err, connect.CodeInvalidArgument)
				if tc.input == mismatch {
					wantTemplateError(t, err, connect.CodeInvalidArgument, "invalid source.ownsand_template_id: the template's guest OS is not guest_os")
				}
				assertStored(t, original)
				if got := countAudit(t, w.env, w.org.ID, action); got != before {
					t.Fatalf("profile update audit count = %d, want %d", got, before)
				}
			})
		}
	})
}

func TestRunnerProfileResourceUpdates(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := t.Context()
	admin := w.env.User(w.org.Admin)
	created, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: &sandrunv1.RunnerProfile{
		Name: "dev", WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, WorkspacePath: "/work",
		GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX},
		Resources: &sandrunv1.Resources{VcpuCount: 4, MemoryMib: 8192, DiskGib: 64}, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(8 * time.Hour), MaxQueueWait: durationpb.New(30 * time.Minute),
	}}))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetProfile().GetRunnerProfileId()
	updateWith := func(ctx context.Context, resources *sandrunv1.Resources, paths ...string) (*connect.Response[sandrunv1.UpdateRunnerProfileResponse], error) {
		return admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: id,
			Profile: &sandrunv1.RunnerProfile{Resources: resources}, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths},
		}))
	}
	update := func(resources *sandrunv1.Resources, paths ...string) (*connect.Response[sandrunv1.UpdateRunnerProfileResponse], error) {
		return updateWith(ctx, resources, paths...)
	}
	assertStored := func(want *sandrunv1.Resources) {
		t.Helper()
		got, err := admin.Profile.GetRunnerProfile(ctx, connect.NewRequest(&sandrunv1.GetRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: id}))
		if err != nil {
			t.Fatal(err)
		}
		if resources := got.Msg.GetProfile().GetResources(); !proto.Equal(resources, want) {
			t.Fatalf("stored resources = %v, want %v", resources, want)
		}
	}

	// Commit the memory change after the vCPU update tries to lock the row.
	holder := holdTxOutsidePool(t, w.env, "UPDATE runner_profiles SET memory_mib = 16384 WHERE runner_profile_id = $1", id)
	staged := startStagedCall(t, holder.release, func(ctx context.Context) (*connect.Response[sandrunv1.UpdateRunnerProfileResponse], error) {
		return updateWith(ctx, &sandrunv1.Resources{VcpuCount: 8}, "resources.vcpu_count")
	})
	waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid,
		query: "FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR UPDATE"})
	holder.commit()
	concurrent, err := staged.await("vCPU update after the lock release")
	if err != nil {
		t.Fatal(err)
	}
	want := &sandrunv1.Resources{VcpuCount: 8, MemoryMib: 16384, DiskGib: 64}
	if got := concurrent.Msg.GetProfile().GetResources(); !proto.Equal(got, want) {
		t.Fatalf("resources after retry = %v, want %v", got, want)
	}
	assertStored(want)

	if _, err := update(&sandrunv1.Resources{MemoryMib: 12288, DiskGib: 96}, "resources.memory_mib", "resources.disk_gib"); err != nil {
		t.Fatal(err)
	}
	assertStored(&sandrunv1.Resources{VcpuCount: 8, MemoryMib: 12288, DiskGib: 96})

	replacement := &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 32}
	if _, err := update(replacement, "resources"); err != nil {
		t.Fatal(err)
	}
	assertStored(replacement)

	_, err = update(&sandrunv1.Resources{}, "resources.memory_mib")
	wantCode(t, "zero memory", err, connect.CodeInvalidArgument)
	assertStored(replacement)
}

func TestRunnerProfileResourceLimitErrors(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := t.Context()
	admin := w.env.User(w.org.Admin)
	create := func(name string, resources *sandrunv1.Resources) (*connect.Response[sandrunv1.CreateRunnerProfileResponse], error) {
		return admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
			OrganizationId: w.org.ID,
			Profile: &sandrunv1.RunnerProfile{
				Name: name, WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, WorkspacePath: "/work",
				GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX},
				Resources: resources, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
				IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(8 * time.Hour), MaxQueueWait: durationpb.New(30 * time.Minute),
			},
		}))
	}
	limits := &sandrunv1.Resources{VcpuCount: 1024, MemoryMib: 16777216, DiskGib: 1048576}
	created, err := create("at-limits", limits)
	if err != nil {
		t.Fatal(err)
	}
	if got := created.Msg.GetProfile().GetResources(); !proto.Equal(got, limits) {
		t.Fatalf("created resources = %v, want %v", got, limits)
	}
	update := func(resources *sandrunv1.Resources) (*connect.Response[sandrunv1.UpdateRunnerProfileResponse], error) {
		return admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{
			OrganizationId: w.org.ID, RunnerProfileId: created.Msg.GetProfile().GetRunnerProfileId(),
			Profile: &sandrunv1.RunnerProfile{Resources: resources}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"resources"}},
		}))
	}
	for _, tc := range []struct {
		name      string
		resources *sandrunv1.Resources
		want      string
	}{
		{"zero-vcpu", &sandrunv1.Resources{VcpuCount: 0, MemoryMib: 4096, DiskGib: 32}, "invalid resources.vcpu_count: must be greater than zero"},
		{"over-vcpu-limit", &sandrunv1.Resources{VcpuCount: 1025, MemoryMib: 4096, DiskGib: 32}, "invalid resources.vcpu_count: must be at most 1024"},
		{"zero-memory", &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 0, DiskGib: 32}, "invalid resources.memory_mib: must be greater than zero"},
		{"over-memory-limit", &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 16777217, DiskGib: 32}, "invalid resources.memory_mib: must be at most 16777216"},
		{"zero-disk", &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 0}, "invalid resources.disk_gib: must be greater than zero"},
		{"over-disk-limit", &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 1048577}, "invalid resources.disk_gib: must be at most 1048576"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, createErr := create(tc.name, tc.resources)
			_, updateErr := update(tc.resources)
			wantCode(t, "create", createErr, connect.CodeInvalidArgument)
			wantCode(t, "update", updateErr, connect.CodeInvalidArgument)
			want := "invalid_argument: " + tc.want
			if createErr.Error() != want || updateErr.Error() != want {
				t.Fatalf("create = %v, update = %v, want both to return %q", createErr, updateErr, want)
			}
		})
	}
	updated, err := update(limits)
	if err != nil {
		t.Fatal(err)
	}
	if got := updated.Msg.GetProfile().GetResources(); !proto.Equal(got, limits) {
		t.Fatalf("updated resources = %v, want %v", got, limits)
	}
}

// Durations are stored in milliseconds, so a value with a smaller part is
// rejected instead of being truncated.
func TestRunnerProfileSubMillisecondDurations(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	admin := w.env.User(w.org.Admin)
	base := func() *sandrunv1.RunnerProfile {
		return &sandrunv1.RunnerProfile{
			Name: "dev", WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_DEV_SESSION, WorkspacePath: "/work",
			GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX},
			Resources: &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 4096, DiskGib: 32}, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
			IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(8 * time.Hour), MaxQueueWait: durationpb.New(30 * time.Minute),
		}
	}
	for name, change := range map[string]func(*sandrunv1.RunnerProfile){
		"idle_ttl":       func(p *sandrunv1.RunnerProfile) { p.IdleTtl = durationpb.New(500 * time.Microsecond) },
		"max_ttl":        func(p *sandrunv1.RunnerProfile) { p.MaxTtl = durationpb.New(time.Hour + time.Nanosecond) },
		"max_queue_wait": func(p *sandrunv1.RunnerProfile) { p.MaxQueueWait = durationpb.New(1500 * time.Microsecond) },
	} {
		in := base()
		change(in)
		_, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: in}))
		wantCode(t, "create with sub-millisecond "+name, err, connect.CodeInvalidArgument)
	}
	resp, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: base()}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = admin.Profile.UpdateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.UpdateRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: resp.Msg.GetProfile().GetRunnerProfileId(),
		Profile: &sandrunv1.RunnerProfile{MaxQueueWait: durationpb.New(500 * time.Microsecond)}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"max_queue_wait"}}}))
	wantCode(t, "update with sub-millisecond max_queue_wait", err, connect.CodeInvalidArgument)
}

func TestCreateRunnerProfileIntegrationDeletedDuringInsert(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := t.Context()
	admin := w.env.User(w.org.Admin)
	created, err := admin.Integration.CreateAgentIntegration(ctx, connect.NewRequest(&sandrunv1.CreateAgentIntegrationRequest{
		OrganizationId: w.org.ID, Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, Name: "cursor",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_Cursor{Cursor: &sandrunv1.CursorSettings{PoolName: "pool-a"}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_CursorCredentials{CursorCredentials: &sandrunv1.CursorCredentials{ServiceAccountApiKey: "k"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	input := linuxDevProfile()
	input.Name = "cursor-linux"
	input.WorkloadKind = sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION
	input.AgentIntegrationId = created.Msg.GetIntegration().GetAgentIntegrationId()
	input.WorkspacePath = ""

	// The vendor lookup sees the integration until the deletion commits.
	// The insert's foreign-key check waits for that transaction to finish.
	holder := holdTxOutsidePool(t, w.env, "DELETE FROM agent_integrations WHERE agent_integration_id = $1", input.AgentIntegrationId)
	staged := startStagedCall(t, holder.release, func(ctx context.Context) (*connect.Response[sandrunv1.CreateRunnerProfileResponse], error) {
		return admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
			OrganizationId: w.org.ID, Profile: input,
		}))
	})
	waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid,
		query: "INSERT INTO runner_profiles (runner_profile_id, organization_id, name, workload_kind, agent_integration_id"})
	holder.commit()

	_, err = staged.await("create after the integration deletion committed")
	var got *connect.Error
	if !errors.As(err, &got) || got.Code() != connect.CodeNotFound || got.Message() != "agent integration not found" {
		t.Fatalf("create after integration deletion: got %v, want not_found: agent integration not found", err)
	}
	list, err := admin.Profile.ListRunnerProfiles(ctx, connect.NewRequest(&sandrunv1.ListRunnerProfilesRequest{OrganizationId: w.org.ID}))
	if err != nil || len(list.Msg.GetProfiles()) != 0 {
		t.Fatalf("profiles after failed create: %v (%v)", list, err)
	}
	if got := countAudit(t, w.env, w.org.ID, sandrunv1.AuditAction_AUDIT_ACTION_RUNNER_PROFILE_CREATED); got != 0 {
		t.Fatalf("profile creation audit events after failed create: got %d, want 0", got)
	}
}

// TestIntegrationDeleteBlockedByProfile checks that an integration cannot be
// deleted while a runner profile names it.
func TestIntegrationDeleteBlockedByProfile(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	admin := w.env.User(w.org.Admin)
	created, err := admin.Integration.CreateAgentIntegration(ctx, connect.NewRequest(&sandrunv1.CreateAgentIntegrationRequest{OrganizationId: w.org.ID,
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_CURSOR, Name: "cursor",
		Settings:    &sandrunv1.CreateAgentIntegrationRequest_Cursor{Cursor: &sandrunv1.CursorSettings{PoolName: "pool-a"}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_CursorCredentials{CursorCredentials: &sandrunv1.CursorCredentials{ServiceAccountApiKey: "k"}}}))
	if err != nil {
		t.Fatal(err)
	}
	cursor := created.Msg.GetIntegration()
	// Delete: blocked while a profile names the integration.
	prof, err := admin.Profile.CreateRunnerProfile(ctx, connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{OrganizationId: w.org.ID, Profile: &sandrunv1.RunnerProfile{
		Name: "cursor-linux", WorkloadKind: sandrunv1.WorkloadKind_WORKLOAD_KIND_AGENT_SESSION, AgentIntegrationId: cursor.GetAgentIntegrationId(),
		GuestOs: sandrunv1.GuestOs_GUEST_OS_LINUX, Source: &sandrunv1.RunnerProfile_BaseImage{BaseImage: sandrunv1.GuestOs_GUEST_OS_LINUX},
		Resources: &sandrunv1.Resources{VcpuCount: 2, MemoryMib: 2048, DiskGib: 10}, NetworkMode: sandrunv1.NetworkMode_NETWORK_MODE_OUTBOUND,
		IdleTtl: durationpb.New(time.Hour), MaxTtl: durationpb.New(2 * time.Hour), MaxQueueWait: durationpb.New(time.Hour)}}))
	if err != nil {
		t.Fatal(err)
	}
	_, err = admin.Integration.DeleteAgentIntegration(ctx, connect.NewRequest(&sandrunv1.DeleteAgentIntegrationRequest{OrganizationId: w.org.ID, AgentIntegrationId: cursor.GetAgentIntegrationId()}))
	wantCode(t, "delete a used integration", err, connect.CodeFailedPrecondition)
	if _, err := admin.Profile.DeleteRunnerProfile(ctx, connect.NewRequest(&sandrunv1.DeleteRunnerProfileRequest{OrganizationId: w.org.ID, RunnerProfileId: prof.Msg.GetProfile().GetRunnerProfileId()})); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Integration.DeleteAgentIntegration(ctx, connect.NewRequest(&sandrunv1.DeleteAgentIntegrationRequest{OrganizationId: w.org.ID, AgentIntegrationId: cursor.GetAgentIntegrationId()})); err != nil {
		t.Fatal(err)
	}
	var creds int
	if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM agent_integration_credentials WHERE agent_integration_id = $1", cursor.GetAgentIntegrationId()).Scan(&creds); err != nil {
		t.Fatalf("count credentials for deleted integration: %v", err)
	}
	if creds != 0 {
		t.Fatal("credentials stay after the deletion")
	}
	_, err = admin.Integration.GetAgentIntegration(ctx, connect.NewRequest(&sandrunv1.GetAgentIntegrationRequest{OrganizationId: w.org.ID, AgentIntegrationId: cursor.GetAgentIntegrationId()}))
	wantCode(t, "get deleted", err, connect.CodeNotFound)
}
