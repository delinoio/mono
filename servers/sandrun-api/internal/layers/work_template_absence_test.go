// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
)

// templateLookupScenarioProvider installs a test case's template lookup answer
// as soon as the profile-creation lookup has its real answer from the fake.
// Creation must see the valid setup template. The profile commits only after
// that lookup returns, and a warm dispatcher pass can start right at the commit,
// so every dispatcher lookup sees the scenario answer: a scripted error, or the
// fake's own answer after onSetupLookup changed the fake.
type templateLookupScenarioProvider struct {
	*ownsandfake.Fake
	err error
	// onSetupLookup runs after the first lookup. Set it before the profile is
	// created.
	onSetupLookup func()
	lookups       atomic.Int64
	// scenarioLookups counts the later lookups that returned the scripted
	// error or a confirmed absence.
	scenarioLookups atomic.Int64
}

func (p *templateLookupScenarioProvider) New(orgID, key string) (ownsandclient.Client, error) {
	client, err := p.Fake.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return &templateLookupScenarioClient{Client: client, provider: p}, nil
}

type templateLookupScenarioClient struct {
	ownsandclient.Client
	provider *templateLookupScenarioProvider
}

func (c *templateLookupScenarioClient) TemplateGuestOS(ctx context.Context, templateID string) (ownsandv1.GuestOs, error) {
	p := c.provider
	if p.lookups.Add(1) == 1 {
		guest, err := c.Client.TemplateGuestOS(ctx, templateID)
		if p.onSetupLookup != nil {
			p.onSetupLookup()
		}
		return guest, err
	}
	if p.err != nil {
		p.scenarioLookups.Add(1)
		return ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED, p.err
	}
	guest, err := c.Client.TemplateGuestOS(ctx, templateID)
	if ownsandclient.TemplateConfirmedMissing(err) {
		p.scenarioLookups.Add(1)
	}
	return guest, err
}

func runnerRowCount(t *testing.T, w *workWorld, profileID string) int {
	t.Helper()
	var n int
	if err := w.env.DB.Pool.QueryRow(context.Background(), "SELECT count(*) FROM runners WHERE runner_profile_id = $1", profileID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestTemplateLookupAbsenceConfirmation verifies that dispatch creates a
// sandbox for a template only when the lookup proves that the template exists
// with the profile's guest OS, or proves that it does not exist (so
// CreateSandbox rejects it). A not_found that an intermediary's plain HTTP 404
// produced proves neither, so the dispatcher reserves no runner and sends no
// CreateSandbox.
func TestTemplateLookupAbsenceConfirmation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// lookupErr is the scripted lookup error, or nil for the fake's answer.
		lookupErr error
		// removeTemplate removes the template from the fake after the
		// profile-creation lookup, so the fake answers with a wire not_found.
		removeTemplate bool
		guest          sandrunv1.GuestOs
		warm           int32
		wantCreate     bool
	}{
		// A plain HTTP 404 reaches the dispatcher as a local not_found error.
		{name: "plain 404 cold", lookupErr: connect.NewError(connect.CodeNotFound, errors.New("404 Not Found")), guest: sandrunv1.GuestOs_GUEST_OS_LINUX},
		{name: "plain 404 warm", lookupErr: connect.NewError(connect.CodeNotFound, errors.New("404 Not Found")), guest: sandrunv1.GuestOs_GUEST_OS_LINUX, warm: 1},
		{name: "wire not_found cold", removeTemplate: true, guest: sandrunv1.GuestOs_GUEST_OS_LINUX, wantCreate: true},
		{name: "wire not_found warm", removeTemplate: true, guest: sandrunv1.GuestOs_GUEST_OS_LINUX, warm: 1, wantCreate: true},
		{
			name: "absent from complete list", lookupErr: connect.NewError(connect.CodeNotFound, ownsandclient.ErrTemplateNotFound),
			guest: sandrunv1.GuestOs_GUEST_OS_LINUX, wantCreate: true,
		},
		{name: "valid linux", guest: sandrunv1.GuestOs_GUEST_OS_LINUX, wantCreate: true},
		{name: "valid macos", guest: sandrunv1.GuestOs_GUEST_OS_MACOS, wantCreate: true},
		{name: "valid windows", guest: sandrunv1.GuestOs_GUEST_OS_WINDOWS, wantCreate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := ownsandfake.New()
			provider := &templateLookupScenarioProvider{Fake: fake, err: tc.lookupErr}
			// Windows guests are off in production rules until OwnSand supports
			// Windows with OUTBOUND networking.
			w := newWorkWorldWithOptions(t, fake, layers.Options{OwnSand: provider, DevSessionTiming: devsession.Timing{}, WindowsGuests: true})

			p := devProfileProto("template-profile", tc.warm, 0)
			p.GuestOs = tc.guest
			if tc.guest == sandrunv1.GuestOs_GUEST_OS_WINDOWS {
				w.useFakeWindowsTemplate(p)
				p.WorkspacePath = `C:\work`
			} else {
				template := api.NewID()
				fake.SetTemplate(w.osOrg, template, profile.OwnSandGuestOS(tc.guest))
				p.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: template}
			}
			if tc.removeTemplate {
				provider.onSetupLookup = func() {
					fake.Update(w.osOrg, func(o *ownsandfake.Org) { clear(o.Templates) })
				}
			}
			profileID := w.createProfile(t, p)

			var sessionID string
			if tc.warm == 0 {
				sessionID = w.createSession(t, w.env.User(w.org.Member), profileID).GetDevSessionId()
			}

			// A warm case has no session request that starts dispatch after the
			// setup, so observe a dispatcher lookup that got the scenario answer
			// before looking at what dispatch created.
			if tc.warm > 0 {
				eventually(t, "dispatch looks up the template", func() bool { return provider.scenarioLookups.Load() >= 1 })
			}

			if tc.wantCreate {
				eventually(t, "dispatch sends CreateSandbox", func() bool { return fake.Calls("CreateSandbox") >= 1 })
				if n := runnerRowCount(t, w, profileID); n < 1 {
					t.Fatalf("runner rows = %d after CreateSandbox, want at least 1", n)
				}
				return
			}
			// The dispatcher looks the template up again in each pass. Wait for
			// several lookups, then check that nothing was reserved or created.
			stays(t, "no runner and no CreateSandbox after an unconfirmed template lookup", func() bool {
				return fake.Calls("CreateSandbox") == 0 && runnerRowCount(t, w, profileID) == 0
			})
			if n := fake.Calls("CreateSandbox"); n != 0 {
				t.Fatalf("CreateSandbox calls = %d, want 0", n)
			}
			if n := runnerRowCount(t, w, profileID); n != 0 {
				t.Fatalf("runner rows = %d, want 0 reservations", n)
			}
			if sessionID != "" {
				req := workRequest(t, w, sessionID)
				if req.GetState() != sandrunv1.RequestState_REQUEST_STATE_QUEUED || req.GetStartAttempts() != 0 {
					t.Fatalf("request after a plain 404 lookup: state %s, start attempts %d; want QUEUED and 0", req.GetState(), req.GetStartAttempts())
				}
			}
		})
	}
}
