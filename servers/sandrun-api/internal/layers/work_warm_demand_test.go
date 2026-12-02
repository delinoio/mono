// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// templateHookProvider runs onTemplate on the first template lookup. The
// dispatcher looks the template up after it read the queue and before it
// reserves a warm runner, so the hook queues work in that window.
type templateHookProvider struct {
	*ownsandfake.Fake
	// armed is set when the hook may run. Profile creation also looks the
	// template up, and that lookup must not trigger it.
	armed      atomic.Bool
	once       sync.Once
	onTemplate func()
}

func (p *templateHookProvider) New(orgID, key string) (ownsandclient.Client, error) {
	client, err := p.Fake.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return &templateHookClient{Client: client, provider: p}, nil
}

type templateHookClient struct {
	ownsandclient.Client
	provider *templateHookProvider
}

func (c *templateHookClient) TemplateGuestOS(ctx context.Context, templateID string) (ownsandv1.GuestOs, error) {
	if c.provider.armed.Load() {
		c.provider.once.Do(c.provider.onTemplate)
	}
	return c.Client.TemplateGuestOS(ctx, templateID)
}

func TestWarmCreateYieldsToRequestQueuedAfterQueueRead(t *testing.T) {
	t.Parallel()
	provider := &templateHookProvider{Fake: ownsandfake.New()}
	w := newWorkWorldWithProvider(t, devsession.Timing{}, provider.Fake, provider)
	w.env.StopBackground()
	ctx := t.Context()

	template := api.NewID()
	w.fake.SetTemplate(w.osOrg, template, ownsandv1.GuestOs_GUEST_OS_LINUX)
	warm := devProfileProto("warm", 1, 0)
	warm.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: template}
	warmID := w.createProfile(t, warm)
	coldID := w.createProfile(t, devProfileProto("cold", 0, 0))

	var sessionID string
	provider.onTemplate = func() {
		sessionID = w.createSession(t, w.env.User(w.org.Member), coldID).GetDevSessionId()
	}

	provider.armed.Store(true)
	// The queue was empty when the pass read it, so the pass tries a warm
	// reservation. The recheck in the reservation transaction sees the request
	// that was queued in between and defers the warm create.
	w.l.Engine.Pass(ctx, w.org.ID)
	if sessionID == "" {
		t.Fatal("the template lookup hook did not run")
	}
	if n := w.fake.Calls("CreateSandbox"); n != 0 {
		t.Fatalf("CreateSandbox calls after the deferred warm create = %d, want 0", n)
	}
	if n := profileRunnerCount(t, w, warmID, sandrunv1.RunnerState_RUNNER_STATE_CREATING); n != 0 {
		t.Fatalf("warm runners reserved ahead of a queued request = %d, want 0", n)
	}
	if s := w.session(t, sessionID); s.GetRunnerId() != "" {
		t.Fatalf("request after the deferred pass: %v", s)
	}

	// The next pass dispatches the request and does not fill the warm count.
	w.l.Engine.Pass(ctx, w.org.ID)
	if n := w.fake.Calls("CreateSandbox"); n != 1 {
		t.Fatalf("CreateSandbox calls after the next pass = %d, want 1 for the request", n)
	}
	if s := w.session(t, sessionID); s.GetRunnerId() == "" {
		t.Fatalf("request did not get a runner on the next pass: %v", s)
	}

	// Without queued demand, warm fill proceeds on the following pass.
	w.l.Engine.Pass(ctx, w.org.ID)
	if n := w.fake.Calls("CreateSandbox"); n != 2 {
		t.Fatalf("CreateSandbox calls after warm fill = %d, want 2", n)
	}
}
