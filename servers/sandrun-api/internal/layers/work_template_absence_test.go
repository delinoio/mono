// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"sync"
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

// templateLookupErrorProvider replaces the template lookup result with a
// scripted error once armed. Profile creation also looks the template up and
// must see the fake's real answer, so the error starts only after the profile
// exists.
type templateLookupErrorProvider struct {
	*ownsandfake.Fake
	armed atomic.Bool
	mu    sync.Mutex
	err   error
}

func (p *templateLookupErrorProvider) New(orgID, key string) (ownsandclient.Client, error) {
	client, err := p.Fake.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return &templateLookupErrorClient{Client: client, provider: p}, nil
}

type templateLookupErrorClient struct {
	ownsandclient.Client
	provider *templateLookupErrorProvider
}

func (c *templateLookupErrorClient) TemplateGuestOS(ctx context.Context, templateID string) (ownsandv1.GuestOs, error) {
	p := c.provider
	p.mu.Lock()
	err := p.err
	p.mu.Unlock()
	if p.armed.Load() && err != nil {
		return ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED, err
	}
	return c.Client.TemplateGuestOS(ctx, templateID)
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
		// removeTemplate removes the template from the fake after profile
		// creation, so the fake answers with a wire not_found.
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
			provider := &templateLookupErrorProvider{Fake: fake, err: tc.lookupErr}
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
			profileID := w.createProfile(t, p)
			if tc.removeTemplate {
				fake.Update(w.osOrg, func(o *ownsandfake.Org) { clear(o.Templates) })
			}
			provider.armed.Store(true)

			var sessionID string
			if tc.warm == 0 {
				sessionID = w.createSession(t, w.env.User(w.org.Member), profileID).GetDevSessionId()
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
