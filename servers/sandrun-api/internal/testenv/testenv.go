// SPDX-License-Identifier: FSL-1.1-ALv2

// Package testenv runs the wired control plane in process for integration
// tests: a fresh Postgres database (SANDRUN_TEST_DATABASE_URL, see dbtest), an
// HTTP/2 test server, a settable clock, a fake Logto validator, a random
// secrets keyring and Connect clients that authenticate as users or with
// personal API keys. Later layers add their services with WithExtension and
// their fakes (OwnSand and GitHub) next to this package.
package testenv

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	accounts "github.com/delinoio/mono/protos/delino/accounts/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/internal/clientaddr"
	"github.com/delinoio/mono/servers/internal/dbfixture"
	"github.com/delinoio/mono/servers/internal/logtojwt"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/internal/usage"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/auth"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db"
	"github.com/delinoio/mono/servers/sandrun-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/link"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandrun-api/internal/work"
)

// UserTokenPrefix marks a fake Logto access token: the rest is the user ID.
const UserTokenPrefix = "test-user-token."

// fakeLogto accepts tokens of the form UserTokenPrefix + sub.
type fakeLogto struct{}

func (fakeLogto) Validate(_ context.Context, raw string) (logtojwt.Token, error) {
	if sub, ok := strings.CutPrefix(raw, UserTokenPrefix); ok && sub != "" {
		return logtojwt.Token{Subject: sub}, nil
	}
	return logtojwt.Token{}, auth.ErrInvalidToken
}

