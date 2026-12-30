// SPDX-License-Identifier: FSL-1.1-ALv2

// Package app wires sandrun-api: the Connect handlers with their interceptors,
// the plain HTTP endpoints, the instance lease and the lease-scoped
// components. cmd/sandrun-api and the in-process integration tests both build
// it.
//
// Later layers plug in through Extensions. Each Extension receives a
// Registry, which gives it the shared *api.Service and lets it mount Connect
// services with the same interceptors, mount plain HTTP endpoints
// (webhooks), register lease-scoped components and daily jobs, and register
// membership end and organization deletion hooks. For example, the dev
// session layer would add to cmd/sandrun-api:
//
//	app.Options{..., Extensions: []app.Extension{devsession.Register}}
//
//	func Register(r *app.Registry) error {
//		h := &Handler{Service: r.Service}
//		r.Handle(sandrunv1connect.NewDevSessionServiceHandler(h, r.HandlerOptions()...))
//		r.OnMembershipEnd(api.MembershipEndHook{Name: "dev_sessions", InTx: h.endSessionsTx, AfterCommit: h.deleteSandboxes})
//		r.AddLeaseComponent(lease.ComponentFunc{ComponentName: "dev_session_reconciler", RunFunc: h.reconcile})
//		r.AddDailyJob(jobs.SQLJob(r.Service.DB, "ended_requests", "DELETE FROM requests WHERE ..."))
//		return nil
//	}
package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/clientaddr"
	"github.com/delinoio/mono/servers/internal/requesttrace"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/jobs"
	"github.com/delinoio/mono/servers/sandrun-api/internal/lease"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandrun-api/internal/server"
)

// Extension adds a later layer to the control plane. New calls each
// extension once, in order, after the core services are registered.
type Extension func(r *Registry) error

// Options configures the control plane.
type Options struct {
	Billing          api.Billing
	Directory        api.Directory
	SandCrewClientID string
	DB               *db.DB
	Logger           *slog.Logger
	Now              func() time.Time

	Logto   api.TokenValidator
	Secrets *secrets.Keyring

	CORSOrigins []string
	// ClientAddressMode selects the source of the client address for rate
	// limits. The zero value gives requests no client address.
	ClientAddressMode clientaddr.Mode

	DisplayNames api.DisplayNameSource
	// Limits overrides the default rate limits (tests).
	Limits *api.Limits
	// Metrics provides the meters of the SandRun metrics; nil records none.
	Metrics metric.MeterProvider
	// TracerProvider creates the server span of each request; nil records
	// none.
	TracerProvider trace.TracerProvider

	// InstanceID names this instance in the lease; empty selects a new
	// UUID v7.
	InstanceID string
	// LeaseDeadlineNow is the clock of the local lease ownership deadline;
	// nil selects the real clock (tests).
	LeaseDeadlineNow func() time.Time
	// DailyJobInterval overrides the 24-hour interval of the daily jobs
	// (tests).
	DailyJobInterval time.Duration

	// Extensions are the later layers.
	Extensions []Extension
}

// App is a wired control plane.
type App struct {
	Service *api.Service
	Lease   *lease.Lease
	handler http.Handler
}

// Registry collects what the core and the extensions add to the control
// plane. It is valid only during New.
type Registry struct {
	// Service holds the shared dependencies: the database, the logger, the
	// clock, the secrets keyring, the rate limits, the metrics and
	// Service.Authorize and the other helpers of package api.
	Service *api.Service
	// Lease reports whether this instance holds the lease (Lease.Held), for
	// work that must run only on the holder outside a lease component.
	Lease *lease.Lease

	handlerOptions []connect.HandlerOption
	mounts         []server.Mount
	patterns       map[string]bool
	// routes holds the built-in routes and every mounted pattern, so that
	// Handle finds a reserved or conflicting pattern before NewHandler
	// would panic on it.
	routes     *http.ServeMux
	supervisor *lease.Supervisor
	daily      *jobs.Daily
	err        error
}

