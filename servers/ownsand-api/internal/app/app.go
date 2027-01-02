// SPDX-License-Identifier: FSL-1.1-ALv2

// Package app wires the control plane: the Connect handlers, the
// interceptors and the background workers. cmd/ownsand-api and the
// in-process integration tests both build it.
package app

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/delinoio/mono/go/uuidv7"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/clientaddr"
	"github.com/delinoio/mono/servers/internal/requesttrace"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/janitor"
	"github.com/delinoio/mono/servers/ownsand-api/internal/lease"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
	"github.com/delinoio/mono/servers/ownsand-api/internal/releases"
	"github.com/delinoio/mono/servers/ownsand-api/internal/server"
)

// Options configures the control plane.
type Options struct {
	Directory           api.Directory
	SandRunClientID     string
	ActForUserClientIDs []string
	DB                  *db.DB
	Logger              *slog.Logger
	Now                 func() time.Time
	// CommandElapsed overrides the elapsed-time source of the command
	// retention window; nil selects the process monotonic clock (tests).
	CommandElapsed func() time.Duration

	Logto api.TokenValidator

	// SyncAgentReleases enables the production release host. In-process
	// tests supply their own release rows and must not contact that host.
	SyncAgentReleases bool

	// NonceKey and NonceKeyPrevious authenticate device nonces. A nil
	// NonceKey selects a random key for this process.
	NonceKey         []byte
	NonceKeyPrevious []byte

	CORSOrigins []string
	// ClientAddressMode selects the source of the client address for rate
	// limits. The zero value gives requests no client address.
	ClientAddressMode clientaddr.Mode

	DisplayNames api.DisplayNameSource
	// Limits overrides the default rate limits (tests).
	Limits *api.Limits
	// JanitorInterval is the retention job interval; zero selects the
	// default.
	JanitorInterval time.Duration

	// STUNURLs are sent to agents and callers.
	STUNURLs []string
	// RelayOrigin is the relay host origin that AuthorizeRelay sends to
	// callers; empty keeps relay requests on the origin that callers use.
	RelayOrigin string
	// Objects signs snapshot part URLs; nil disables exports.
	Objects               objectstore.Store
	SnapshotPartSizeBytes int64
	// AllowTestRuntimePlacement lets creates use devices that run the
	// nonisolating process test runtime. Only a test stack sets it.
	AllowTestRuntimePlacement bool
	// Timing overrides the contract durations (tests).
	Timing *api.Timing
	// NewOrgQuotas overrides the default new-organization quotas (tests).
	NewOrgQuotas *api.NewOrgQuotas
	// ExportVerifyTicks overrides the verifier ticker for tests.
	ExportVerifyTicks <-chan time.Time
	// InstanceID names this instance in the lease; empty selects a new
	// UUID v7.
	InstanceID string
	// LeaseDeadlineNow is the clock of the local lease ownership deadline;
	// nil selects the real clock (tests).
	LeaseDeadlineNow func() time.Time
	// LeaseRenew and LeaseRenewTicks override lease renewal in tests.
	LeaseRenew      lease.RenewHook
	LeaseRenewTicks <-chan time.Time

	// RelayLimits and RelayTiming override the relay limits and durations
	// (tests).
	RelayLimits *relay.Limits
	RelayTiming *api.RelayTiming
	// RelayClock overrides the clock of agent relay connections (tests).
	RelayClock relay.Clock

	// UsageClient is the Delino Accounts UsageService client: it reports
	// metered usage, polls billing statuses and changes billing links.
	UsageClient accountsv1connect.UsageServiceClient
	// BillingUnlinkContext controls immediate post-commit unlinks. A nil
	// context gives those attempts only their own timeout.
	BillingUnlinkContext context.Context
	// BillingTiming overrides the metering intervals (tests).
	BillingTiming *billing.Timing
	// BillingStatusTiming overrides the billing status worker intervals
	// (tests).
	BillingStatusTiming *billing.StatusTiming
	// BillingEnforceInterval is the interval of the suspension worker; zero
	// selects the default (tests).
	BillingEnforceInterval time.Duration
	// ManualBillingEnforcement leaves passes to the caller, even when a
	// status change queues a kick (tests).
	ManualBillingEnforcement bool
	// ManualBillingLinkPresence leaves billing link presence scans to the
	// caller, so the scan at worker start cannot race a fixture that stages
	// its own scan (tests).
	ManualBillingLinkPresence bool
	// ManualBillingStatusPoll leaves billing status polls to the caller, so
	// the poll at worker start cannot consume a status feed that a fixture
	// stages for its own polls (tests).
	ManualBillingStatusPoll bool
	// ManualBillingUnlinkRetry leaves pending billing unlink retries to the
	// caller, so the worker cannot take a due unlink before the RPC or the
	// explicit retry that a fixture stages (tests).
	ManualBillingUnlinkRetry bool
	// Metrics provides the meters of the control plane metrics; nil records
	// none.
	Metrics metric.MeterProvider
	// TracerProvider creates the server span of each request; nil records
	// none.
	TracerProvider trace.TracerProvider
}

