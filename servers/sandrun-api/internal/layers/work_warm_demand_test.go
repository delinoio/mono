// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
)

// templateHookProvider runs onTemplate on the first template lookup and
// records every lookup. The dispatcher looks the template up after it read the
// queue and before it reserves a warm runner, so the hook queues work in that
// window. The record shows whether a pass kept going after the hook.
type templateHookProvider struct {
	*ownsandfake.Fake
	// armed is set when the hook may run and lookups are recorded. Profile
	// creation also looks the template up, and that lookup must not count.
	armed      atomic.Bool
	once       sync.Once
	onTemplate func()

	mu      sync.Mutex
	lookups []string
}

// lookupCount returns how many template lookups were recorded while armed.
func (p *templateHookProvider) lookupCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.lookups)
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
		c.provider.mu.Lock()
		c.provider.lookups = append(c.provider.lookups, templateID)
		c.provider.mu.Unlock()
		c.provider.once.Do(c.provider.onTemplate)
	}
	return c.Client.TemplateGuestOS(ctx, templateID)
}

// TestWarmCreateYieldsToRequestQueuedAfterQueueRead uses two eligible warm
// profiles with distinct templates. Warm fill must stop for the whole pass
// when a request is queued after the queue read: a pass that moved on to the
// second warm profile would look its template up, which this test counts.
func TestWarmCreateYieldsToRequestQueuedAfterQueueRead(t *testing.T) {
	t.Parallel()
	provider := &templateHookProvider{Fake: ownsandfake.New()}
	w := newWorkWorldWithProvider(t, devsession.Timing{}, provider.Fake, provider)
	w.env.StopBackground()
	ctx := t.Context()

	warmProfile := func(name string) (profileID, template string) {
		template = api.NewID()
		w.fake.SetTemplate(w.osOrg, template, ownsandv1.GuestOs_GUEST_OS_LINUX)
		p := devProfileProto(name, 1, 0)
		p.Source = &sandrunv1.RunnerProfile_OwnsandTemplateId{OwnsandTemplateId: template}
		return w.createProfile(t, p), template
	}
	warmAID, templateA := warmProfile("warm-a")
	warmBID, templateB := warmProfile("warm-b")
	coldID := w.createProfile(t, devProfileProto("cold", 0, 0))

	var sessionID string
	provider.onTemplate = func() {
		sessionID = w.createSession(t, w.env.User(w.org.Member), coldID).GetDevSessionId()
	}

	provider.armed.Store(true)
	// The queue was empty when the pass read it, so the pass tries a warm
	// reservation for the first warm profile. The recheck in the reservation
	// transaction sees the request that was queued in between and defers the
	// warm create. The pass then ends instead of trying the second profile.
	w.l.Engine.Pass(ctx, w.org.ID)
	if sessionID == "" {
		t.Fatal("the template lookup hook did not run")
	}
	if n := provider.lookupCount(); n != 1 {
		t.Fatalf("template lookups in the deferred pass = %d (%v), want 1: warm fill must stop for the whole pass", n, provider.lookups)
	}
	if n := w.fake.Calls("CreateSandbox"); n != 0 {
		t.Fatalf("CreateSandbox calls after the deferred warm create = %d, want 0", n)
	}
	for name, id := range map[string]string{"warm-a": warmAID, "warm-b": warmBID} {
		if n := profileRunnerCount(t, w, id, sandrunv1.RunnerState_RUNNER_STATE_CREATING); n != 0 {
			t.Fatalf("%s runners reserved ahead of a queued request = %d, want 0", name, n)
		}
	}
	if s := w.session(t, sessionID); s.GetRunnerId() != "" {
		t.Fatalf("request after the deferred pass: %v", s)
	}

	// The next pass dispatches the request and does not fill the warm counts.
	w.l.Engine.Pass(ctx, w.org.ID)
	if n := w.fake.Calls("CreateSandbox"); n != 1 {
		t.Fatalf("CreateSandbox calls after the next pass = %d, want 1 for the request", n)
	}
	if s := w.session(t, sessionID); s.GetRunnerId() == "" {
		t.Fatalf("request did not get a runner on the next pass: %v", s)
	}
	if n := provider.lookupCount(); n != 1 {
		t.Fatalf("template lookups after the dispatch pass = %d, want 1: the pass must not fill warm counts", n)
	}

	// Without queued demand, warm fill proceeds on the following pass for
	// both warm profiles.
	w.l.Engine.Pass(ctx, w.org.ID)
	if n := w.fake.Calls("CreateSandbox"); n != 3 {
		t.Fatalf("CreateSandbox calls after warm fill = %d, want 3 (the request and two warm runners)", n)
	}
	for name, id := range map[string]string{"warm-a": warmAID, "warm-b": warmBID} {
		if n := profileRunnerCount(t, w, id, sandrunv1.RunnerState_RUNNER_STATE_CREATING); n != 1 {
			t.Fatalf("%s warm runners after warm fill = %d, want 1", name, n)
		}
	}
	// Each pass caches template lookups on its own, so the resumed fill adds
	// one lookup per warm template to the deferred pass's single lookup.
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.lookups) != 3 {
		t.Fatalf("template lookups after warm fill = %v, want 1 deferred plus one per warm template", provider.lookups)
	}
	if got := provider.lookups[1:]; !(got[0] == templateA && got[1] == templateB) && !(got[0] == templateB && got[1] == templateA) {
		t.Fatalf("resumed warm fill looked up %v, want both %s and %s", got, templateA, templateB)
	}
}