// Clock is a settable test clock.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// Now returns the current test time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// SafeBuffer is a concurrency-safe log sink.
type SafeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *SafeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns everything written so far.
func (b *SafeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Env is a running control plane.
type Env struct {
	T      testing.TB
	DB     *db.DB
	App    *app.App
	Server *httptest.Server
	Clock  *Clock
	Logs   *SafeBuffer
	// SecretKey is the key of the test keyring.
	SecretKey      secrets.Key
	requests       *RequestTracker
	stopBackground func()
	stop           func()
}

// Option changes the app options before New wires the app.
type Option func(*app.Options)

// WithExtension adds a later layer (or a test fake of one).
func WithExtension(ext app.Extension) Option {
	return func(o *app.Options) { o.Extensions = append(o.Extensions, ext) }
}

// WithDisplayNames wires the source that ListMembers reads member display
// names from.
func WithDisplayNames(source api.DisplayNameSource) Option {
	return func(o *app.Options) { o.DisplayNames = source }
}

// WithLayers wires every layer of sandrun-api with the fake OwnSand API and
// fills out with the shared parts. The engine uses short intervals.
func WithLayers(fake *ownsandfake.Fake, out *layers.Layers) Option {
	return WithLayerOptions(layers.Options{OwnSand: fake}, out)
}

// FastWorkTiming returns engine intervals for tests.
func FastWorkTiming() work.Timing {
	return work.Timing{PassInterval: 200 * time.Millisecond, ReconcileInterval: 100 * time.Millisecond, SandboxPoll: 50 * time.Millisecond,
		StartTimeout: time.Minute, GaugeInterval: 100 * time.Millisecond, CreateTimeout: time.Second}
}

// WithLayerOptions is WithLayers with explicit layer options; empty fields
// get test defaults.
func WithLayerOptions(opts layers.Options, out *layers.Layers) Option {
	if opts.WorkTiming == nil {
		t := FastWorkTiming()
		opts.WorkTiming = &t
	}
	return func(o *app.Options) {
		opts.LinkFixture = link.WithManualLinks
		o.Extensions = append(o.Extensions, layers.Extensions(opts, out)...)
	}
}

// WithLimits replaces the generous test rate limits.
func WithLimits(l api.Limits) Option {
	return func(o *app.Options) { o.Limits = &l }
}

// WithPoolCapacityAtLeast raises the application pool limit for this fixture.
func WithPoolCapacityAtLeast(t testing.TB, capacity int32) Option {
	t.Helper()
	return func(o *app.Options) {
		t.Helper()
		cfg := o.DB.Pool.Config()
		if cfg.MaxConns >= capacity {
			return
		}
		cfg.MaxConns = capacity
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(ctx); err != nil {
			t.Fatal(err)
		}
		o.DB = &db.DB{Pool: pool}
	}
}

// WithCommitFault routes the application pool's connections through fault,
// which can lose the reply of a COMMIT. The application gets its own pool on
// the same database; Env.DB keeps the unmodified pool for reads.
func WithCommitFault(t testing.TB, fault *dbfixture.CommitFault) Option {
	t.Helper()
	return func(o *app.Options) {
		t.Helper()
		cfg := o.DB.Pool.Config()
		fault.Install(cfg)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(ctx); err != nil {
			t.Fatal(err)
		}
		o.DB = &db.DB{Pool: pool}
	}
}

// WithQueryTracer attaches tracer to every connection of the application pool,
// so that a test can observe or briefly hold a statement that the server sends
// (pgx calls TraceQueryStart in the request's goroutine with the request
// context, before it sends the statement). The application gets its own pool
// on the same database; Env.DB keeps the unmodified pool, so the fixture
// connections that copy its configuration do not run the tracer.
func WithQueryTracer(t testing.TB, tracer pgx.QueryTracer) Option {
	t.Helper()
	return func(o *app.Options) {
		t.Helper()
		cfg := o.DB.Pool.Config()
		cfg.ConnConfig.Tracer = tracer
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(ctx); err != nil {
			t.Fatal(err)
		}
		o.DB = &db.DB{Pool: pool}
	}
}

// GenerousLimits returns limits that tests do not hit unless they test them.
func GenerousLimits(now func() time.Time) api.Limits {
	return api.Limits{
		PerPrefix:    ratelimit.New(1000, 1000, now),
		PerUser:      ratelimit.New(1000, 1000, now),
		PerClient:    ratelimit.New(1000, 1000, now),
		PerDelegated: ratelimit.New(1000, 1000, now),
	}
}

// New starts a control plane on a fresh database. It skips the test when no
// test database is configured.
func New(t testing.TB, opts ...Option) *Env {
	t.Helper()
	database := dbtest.New(t)
	key, err := secrets.GenerateKey("test")
	if err != nil {
		t.Fatal(err)
	}
	return start(t, database, &Clock{now: time.Now().UTC().Truncate(time.Millisecond)}, key, opts)
}

// NewReplica starts another instance against this environment's database.
func (e *Env) NewReplica(t testing.TB, opts ...Option) *Env {
	t.Helper()
	database, err := dbtest.OpenWithin(t.Context(), e.DB.Pool.Config().ConnString(), dbtest.OpenTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	return start(t, database, e.Clock, e.SecretKey, opts)
}

func start(t testing.TB, database *db.DB, clock *Clock, key secrets.Key, opts []Option) *Env {
	t.Helper()
	logs := &SafeBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	keyring, err := secrets.NewKeyring(key)
	if err != nil {
		t.Fatal(err)
	}
	limits := GenerousLimits(clock.Now)
	o := app.Options{
		Billing: jobBilling{usage.New("", "", "", "", accounts.ServiceId_SERVICE_ID_SANDRUN, accounts.Meter_METER_SANDRUN_CI_JOB)},
		DB:      database,
		Logger:  logger,
		Now:     clock.Now,
		Logto:   fakeLogto{},
		Secrets: keyring,
		Limits:  &limits,
		// Tests connect to the server directly, so the TCP peer is the client.
		ClientAddressMode: clientaddr.ModeDirect,
	}
	for _, opt := range opts {
		opt(&o)
	}
	a, err := app.NewFixture(o)
	if err != nil {
		t.Fatalf("wire app: %v", err)
	}
	requests := &RequestTracker{}
	srv := httptest.NewUnstartedServer(requests.Wrap(a.Handler()))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.Run(ctx)
	}()
	stopBackground := sync.OnceFunc(func() {
		cancel()
		<-done
	})
	stop := sync.OnceFunc(func() {
		stopBackground()
		srv.Close()
	})
	t.Cleanup(stop)
	return &Env{
		T: t, DB: database, App: a, Server: srv, Clock: clock, Logs: logs, SecretKey: key,
		requests: requests, stopBackground: stopBackground, stop: stop,
	}
}

// WithT returns a view of e that reports failures of the setup helpers
// (NewOrg, Join, NewAPIKey, FailProgramExitCommits) on t instead of on the test
// that created e. Call it with the subtest's t so that a failing setup call
// fails and stops only that subtest and its siblings still run. The view shares
// the server, database and shutdown functions with e, and e keeps owning them:
// the cleanup still runs with the test that created e.
func (e *Env) WithT(t testing.TB) *Env {
	t.Helper()
	view := *e
	view.T = t
	return &view
}

// StopBackground stops the lease loop and waits for it to release the lease.
// The HTTP server and database stay open.
func (e *Env) StopBackground() { e.stopBackground() }

// Stop shuts down this instance and leaves its database open for a replica.
func (e *Env) Stop() { e.stop() }

// FailProgramExitCommits makes PostgreSQL abort transactions that move a
// runner to DELETING for WORK_DONE. The returned function restores commits.
func (e *Env) FailProgramExitCommits() func() {
	e.T.Helper()
	ctx := e.T.Context()
	if _, err := e.DB.Pool.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION fail_program_exit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected program exit commit failure' USING ERRCODE = '40001';
		END;
		$$;
		CREATE CONSTRAINT TRIGGER fail_program_exit
			AFTER UPDATE ON runners DEFERRABLE INITIALLY DEFERRED
			FOR EACH ROW WHEN (NEW.state = %d AND NEW.end_reason = %d)
			EXECUTE FUNCTION fail_program_exit();`,
		sandrunv1.RunnerState_RUNNER_STATE_DELETING, sandrunv1.RunnerEndReason_RUNNER_END_REASON_WORK_DONE)); err != nil {
		e.T.Fatal(err)
	}
	return func() {
		e.T.Helper()
		if _, err := e.DB.Pool.Exec(ctx, `
			DROP TRIGGER fail_program_exit ON runners;
			DROP FUNCTION fail_program_exit();`); err != nil {
			e.T.Fatal(err)
		}
	}
}

// Clients are the Connect clients of one credential.
type Clients struct {
	Organization sandrunv1connect.OrganizationServiceClient
	Member       sandrunv1connect.MemberServiceClient
	APIKey       sandrunv1connect.ApiKeyServiceClient
	Audit        sandrunv1connect.AuditServiceClient
	DevSession   sandrunv1connect.DevSessionServiceClient
	OwnSandLink  sandrunv1connect.OwnSandLinkServiceClient
	Profile      sandrunv1connect.RunnerProfileServiceClient
	Work         sandrunv1connect.WorkServiceClient
	GitHub       sandrunv1connect.GitHubServiceClient
	// HTTP sends plain requests with the same credential.
	HTTP *http.Client
}

type bearerTransport struct {
	token string
	next  http.RoundTripper
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return b.next.RoundTrip(r)
}

// Bearer returns clients that send token as the bearer credential (empty:
// no credential).
func (e *Env) Bearer(token string) *Clients { return e.BearerWithTimeout(token, 0) }

// BearerWithTimeout is Bearer with a request timeout on the HTTP client (zero:
// none). The timeout ends a stalled request without a deadline on the request
// context, so the caller keeps control of the Connect-Timeout-Ms header that a
// context deadline would set.
func (e *Env) BearerWithTimeout(token string, timeout time.Duration) *Clients {
	hc := &http.Client{Transport: bearerTransport{token: token, next: e.Server.Client().Transport}, Timeout: timeout}
	url := e.Server.URL
	return &Clients{
		Organization: sandrunv1connect.NewOrganizationServiceClient(hc, url),
		Member:       sandrunv1connect.NewMemberServiceClient(hc, url),
		APIKey:       sandrunv1connect.NewApiKeyServiceClient(hc, url),
		Audit:        sandrunv1connect.NewAuditServiceClient(hc, url),
		DevSession:   sandrunv1connect.NewDevSessionServiceClient(hc, url),
		OwnSandLink:  sandrunv1connect.NewOwnSandLinkServiceClient(hc, url),
		Profile:      sandrunv1connect.NewRunnerProfileServiceClient(hc, url),
		Work:         sandrunv1connect.NewWorkServiceClient(hc, url),
		GitHub:       sandrunv1connect.NewGitHubServiceClient(hc, url),
		HTTP:         hc,
	}
}

// User returns clients that authenticate as the Logto user sub.
func (e *Env) User(sub string) *Clients { return e.Bearer(UserTokenPrefix + sub) }

// Org is an organization with one owner, one admin and one member.
type Org struct {
	ID                   string
	Owner, Admin, Member string
}

// fixtureRPCTimeout bounds each fixture helper (NewOrg, Join, NewAPIKey and
// their Context variants). The Env clients have no HTTP timeout, so without
// the bound a stalled control plane would block the test until the package
// test deadline and skip its deferred cleanup.
var fixtureRPCTimeout = 30 * time.Second

// FixtureRPCTimeout returns the budget that each fixture helper uses for one
// operation. Tests that call RPCs or run queries directly use it as the upper
// bound of each of their own operations.
func FixtureRPCTimeout() time.Duration { return fixtureRPCTimeout }

// fixtureContext derives the helper context from parent and applies
// fixtureRPCTimeout. A shorter deadline on parent stays effective.
func fixtureContext(parent context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, fixtureRPCTimeout)
}

// NewOrg creates an organization owned by owner and adds the users
// owner+"-admin" and owner+"-member" through invitations. It is bounded by the
// test context and fixtureRPCTimeout; use NewOrgContext to pass a budget.
func (e *Env) NewOrg(owner string) Org {
	e.T.Helper()
	return e.NewOrgContext(e.T.Context(), owner)
}

// NewOrgContext is NewOrg with a caller context. A failure or an expired
// context fails the test through Fatalf.
func (e *Env) NewOrgContext(parent context.Context, owner string) Org {
	e.T.Helper()
	ctx, cancel := fixtureContext(parent)
	defer cancel()
	resp, err := e.User(owner).Organization.CreateOrganization(ctx, connect.NewRequest(&sandrunv1.CreateOrganizationRequest{Name: owner + " org"}))
	if err != nil {
		e.T.Fatalf("create organization: %v", err)
	}
	org := Org{ID: resp.Msg.GetOrganization().GetOrganizationId(), Owner: owner, Admin: owner + "-admin", Member: owner + "-member"}
	e.JoinContext(ctx, org.ID, owner, org.Admin, sandrunv1.Role_ROLE_ADMIN)
	e.JoinContext(ctx, org.ID, owner, org.Member, sandrunv1.Role_ROLE_MEMBER)
	return org
}

// Join makes user a member with role through an invitation of inviter. It is
// bounded by the test context and fixtureRPCTimeout; use JoinContext to pass a
// budget.
func (e *Env) Join(orgID, inviter, user string, role sandrunv1.Role) {
	e.T.Helper()
	e.JoinContext(e.T.Context(), orgID, inviter, user, role)
}

// JoinContext is Join with a caller context.
func (e *Env) JoinContext(parent context.Context, orgID, inviter, user string, role sandrunv1.Role) {
	e.T.Helper()
	ctx, cancel := fixtureContext(parent)
	defer cancel()
	inv, err := e.User(inviter).Member.CreateInvitation(ctx, connect.NewRequest(&sandrunv1.CreateInvitationRequest{OrganizationId: orgID, Role: role}))
	if err != nil {
		e.T.Fatalf("create invitation: %v", err)
	}
	if _, err := e.User(user).Member.AcceptInvitation(ctx, connect.NewRequest(&sandrunv1.AcceptInvitationRequest{InvitationSecret: inv.Msg.GetInvitationSecret()})); err != nil {
		e.T.Fatalf("accept invitation: %v", err)
	}
}

// NewAPIKey creates a personal API key of user and returns its ID and secret.
// It is bounded by the test context and fixtureRPCTimeout; use
// NewAPIKeyContext to pass a budget.
func (e *Env) NewAPIKey(orgID, user string) (string, string) {
	e.T.Helper()
	return e.NewAPIKeyContext(e.T.Context(), orgID, user)
}

// NewAPIKeyContext is NewAPIKey with a caller context.
func (e *Env) NewAPIKeyContext(parent context.Context, orgID, user string) (string, string) {
	e.T.Helper()
	ctx, cancel := fixtureContext(parent)
	defer cancel()
	resp, err := e.User(user).APIKey.CreateApiKey(ctx, connect.NewRequest(&sandrunv1.CreateApiKeyRequest{OrganizationId: orgID, Name: "agent"}))
	if err != nil {
		e.T.Fatalf("create api key: %v", err)
	}
	return resp.Msg.GetApiKey().GetApiKeyId(), resp.Msg.GetSecret()
}

// Code returns the Connect code of err, or 0 for nil.
func Code(err error) connect.Code {
	if err == nil {
		return 0
	}
	return connect.CodeOf(err)
}

// jobBilling approves fixture dispatch and keeps real usage in the test outbox.
type jobBilling struct{ *usage.Client }

func (jobBilling) Allow(context.Context, string) error            { return nil }
func (jobBilling) Run(ctx context.Context, _ *pgxpool.Pool) error { <-ctx.Done(); return nil }