// App is a wired control plane.
type App struct {
	opts    Options
	Service *api.Service
	Lease   *lease.Lease
	Control *api.Control
	Plane   *api.DataPlane
	// Metering meters billable usage and reports it.
	Metering *billing.Metering
	// Billing is the billing status cache and its worker.
	Billing *billing.Statuses
	// Enforcer pauses and resumes sandboxes for billing.
	Enforcer *api.BillingEnforcer
	handler  http.Handler
}

// New wires the control plane.
func New(opts Options) (*App, error) {
	if opts.Directory == nil || opts.UsageClient == nil || opts.SandRunClientID == "" {
		return nil, errors.New("app: Accounts directory, usage client and SandRun client ID are required")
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
	if opts.JanitorInterval == 0 {
		opts.JanitorInterval = janitor.DefaultInterval
	}
	key := opts.NonceKey
	if key == nil {
		key = make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		opts.Logger.Warn("nonce_key_ephemeral", slog.String("detail", "NONCE_KEY is unset; nonces are valid only in this process"))
	}
	limits := api.DefaultLimits(opts.Now)
	if opts.Limits != nil {
		limits = *opts.Limits
	}
	timing := api.DefaultTiming()
	if opts.Timing != nil {
		timing = *opts.Timing
	}
	newOrgQuotas := api.DefaultNewOrgQuotas()
	if opts.NewOrgQuotas != nil {
		newOrgQuotas = *opts.NewOrgQuotas
	}
	if opts.InstanceID == "" {
		id, err := uuidv7.NewString()
		if err != nil {
			return nil, err
		}
		opts.InstanceID = id
	}
	if opts.SnapshotPartSizeBytes == 0 {
		opts.SnapshotPartSizeBytes = 64 << 20
	}
	svc := &api.Service{
		Directory: api.ObserveDirectory(opts.Directory, opts.Logger), SandRunClientID: opts.SandRunClientID,
		ActForUserClientIDs:   opts.ActForUserClientIDs,
		DB:                    opts.DB,
		Logger:                opts.Logger,
		Now:                   opts.Now,
		CommandElapsed:        opts.CommandElapsed,
		Nonces:                auth.NewNonceIssuer(key, opts.NonceKeyPrevious, opts.Now),
		Limits:                limits,
		DisplayNames:          opts.DisplayNames,
		Hub:                   hub.New(),
		Objects:               opts.Objects,
		STUNURLs:              opts.STUNURLs,
		RelayOrigin:           opts.RelayOrigin,
		SnapshotPartSizeBytes: opts.SnapshotPartSizeBytes,
		Timing:                timing,
		NewOrgQuotas:          newOrgQuotas,
		BillingUnlinkContext:  opts.BillingUnlinkContext,

		AllowTestRuntimePlacement: opts.AllowTestRuntimePlacement,
	}
	if setup != nil {
		setup(svc)
	}
	if opts.DB != nil {
		svc.InitSandboxOrdering()
	}
	control := api.NewControl(svc)
	control.ExportVerifyTicks = opts.ExportVerifyTicks
	l := &lease.Lease{DB: opts.DB, InstanceID: opts.InstanceID, Logger: opts.Logger,
		DeadlineNow: opts.LeaseDeadlineNow, OnLose: control.LeaseLost,
		Renew: opts.LeaseRenew, RenewTicks: opts.LeaseRenewTicks}
	svc.Lease = l
	statuses := billing.NewStatuses(billing.StatusOptions{
		DB: opts.DB, Logger: opts.Logger, Now: opts.Now, Ownership: l.Ownership, WhileHeld: l.WhileHeld, Client: opts.UsageClient,
		Metrics: opts.Metrics, Timing: opts.BillingStatusTiming,
		ManualLinkPresence: opts.ManualBillingLinkPresence, ManualPoll: opts.ManualBillingStatusPoll,
		ManualUnlinkRetry: opts.ManualBillingUnlinkRetry,
	})
	svc.Billing = statuses
	enforcer := api.NewBillingEnforcer(svc, opts.BillingEnforceInterval)
	statuses.OnChange(enforcer.Kick)
	metering := billing.New(billing.Options{
		DB: opts.DB, Logger: opts.Logger, Now: opts.Now, Ownership: l.Ownership, Client: opts.UsageClient,
		Statuses: statuses, Metrics: opts.Metrics, Timing: opts.BillingTiming,
	})
	l.OnAcquire = func(ctx context.Context) {
		metering.WakeReporter()
		control.LeaseAcquired(ctx)
	}
	svc.Usage = metering
	relayLimits := relay.DefaultLimits()
	if opts.RelayLimits != nil {
		relayLimits = *opts.RelayLimits
	}
	relayTiming := api.DefaultRelayTiming()
	if opts.RelayTiming != nil {
		relayTiming = *opts.RelayTiming
	}
	plane := api.NewDataPlane(svc, relayLimits, relayTiming)
	plane.SetMetrics(opts.Metrics)
	authn := &api.Authenticator{Service: svc, Logto: opts.Logto}
	// WithReadMaxBytes runs before the interceptor chain, so an oversized or
	// inflated request ends with resource_exhausted before authentication
	// and before any rate limit token is taken.
	handlerOpts := []connect.HandlerOption{
		// The trace interceptor is first, so that it sees the result of the
		// others.
		connect.WithInterceptors(append([]connect.Interceptor{requesttrace.Interceptor()}, svc.Interceptors(authn, opts.ClientAddressMode)...)...),
		connect.WithReadMaxBytes(api.MaxRequestBytes),
	}

	var mounts []server.Mount
	add := func(path string, h http.Handler) { mounts = append(mounts, server.Mount{Path: path, Handler: h}) }
	// unary bounds the upload of the request body of the unary procedures of
	// a service. The RelayService request gate arms its own deadline and
	// RelayAgentService serves only a stream, so neither goes through it;
	// AgentService serves the Channel stream beside its unary RPCs, so the
	// stream is exempt by path.
	unary := func(path string, h http.Handler, streaming ...string) (string, http.Handler) {
		return path, api.UnaryReadDeadline(h, timing.UnaryBodyDeadline(), opts.Logger, streaming...)
	}
	if svc.Fixture != nil {
		add(unary(ownsandv1connect.NewOrganizationServiceHandler(svc.Fixture.Organizations, handlerOpts...)))
		add(unary(ownsandv1connect.NewMemberServiceHandler(svc.Fixture.Members, handlerOpts...)))
	} else {
		// The v1 schema still includes operations that Accounts now owns.
		_, organizations := ownsandv1connect.NewOrganizationServiceHandler(api.OrganizationHandler{Service: svc}, handlerOpts...)
		add(unary(ownsandv1connect.OrganizationServiceGetOrganizationProcedure, organizations))
		add(unary(ownsandv1connect.OrganizationServiceListOrganizationsProcedure, organizations))
	}
	add(unary(ownsandv1connect.NewApiKeyServiceHandler(api.APIKeyHandler{Service: svc}, handlerOpts...)))
	add(unary(ownsandv1connect.NewDeviceServiceHandler(api.DeviceHandler{Service: svc}, handlerOpts...)))
	agentPath, agentHandler := ownsandv1connect.NewAgentServiceHandler(api.AgentHandler{Service: svc}, handlerOpts...)
	_, agentHandler = unary(agentPath, agentHandler, ownsandv1connect.AgentServiceChannelProcedure)
	add(agentPath, api.WithStreamControl(agentHandler))
	add(unary(ownsandv1connect.NewWarmPoolServiceHandler(api.WarmPoolHandler{Service: svc}, handlerOpts...)))
	add(unary(ownsandv1connect.NewSandboxServiceHandler(api.SandboxHandler{Service: svc}, handlerOpts...)))
	add(unary(ownsandv1connect.NewSnapshotServiceHandler(api.SnapshotHandler{Service: svc}, handlerOpts...)))
	add(unary(ownsandv1connect.NewDataPathServiceHandler(api.DataPathHandler{DataPlane: plane}, handlerOpts...)))
	add(unary(ownsandv1connect.NewBillingServiceHandler(api.BillingHandler{Service: svc}, handlerOpts...)))
	// The relay gate arms transport deadlines from stream allocation, before
	// Connect reads the body or writes the response.
	relayOpts := append(slices.Clone(handlerOpts), connect.WithRequestGate(plane.RelayGate(authn, opts.ClientAddressMode)))
	relayPath, relayHandler := ownsandv1connect.NewRelayServiceHandler(api.RelayHandler{DataPlane: plane}, relayOpts...)
	add(relayPath, api.WithRelayResponseController(plane.MeterRelayEgress(relayHandler)))
	relayAgentPath, relayAgentHandler := ownsandv1connect.NewRelayAgentServiceHandler(api.RelayAgentHandler{DataPlane: plane, Clock: opts.RelayClock}, handlerOpts...)
	add(relayAgentPath, api.RelayAgentWriteInterrupt(relayAgentHandler))

	return &App{
		opts:     opts,
		Service:  svc,
		Lease:    l,
		Control:  control,
		Plane:    plane,
		Metering: metering,
		Billing:  statuses,
		Enforcer: enforcer,
		handler: requesttrace.Handler(opts.TracerProvider,
			server.NewHandler(server.Options{Logger: opts.Logger, CORSOrigins: opts.CORSOrigins, Mounts: mounts})),
	}, nil
}

// Handler returns the root HTTP handler.
func (a *App) Handler() http.Handler { return a.handler }

// Run runs the background workers until ctx ends and waits for them. The
// metering worker writes the remaining usage counts before Run returns.
func (a *App) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(5)
	go func() {
		defer wg.Done()
		janitor.Run(ctx, a.opts.DB, a.opts.Logger, a.opts.Now, a.opts.JanitorInterval, a.Control.ProcessedCursor)
	}()
	go func() {
		defer wg.Done()
		// Run releases the lease when ctx ends, which closes every agent
		// channel before the HTTP server drains.
		a.Lease.Run(ctx)
	}()
	go func() {
		defer wg.Done()
		a.Control.Run(ctx)
	}()
	go func() {
		defer wg.Done()
		a.Metering.Run(ctx)
	}()
	go func() {
		defer wg.Done()
		a.Billing.Run(ctx)
	}()
	wg.Go(func() { a.Service.QueueWorker(ctx) })
	wg.Go(func() { a.Service.WarmPoolWorker(ctx) })
	if a.Service.Directory != nil {
		wg.Go(func() { a.Service.DirectoryWorker(ctx) })
		wg.Go(func() { a.Plane.WatchDirectory(ctx) })
	}
	if a.opts.SyncAgentReleases {
		wg.Add(1)
		go func() {
			defer wg.Done()
			releases.Run(ctx, a.opts.DB, a.opts.Logger)
		}()
	}
	if !a.opts.ManualBillingEnforcement {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a.Enforcer.Run(ctx)
		}()
	}
	wg.Wait()
}

// FlushUsage writes the usage counts that are still in memory, for example
// the counts of RPCs that ended during the HTTP drain after Run returned.
func (a *App) FlushUsage(ctx context.Context) error { return a.Metering.Flush(ctx) }

// DrainUsage waits for usage producers to finish or ctx to end.
// See api.Service.DrainUsage. Call it after the HTTP
// server stopped and before FlushUsageFinal.
func (a *App) DrainUsage(ctx context.Context) error { return a.Service.DrainUsage(ctx) }

// FlushUsageFinal writes the usage counts that are still in memory and
// closes the usage recorder, so a count that arrives later is logged as
// dropped instead of being kept unseen. Call it once, as the last usage
// write before the process exits.
func (a *App) FlushUsageFinal(ctx context.Context) error { return a.Metering.FlushFinal(ctx) }
