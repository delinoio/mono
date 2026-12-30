// SPDX-License-Identifier: FSL-1.1-ALv2

// Package layers lists the extensions of sandrun-api in their registration
// order, so cmd/sandrun-api and the integration tests wire the same layers. The
// order matters: hooks run in registration order, and the contract's
// clean-up order of organization deletion (requests, runners,
// GitHub links, credentials) follows it.
package layers

import (
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/github"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
	"github.com/delinoio/mono/servers/sandrun-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/profile"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// Options configures the layers.
type Options struct {
	// OwnSand builds the OwnSand clients of organizations.
	OwnSand        ownsandclient.Factory
	OwnSandRemoval link.RemovalOptions
	LinkFixture    link.Fixture
	// These timing options override the engine and stream durations for
	// tests. Zero values select the production values.
	WorkTiming       *work.Timing
	WatchQueueTiming work.WatchQueueTiming
	DevSessionTiming devsession.Timing
	// ReconcileDriverObserver observes driver decisions in integration fixtures.
	ReconcileDriverObserver func(runnerID string, registered bool)
	// WaitTimerFactory replaces the timers of the runner driver wait in
	// integration fixtures. Nil selects time.NewTimer.
	WaitTimerFactory work.WaitTimerFactory
	// GitHub configures the GitHub App layer; a nil Client leaves it off.
	GitHub github.Options
	// WindowsGuests sets profile.Rules.WindowsGuests. Only the in-process
	// tests that exercise Windows guests against a fake OwnSand set it.
	WindowsGuests bool
}

// Layers holds the shared parts of the wired layers, for tests.
type Layers struct {
	Metrics     *metrics.Metrics
	Links       *link.Links
	Profiles    *profile.Profiles
	Engine      *work.Engine
	DevSessions *devsession.Handler
	GitHub      *github.Layer
}

// Extensions returns the extensions; New fills out while it wires the app.
func Extensions(opts Options, out *Layers) []app.Extension {
	return []app.Extension{
		func(r *app.Registry) error {
			m, err := metrics.New(r.Service.Metrics)
			if err != nil {
				return err
			}
			out.Metrics = m
			// Delivery IDs of every webhook sender are kept for 7 days.
			r.AddDailyJob(webhook.RetentionJob(r.Service.DB))
			out.Links = link.Register(r, opts.OwnSand, m, opts.OwnSandRemoval, opts.LinkFixture)
			rules := profile.DefaultRules()
			rules.WindowsGuests = opts.WindowsGuests
			out.Profiles = profile.Register(r, out.Links, rules)
			timing := work.DefaultTiming()
			if opts.WorkTiming != nil {
				timing = *opts.WorkTiming
			}
			out.Engine = work.Register(r, out.Links, out.Profiles, m, timing, opts.WatchQueueTiming)
			out.Engine.SetReconcileDriverObserver(opts.ReconcileDriverObserver)
			out.Engine.SetWaitTimerFactory(opts.WaitTimerFactory)
			out.DevSessions = devsession.Register(r, out.Engine, opts.DevSessionTiming)
			out.GitHub = github.Register(r, out.Engine, m, opts.GitHub)
			return nil
		},
	}
}