// HandlerOptions returns the Connect handler options of every public
// service: the logging and authentication interceptors and the request size
// limit. Build every Connect handler with them; a handler without them
// would serve RPCs without authentication.
func (r *Registry) HandlerOptions() []connect.HandlerOption {
	return slices.Clone(r.handlerOptions)
}

// Handle mounts a handler on an http.ServeMux pattern. Use it with the path
// and handler that a generated sandrunv1connect.New...ServiceHandler returns,
// or for a plain HTTP endpoint such as "POST /webhooks/github", which must
// verify its sender itself and bound its body. A repeated, invalid, reserved
// (such as "GET /healthz") or conflicting pattern fails New.
func (r *Registry) Handle(pattern string, h http.Handler) {
	if r.err != nil {
		return
	}
	if r.patterns[pattern] {
		r.err = fmt.Errorf("app: pattern %q is registered twice", pattern)
		return
	}
	if err := server.Handle(r.routes, pattern, h); err != nil {
		r.err = fmt.Errorf("app: %w", err)
		return
	}
	r.patterns[pattern] = true
	r.mounts = append(r.mounts, server.Mount{Path: pattern, Handler: h})
}

// AddLeaseComponent registers a component that runs only while this
// instance holds the lease (see lease.Component).
func (r *Registry) AddLeaseComponent(c lease.Component) { r.supervisor.Add(c) }

// AddDailyJob registers a daily job of the lease holder (see jobs.Job).
func (r *Registry) AddDailyJob(j jobs.Job) { r.daily.Jobs = append(r.daily.Jobs, j) }

// OnMembershipEnd registers a membership end hook (see api.MembershipEndHook).
func (r *Registry) OnMembershipEnd(h api.MembershipEndHook) {
	r.Service.Hooks.MembershipEnd = append(r.Service.Hooks.MembershipEnd, h)
}

// OnOrganizationDeletion registers an organization deletion hook (see
// api.OrganizationDeletionHook). Register the hooks in the clean-up order
// of the contract.
func (r *Registry) OnOrganizationDeletion(h api.OrganizationDeletionHook) {
	r.Service.Hooks.OrganizationDeletion = append(r.Service.Hooks.OrganizationDeletion, h)
}

// registerCore mounts the services of the core layer and its daily job.
func registerCore(r *Registry) error {
	s := r.Service
	r.AddLeaseComponent(lease.ComponentFunc{ComponentName: "usage", RunFunc: func(ctx context.Context) error { return s.Billing.Run(ctx, s.DB.Pool) }})
	if s.Directory != nil {
		r.AddLeaseComponent(lease.ComponentFunc{ComponentName: "directory", RunFunc: s.DirectoryWorker})
	}
	if s.Fixture != nil {
		r.Handle(sandrunv1connect.NewOrganizationServiceHandler(s.Fixture.Organizations, r.HandlerOptions()...))
		r.Handle(sandrunv1connect.NewMemberServiceHandler(s.Fixture.Members, r.HandlerOptions()...))
	} else {
		// The v1 schema still includes operations that Accounts now owns.
		_, organizations := sandrunv1connect.NewOrganizationServiceHandler(api.OrganizationHandler{Service: s}, r.HandlerOptions()...)
		r.Handle(sandrunv1connect.OrganizationServiceGetOrganizationProcedure, organizations)
		r.Handle(sandrunv1connect.OrganizationServiceListOrganizationsProcedure, organizations)
		r.Handle(sandrunv1connect.OrganizationServiceUpdateOrganizationSettingsProcedure, organizations)
	}
	r.Handle(sandrunv1connect.NewApiKeyServiceHandler(api.APIKeyHandler{Service: s}, r.HandlerOptions()...))
	r.Handle(sandrunv1connect.NewAuditServiceHandler(api.AuditHandler{Service: s}, r.HandlerOptions()...))
	r.AddDailyJob(jobs.AuditRetention(s.DB))
	return nil
}

// New wires the control plane.
func New(opts Options) (*App, error) {
	if opts.Directory == nil || opts.Billing == nil || opts.SandCrewClientID == "" {
		return nil, fmt.Errorf("app: Accounts directory, billing and SandCrew client ID are required")
	}
	return build(opts, nil)
}