// TestWarmCreateYieldsToRequestCommittedDuringProfileLockWait holds the warm
// profile row lock so the warm reservation waits on it, then commits a
// request for another profile before it releases the lock. The reservation
// must read the queue after the wait and yield to that request.
func TestWarmCreateYieldsToRequestCommittedDuringProfileLockWait(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		queueDuringWait bool
	}{
		{name: "request committed during the wait", queueDuringWait: true},
		{name: "no demand control"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorkWorld(t, devsession.Timing{})
			w.env.StopBackground()
			ctx := t.Context()
			warmID := w.createProfile(t, devProfileProto("warm", 1, 0))
			coldID := w.createProfile(t, devProfileProto("cold", 0, 0))

			// Profile updates and deletion take this lock before they change
			// the profile, so a reservation waits behind them.
			holder := holdTxOutsidePool(t, w.env, "SELECT 1 FROM runner_profiles WHERE runner_profile_id = $1 FOR UPDATE", warmID)
			passDone := make(chan struct{})
			go func() {
				defer close(passDone)
				w.l.Engine.Pass(ctx, w.org.ID)
			}()
			// The queue is empty when the pass reads it, so the pass reaches the
			// warm reservation and blocks on the profile lock.
			waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, query: "AND warm_revision = $2 FOR NO KEY UPDATE"})

			var sessionID string
			if tc.queueDuringWait {
				sessionID = w.createSession(t, w.env.User(w.org.Member), coldID).GetDevSessionId()
			}
			holder.commit()
			select {
			case <-passDone:
			case <-time.After(lockWaitTimeout):
				t.Fatal("the pass did not finish after the profile lock was released")
			}

			if !tc.queueDuringWait {
				if n := w.fake.Calls("CreateSandbox"); n == 0 {
					t.Fatal("no warm CreateSandbox call without queued demand")
				}
				if n := profileRunnerCount(t, w, warmID, sandrunv1.RunnerState_RUNNER_STATE_CREATING) +
					profileRunnerCount(t, w, warmID, sandrunv1.RunnerState_RUNNER_STATE_WARM); n != 1 {
					t.Fatalf("warm runners without queued demand = %d, want 1", n)
				}
				return
			}
			if n := w.fake.Calls("CreateSandbox"); n != 0 {
				t.Fatalf("CreateSandbox calls after the warm create yielded = %d, want 0", n)
			}
			var reserved int
			if err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM runners WHERE runner_profile_id = $1", warmID).Scan(&reserved); err != nil {
				t.Fatal(err)
			}
			if reserved != 0 {
				t.Fatalf("warm runners reserved ahead of a queued request = %d, want 0", reserved)
			}
			// The next pass dispatches the request.
			w.l.Engine.Pass(ctx, w.org.ID)
			if s := w.session(t, sessionID); s.GetRunnerId() == "" {
				t.Fatalf("request did not get a runner on the next pass: %v", s)
			}
		})
	}
}
