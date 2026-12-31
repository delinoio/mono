// SPDX-License-Identifier: FSL-1.1-ALv2

// Package app wires the components of the control plane.
package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"

	"github.com/delinoio/mono/go/uuidv7"
	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/servers/internal/consolehttp"
	"github.com/delinoio/mono/servers/internal/logtomachine"
	"github.com/delinoio/mono/servers/internal/productaccess"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/analytics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/api"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/auth"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/config"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/events"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/jobs"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/lease"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/membership"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/metrics"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/notify"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/ownsand"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/server"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/transcripts"
)

// Options holds what the environment does not configure. The zero value of a
// field selects the production value. Tests replace the rest.
type Options struct {
	Meter   metric.MeterProvider // required
	Log     *slog.Logger         // required
	Bridges sessions.Bridges     // required

	Objects    transcripts.ObjectStore
	PushClient *http.Client

	Timing    sessions.Timing
	Intervals jobs.Intervals
	Watch     api.WatchTiming
}

// App is one instance of the control plane.
type App struct {
	handler   http.Handler
	hub       *events.Hub
	lease     *lease.Lease
	runner    *jobs.Runner
	pushes    *notify.Dispatcher
	analytics *analytics.Queue
	drain     func()
}

// New builds the instance. Deliveries of notifications end with ctx.
func New(ctx context.Context, c config.Config, d *db.DB, o Options) (*App, error) {
	if c.AccountsAPIURL == "" {
		return nil, errors.New("missing ACCOUNTS_API_URL")
	}
	m, err := metrics.New(o.Meter)
	if err != nil {
		return nil, errors.New("metric registration failed")
	}
	instance, err := uuidv7.NewString()
	if err != nil {
		return nil, err
	}
	if o.Objects == nil {
		o.Objects = &transcripts.R2Store{Endpoint: c.R2Endpoint, Bucket: c.R2Bucket, AccessKeyID: c.R2AccessKeyID, SecretAccessKey: c.R2SecretAccessKey}
	}
	if o.Timing == (sessions.Timing{}) {
		o.Timing = sessions.DefaultTiming()
	}
	if o.Intervals == (jobs.Intervals{}) {
		o.Intervals = jobs.DefaultIntervals()
	}
	if o.Watch == (api.WatchTiming{}) {
		o.Watch = api.DefaultWatchTiming()
	}
	tokens := logtomachine.New(c.LogtoTokenEndpoint, c.SandRunM2MClientID, c.SandRunM2MClientSecret, config.SandRunResource, "sandrun:act-for-user")
	client := sandrun.New(c.SandRunAPIOrigin, tokens, nil, o.Log)
	ownTokens := logtomachine.New(c.LogtoTokenEndpoint, c.SandRunM2MClientID, c.SandRunM2MClientSecret, config.OwnSandResource, "ownsand:act-for-user")
	ownClient, err := ownsand.New(c.OwnSandAPIURL, ownTokens, o.Log)
	if err != nil {
		return nil, err
	}
	hub := events.NewHub(d, o.Log)
	reader := &transcripts.Reader{DB: d, Store: o.Objects}
	pushes := notify.NewDispatcher(ctx, notify.New(d, c, o.PushClient))
	queue := analytics.NewQueue(analytics.Client{Host: c.PostHogHost, APIKey: c.PostHogAPIKey}, o.Log)
	service := &sessions.Service{DB: d, OwnSand: ownClient, EnableOwnSandSessions: c.EnableOwnSandSessions, SandRun: client, Keys: c.Keys, Metrics: m, Reader: reader, Bridges: o.Bridges, Log: o.Log, Timing: o.Timing, Notify: pushes.Notify,
		Uploader: &transcripts.ChunkUploader{DB: d, Store: o.Objects, OnFailure: m.R2FlushFailure}}
	draining := make(chan struct{})
	public := &api.Service{Draining: draining, DB: d, SandRun: client, Sessions: service, Reader: reader, Keys: c.Keys, VAPID: c.VAPID, Hub: hub, Limits: server.NewLimits(time.Now),
		Analytics: queue, Log: o.Log, InstanceID: instance, Watch: o.Watch,
		Tokens: auth.NewLogtoValidator(auth.LogtoConfig{Issuer: c.LogtoIssuer, JWKSURL: c.LogtoJWKSURL, Audience: c.LogtoAudience})}
	public.Directory = &membership.Directory{DB: d, Client: productaccess.New(c.AccountsAPIURL, c.LogtoTokenEndpoint, c.SandRunM2MClientID, c.SandRunM2MClientSecret, accounts.Product_PRODUCT_SANDCREW)}
	service.Directory = public.Directory
	return &App{
		drain:   sync.OnceFunc(func() { close(draining) }),
		handler: consolehttp.NewHandler(c.CORSOrigins, public.Handler()),
		hub:     hub, pushes: pushes, analytics: queue,
		lease: &lease.Lease{DB: d, InstanceID: instance, Logger: o.Log},
		runner: &jobs.Runner{DB: d, Sessions: service, Hub: hub, Keys: c.Keys, Metrics: m, Log: o.Log, Intervals: o.Intervals,
			Reconciler: &membership.Reconciler{DB: d, Sessions: service, Log: o.Log, Directory: public.Directory}},
	}, nil
}

// Handler serves the public endpoints.
func (a *App) Handler() http.Handler { return a.handler }

// Drain ends the open streams, so that the listener can stop.
func (a *App) Drain() { a.drain() }

// Run listens for changes and does the background work while this instance
// holds the lease. It returns after ctx ended and all work stopped.
func (a *App) Run(ctx context.Context) {
	var group sync.WaitGroup
	group.Go(func() { a.hub.Run(ctx) })
	group.Go(func() { a.lease.Run(ctx, a.runner.Run) })
	group.Wait()
	a.pushes.Wait()
	a.analytics.Wait()
}