// NewFixture wires in-process database tests, including projection writers
// used to exercise migration, locking and cleanup of historical rows.
func NewFixture(opts Options) (*App, error) {
	if opts.Directory != nil {
		return build(opts, nil)
	}
	return build(opts, api.InstallProjectionFixture)
}

func build(opts Options, setup func(*api.Service)) (*App, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Secrets == nil {
		return nil, fmt.Errorf("app: a secrets keyring is required")
	}
	limits := api.DefaultLimits(opts.Now)
	if opts.Limits != nil {
		limits = *opts.Limits
	}
	if opts.InstanceID == "" {
		opts.InstanceID = api.NewID()
	}
	svc := &api.Service{
		Billing: opts.Billing, Directory: opts.Directory, SandCrewClientID: opts.SandCrewClientID,
		DB:           opts.DB,
		Logger:       opts.Logger,
		Now:          opts.Now,
		Secrets:      opts.Secrets,
		Limits:       limits,
		DisplayNames: opts.DisplayNames,
		Metrics:      opts.Metrics,
	}
	if setup != nil {
		setup(svc)
	}
	supervisor := &lease.Supervisor{Logger: opts.Logger}
	l := &lease.Lease{
		DB: opts.DB, InstanceID: opts.InstanceID, Logger: opts.Logger, DeadlineNow: opts.LeaseDeadlineNow,
		OnAcquire: func(ctx context.Context) {
			// The context ends at the confirmed expiry. Workers outlive it, so
			// do not start them once it has ended.
			if ctx.Err() != nil {
				return
			}
			supervisor.Start()
		},
		// Cancel the workers before the lease_lost log, which can block on its
		// sink; OnLose then waits until they return.
		OnLoseBegin: func() { supervisor.BeginStop() },
		OnLose:      supervisor.Stop,
		OnDrain:     supervisor.BeginStop,
	}
	// The worker context can end between the check of OnAcquire and the Run of
	// a component, before OnDrain cancels the components.
	supervisor.ShuttingDown = l.ShuttingDown
	daily := &jobs.Daily{Logger: opts.Logger, Now: opts.Now, Interval: opts.DailyJobInterval}
	authn := &api.Authenticator{Service: svc, Logto: opts.Logto}
	r := &Registry{
		Service: svc,
		Lease:   l,
		// WithReadMaxBytes runs before the interceptors, so an oversized
		// request ends with resource_exhausted before authentication. The
		// trace interceptor is first, so that it sees the result of the others.
		handlerOptions: []connect.HandlerOption{
			connect.WithInterceptors(append([]connect.Interceptor{requesttrace.Interceptor()}, svc.Interceptors(authn, opts.ClientAddressMode)...)...),
			connect.WithReadMaxBytes(api.MaxRequestBytes),
		},
		patterns:   map[string]bool{},
		routes:     server.NewMux(),
		supervisor: supervisor,
		daily:      daily,
	}
	for _, ext := range append([]Extension{registerCore}, opts.Extensions...) {
		if err := ext(r); err != nil {
			return nil, err
		}
		if r.err != nil {
			return nil, r.err
		}
	}
	// The daily jobs run as one lease component after the components of the
	// layers.
	supervisor.Add(daily)
	return &App{
		Service: svc,
		Lease:   l,
		handler: requesttrace.Handler(opts.TracerProvider,
			server.NewHandler(server.Options{Logger: opts.Logger, CORSOrigins: opts.CORSOrigins, Mounts: r.mounts})),
	}, nil
}

// Handler returns the root HTTP handler.
func (a *App) Handler() http.Handler { return a.handler }

// Run starts registered components when it acquires the lease. When ctx
// ends, it gives the components time to stop while renewing the lease.
// The HTTP server drains after Run releases the lease and returns.
func (a *App) Run(ctx context.Context) {
	a.Lease.Run(ctx)
}

// RunAfterStartup is Run for a process that can still be starting: it makes no
// first lease acquisition when startup is canceled before it.
func (a *App) RunAfterStartup(startup, ctx context.Context) {
	a.Lease.RunAfterStartup(startup, ctx)
}
