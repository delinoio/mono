// SPDX-License-Identifier: FSL-1.1-ALv2

// Package testenv runs the wired control plane in process for integration
// tests: a fresh Postgres database, an HTTP/2 test server and Connect
// clients that authenticate as users, API keys or devices.
package testenv

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
	"github.com/delinoio/mono/servers/ownsand-api/internal/config"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/objectstore"
)

// userTokenPrefix marks a fake Logto access token: the rest is the user ID.
const userTokenPrefix = "test-user-token."

// fakeLogto accepts tokens of the form userTokenPrefix + sub.
type fakeLogto struct{}

func (fakeLogto) Validate(_ context.Context, raw string) (string, error) {
	if sub, ok := strings.CutPrefix(raw, userTokenPrefix); ok && sub != "" {
		return sub, nil
	}
	return "", auth.ErrInvalidToken
}

// Clock is a settable test clock.
type Clock struct {
	mu  sync.Mutex
	now time.Time
	// elapsed is the monotonic reading that Advance moves with now and
	// StepWall leaves alone.
	elapsed time.Duration
}

// NewClock starts a test clock at the current wall time and zero elapsed time.
func NewClock() *Clock {
	return &Clock{now: time.Now().UTC().Truncate(time.Millisecond)}
}

// Now returns the current test time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward: wall time and elapsed time both pass.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.elapsed += d
	c.mu.Unlock()
}

// Elapsed returns the elapsed (monotonic) time of the clock, the source of
// the command retention window.
func (c *Clock) Elapsed() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.elapsed
}

// StepWall corrects the wall time by d (negative d steps it back) without
// elapsed time passing, as an NTP step or a manual clock change does.
func (c *Clock) StepWall(d time.Duration) {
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
	Logger *slog.Logger
	// Objects is the in-memory object store of snapshot exports.
	Objects *objectstore.Memory

	opts                        app.Options
	skipPeriodicRevocationSweep bool
	peer                        bool
	stop                        func()
	// baselineReady is the control event baseline check that the app wired
	// when it was built. WaitForChannelAdmission reads it instead of
	// Service.BaselineReady, which GateChannelAdmission replaces with a
	// wrapper that can pause the caller.
	baselineReady func() bool
	// admissionWait, when positive, replaces LeaseWaitTimeout as the bound of
	// the baseline wait of WaitForChannelAdmission. Tests of the failure path
	// set it to a short bound.
	admissionWait time.Duration
	// fixtureTimeout, when positive, replaces FixtureRPCTimeout as the bound
	// of one fixture helper. Tests of the stalled-setup path set it to a
	// short bound.
	fixtureTimeout time.Duration
	// leaseWaits tracks the lease wait goroutines that WaitForLease left
	// running after a timeout. leaseWaitsCleanup registers their join once.
	leaseWaits        sync.WaitGroup
	leaseWaitsCleanup sync.Once
	// writes observes the response writes of the agent channel streams (see
	// channelWrites). It lives as long as the Env, across restarts.
	writes channelWrites
}

// Option changes the app options before New wires the app.
type Option func(*app.Options)

// New starts a control plane on a fresh database. It skips the test when
// no test database is configured.
func New(t testing.TB, opts ...Option) *Env {
	t.Helper()
	return newEnv(t, nil, false, opts...)
}

// NewWithClock starts a control plane with a clock supplied by the caller.
// Use it when another fixture needs the same clock before the app starts.
// A nil clock selects a new clock.
func NewWithClock(t testing.TB, clock *Clock, opts ...Option) *Env {
	t.Helper()
	return newEnv(t, clock, false, opts...)
}

// NewWithoutPeriodicRevocationSweep starts a control plane whose background
// worker leaves session and revocation expiry to RPCs and explicit sweeps.
// Deferred enqueues retry only on explicit sweeps.
func NewWithoutPeriodicRevocationSweep(t testing.TB, opts ...Option) *Env {
	t.Helper()
	return newEnv(t, nil, true, opts...)
}

type withoutPeriodicRevocationSweep struct{ api.DataPathHooks }

func (withoutPeriodicRevocationSweep) SweepExpired(context.Context) {}

func newEnv(t testing.TB, clock *Clock, skipPeriodicRevocationSweep bool, opts ...Option) *Env {
	t.Helper()
	database := dbtest.New(t)
	if clock == nil {
		clock = NewClock()
	}
	logs := &SafeBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	// Generous limits so tests are not rate-limited unless they test it.
	limits := api.Limits{
		PerDevice: ratelimit.New(1000, 1000, clock.Now),
		PerPrefix: ratelimit.New(1000, 1000, clock.Now),
		PerClient: ratelimit.New(1000, 1000, clock.Now),
	}
	timing := api.Timing{
		HeartbeatTimeout: 45 * time.Second,
		CommandWait:      5 * time.Second,
		EventPoll:        50 * time.Millisecond,
		OfflineSweep:     100 * time.Millisecond,
		CleanupPoll:      time.Hour,
		ExportVerifyPoll: time.Hour,
		ImportWait:       10 * time.Second,
	}
	objects := objectstore.NewMemory(clock.Now)
	o := app.Options{
		DB:     database,
		Logger: logger,
		Now:    clock.Now,
		// The command retention window follows the test clock's elapsed
		// time, so Advance moves it and StepWall does not.
		CommandElapsed: clock.Elapsed,
		Logto:          fakeLogto{},
		Limits:         &limits,
		Timing:         &timing,
		// Tests connect to the server directly, so the TCP peer is the client.
		ClientAddressMode: config.ClientAddressDirect,
		Objects:           objects,
		STUNURLs:          []string{"stun:127.0.0.1:3478"},
		RelayTiming: &api.RelayTiming{Rotation: 3 * time.Second, Keepalive: 200 * time.Millisecond, Acceptance: time.Second,
			RequestDeadline: 2 * time.Second, GrantAck: time.Second, Signaling: 2 * time.Second},
	}
	for _, opt := range opts {
		opt(&o)
	}
	env := &Env{
		T: t, DB: database, Clock: clock, Logs: logs, Logger: logger, Objects: objects,
		opts: o, skipPeriodicRevocationSweep: skipPeriodicRevocationSweep,
	}
	env.start()
	return env
}

// start wires and runs an app from the stored options over the
// environment's database and replaces App and Server with it.
func (e *Env) start() {
	e.T.Helper()
	// Register the join before any other cleanup of this environment, so it
	// runs after them. A gate that GateChannelAdmission installed later
	// releases first, which lets a stalled lease wait goroutine end.
	e.leaseWaitsCleanup.Do(func() { e.T.Cleanup(e.leaseWaits.Wait) })
	a, err := app.New(e.opts)
	if err != nil {
		e.T.Fatalf("wire app: %v", err)
	}
	if e.skipPeriodicRevocationSweep {
		a.Service.DataPath = withoutPeriodicRevocationSweep{DataPathHooks: a.Service.DataPath}
	}
	e.baselineReady = a.Service.BaselineReady
	srv := httptest.NewUnstartedServer(e.writes.wrap(a.Handler()))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	stop := srv.Close
	if !e.peer {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			a.Run(ctx)
		}()
		stop = func() {
			// Run releases the lease and closes every agent channel when
			// ctx ends.
			cancel()
			<-done
			srv.Close()
		}
	}
	stop = sync.OnceFunc(stop)
	e.T.Cleanup(stop)
	e.App, e.Server, e.stop = a, srv, stop
}

// Restart replaces the control plane with a new instance over the same
// database and object store, as a control plane process restart does: the
// old instance releases its lease and closes every agent channel, and its
// in-memory state (agent channels, remembered commands) is gone. Clients
// and fake agents created before the restart are bound to the old server;
// create them again, or Connect a fake agent again, after it. A peer
// restarts without background workers.
func (e *Env) Restart() {
	e.T.Helper()
	e.Stop()
	e.start()
}

// Stop stops the background workers and closes the fixture's HTTP server.
func (e *Env) Stop() { e.stop() }

// StartPeer starts a second control plane instance over the same database
// and returns it as an Env: its own connection pool, service value and HTTP
// server, with the options of the first instance. The peer serves requests
// but never runs the lease, the agent channel owner or the background
// workers, so it behaves as an instance that does not hold the lease: a
// caller can send RPCs to it, while commands for agents and the billing
// worker stay with the first instance. Clients and fake agents of the first
// instance are not bound to it; create clients with the peer's Clients.
func (e *Env) StartPeer() *Env {
	e.T.Helper()
	d, err := db.Open(context.Background(), e.DB.Pool.Config().ConnString())
	if err != nil {
		e.T.Fatalf("open peer database pool: %v", err)
	}
	o := e.opts
	o.DB = d
	o.InstanceID = ""
	// Renewal controls for the original worker must not affect a peer.
	o.LeaseRenew = nil
	o.LeaseRenewTicks = nil
	// Keep the peer pool open across restarts. Instance cleanup closes each
	// server before this cleanup closes the pool.
	e.T.Cleanup(d.Close)
	peer := &Env{
		T: e.T, DB: d, Clock: e.Clock, Logs: e.Logs, Logger: e.Logger, Objects: e.Objects,
		opts: o, peer: true,
	}
	peer.start()
	return peer
}

// WithAccounts points usage reporting, the billing status poll and the
// billing RPCs at a fake delino-accounts API.
func WithAccounts(f *accountstest.Server) Option {
	return func(o *app.Options) { o.UsageClient = f.Client() }
}

// UserToken returns a fake Logto access token for userID.
func UserToken(userID string) string { return userTokenPrefix + userID }

// bearer adds an Authorization header to every request.
type bearer struct {
	token string
	extra http.Header
}

func (b bearer) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if b.token != "" {
			req.Header().Set("Authorization", "Bearer "+b.token)
		}
		for k, v := range b.extra {
			req.Header()[k] = v
		}
		return next(ctx, req)
	}
}

func (b bearer) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return func(ctx context.Context, spec connect.Spec) connect.StreamingClientConn {
		conn := next(ctx, spec)
		if b.token != "" {
			conn.RequestHeader().Set("Authorization", "Bearer "+b.token)
		}
		for k, v := range b.extra {
			conn.RequestHeader()[k] = v
		}
		return conn
	}
}

func (b bearer) WrapStreamingHandler(next connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return next
}

// Clients holds a Connect client of every service, authenticated with one
// credential.
type Clients struct {
	Organization ownsandv1connect.OrganizationServiceClient
	Member       ownsandv1connect.MemberServiceClient
	APIKey       ownsandv1connect.ApiKeyServiceClient
	Device       ownsandv1connect.DeviceServiceClient
	Agent        ownsandv1connect.AgentServiceClient
	Sandbox      ownsandv1connect.SandboxServiceClient
	Snapshot     ownsandv1connect.SnapshotServiceClient
	DataPath     ownsandv1connect.DataPathServiceClient
	Relay        ownsandv1connect.RelayServiceClient
	RelayAgent   ownsandv1connect.RelayAgentServiceClient
	Billing      ownsandv1connect.BillingServiceClient
}

// ClientsWith returns clients that send token as the bearer credential (no
// header when token is empty) and the extra headers.
func (e *Env) ClientsWith(token string, extra http.Header) *Clients {
	return e.ClientsWithHTTP(e.Server.Client(), token, extra)
}

// ClientsWithHTTP is ClientsWith over httpClient, for example a client whose
// transport observes the responses.
func (e *Env) ClientsWithHTTP(httpClient *http.Client, token string, extra http.Header) *Clients {
	opts := []connect.ClientOption{connect.WithInterceptors(bearer{token: token, extra: extra})}
	url := e.Server.URL
	return &Clients{
		Organization: ownsandv1connect.NewOrganizationServiceClient(httpClient, url, opts...),
		Member:       ownsandv1connect.NewMemberServiceClient(httpClient, url, opts...),
		APIKey:       ownsandv1connect.NewApiKeyServiceClient(httpClient, url, opts...),
		Device:       ownsandv1connect.NewDeviceServiceClient(httpClient, url, opts...),
		Agent:        ownsandv1connect.NewAgentServiceClient(httpClient, url, opts...),
		Sandbox:      ownsandv1connect.NewSandboxServiceClient(httpClient, url, opts...),
		Snapshot:     ownsandv1connect.NewSnapshotServiceClient(httpClient, url, opts...),
		DataPath:     ownsandv1connect.NewDataPathServiceClient(httpClient, url, opts...),
		Relay:        ownsandv1connect.NewRelayServiceClient(httpClient, url, opts...),
		RelayAgent:   ownsandv1connect.NewRelayAgentServiceClient(httpClient, url, opts...),
		Billing:      ownsandv1connect.NewBillingServiceClient(httpClient, url, opts...),
	}
}

// JSONDeviceClient returns a DeviceService client that speaks Connect with
// the protobuf JSON codec and sends token as the bearer credential.
func (e *Env) JSONDeviceClient(token string) ownsandv1connect.DeviceServiceClient {
	return ownsandv1connect.NewDeviceServiceClient(e.Server.Client(), e.Server.URL,
		connect.WithProtoJSON(), connect.WithInterceptors(bearer{token: token}))
}

// Clients returns clients with token as the bearer credential.
func (e *Env) Clients(token string) *Clients { return e.ClientsWith(token, nil) }

// User returns clients for a Logto user.
func (e *Env) User(userID string) *Clients { return e.Clients(UserToken(userID)) }

// Org is an organization with an owner, an admin, a member and an API key.
type Org struct {
	ID          string
	Owner       string
	Admin       string
	Member      string
	APIKey      string
	APIKeyID    string
	OwnerClient *Clients
}

// FixtureRPCTimeout bounds each organization fixture helper (NewOrg,
// NewUnlinkedOrg, Join and AllowBilling) and each device fixture helper
// (EnrollDevice, EnrollDeviceT, SessionCredential and SessionCredentialT) as a
// whole. The Env clients have no HTTP timeout and the billing update has no
// statement timeout, so without the bound a stalled control plane or a held
// row lock would block the test until the package test deadline and skip its
// deferred cleanup. A stalled stage ends the helper with a failure that names
// the stage, which lets the test cleanup run.
const FixtureRPCTimeout = 30 * time.Second

// fixtureContext derives the context of one fixture helper from the context of
// t, the handle that reports the failure of the helper, and applies the
// fixture bound. A shorter deadline on that context stays effective.
func (e *Env) fixtureContext(t testing.TB) (context.Context, context.CancelFunc) {
	timeout := FixtureRPCTimeout
	if e.fixtureTimeout > 0 {
		timeout = e.fixtureTimeout
	}
	return context.WithTimeout(t.Context(), timeout)
}

// NewOrg creates an organization owned by owner in good billing standing
// (see AllowBilling), invites an admin and a member and creates an API key.
// The whole setup is bounded by FixtureRPCTimeout.
func (e *Env) NewOrg(owner string) *Org {
	e.T.Helper()
	ctx, cancel := e.fixtureContext(e.T)
	defer cancel()
	org := e.newUnlinkedOrg(ctx, owner)
	e.allowBilling(ctx, org.ID)
	return org
}

// TestBillingAccountID is the billing account that AllowBilling links.
const TestBillingAccountID = "01900000-0000-7000-8000-00000000b111"

// AllowBilling links the organization to TestBillingAccountID in the status
// cache with the status ALLOWED, without delino-accounts, so the tests that
// do not test billing run as an organization in good standing.
//
// Workaround (test-only): the sync time is set far in the future, so the
// fake clock of a test can advance by more than the 1-hour fail-open age
// without logging billing_status_stale warnings. Billing tests that need a
// real sync time link through a fake delino-accounts instead; remove this
// when every test environment links through one.
//
// The update is bounded by FixtureRPCTimeout, so a held row lock fails the
// test instead of blocking it.
func (e *Env) AllowBilling(orgID string) {
	e.T.Helper()
	ctx, cancel := e.fixtureContext(e.T)
	defer cancel()
	e.allowBilling(ctx, orgID)
}

func (e *Env) allowBilling(ctx context.Context, orgID string) {
	e.T.Helper()
	if _, err := e.DB.Pool.Exec(ctx, `UPDATE organization_billing SET billing_account_id = $2, phase = $3, reason = $4,
		blocked_since = NULL, suspend_time = NULL, remote_blocked_since = NULL, status_sync_time = $5, status_sequence = 0, update_time = $6 WHERE organization_id = $1`,
		orgID, TestBillingAccountID, int16(ownsandv1.BillingPhase_BILLING_PHASE_ALLOWED), int16(ownsandv1.BillingReason_BILLING_REASON_UNSPECIFIED),
		time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), e.Clock.Now()); err != nil {
		e.T.Fatalf("allow billing: %v", err)
	}
}

// NewUnlinkedOrg is NewOrg without a billing link: the organization is
// blocked with ACCOUNT_REQUIRED from its creation, as a new organization
// is. The whole setup is bounded by FixtureRPCTimeout.
func (e *Env) NewUnlinkedOrg(owner string) *Org {
	e.T.Helper()
	ctx, cancel := e.fixtureContext(e.T)
	defer cancel()
	return e.newUnlinkedOrg(ctx, owner)
}

func (e *Env) newUnlinkedOrg(ctx context.Context, owner string) *Org {
	e.T.Helper()
	oc := e.User(owner)
	created, err := oc.Organization.CreateOrganization(ctx, connect.NewRequest(&ownsandv1.CreateOrganizationRequest{Name: "org of " + owner}))
	if err != nil {
		e.T.Fatalf("create organization: %v", err)
	}
	org := &Org{ID: created.Msg.GetOrganization().GetOrganizationId(), Owner: owner, Admin: owner + "-admin", Member: owner + "-member", OwnerClient: oc}
	e.join(ctx, org.ID, oc, org.Admin, ownsandv1.Role_ROLE_ADMIN)
	e.join(ctx, org.ID, oc, org.Member, ownsandv1.Role_ROLE_MEMBER)
	key, err := oc.APIKey.CreateApiKey(ctx, connect.NewRequest(&ownsandv1.CreateApiKeyRequest{OrganizationId: org.ID, Name: "ci"}))
	if err != nil {
		e.T.Fatalf("create api key: %v", err)
	}
	org.APIKey = key.Msg.GetApiKeySecret()
	org.APIKeyID = key.Msg.GetApiKey().GetApiKeyId()
	return org
}

// Join invites userID with role through inviter and accepts the invitation.
// Both calls are bounded together by FixtureRPCTimeout.
func (e *Env) Join(orgID string, inviter *Clients, userID string, role ownsandv1.Role) {
	e.T.Helper()
	ctx, cancel := e.fixtureContext(e.T)
	defer cancel()
	e.join(ctx, orgID, inviter, userID, role)
}

func (e *Env) join(ctx context.Context, orgID string, inviter *Clients, userID string, role ownsandv1.Role) {
	e.T.Helper()
	inv, err := inviter.Member.CreateInvitation(ctx, connect.NewRequest(&ownsandv1.CreateInvitationRequest{OrganizationId: orgID, Role: role}))
	if err != nil {
		e.T.Fatalf("create invitation: %v", err)
	}
	if _, err := e.User(userID).Member.AcceptInvitation(ctx, connect.NewRequest(&ownsandv1.AcceptInvitationRequest{InvitationSecret: inv.Msg.GetInvitationSecret()})); err != nil {
		e.T.Fatalf("accept invitation: %v", err)
	}
}

// Device is an enrolled test device with its key.
type Device struct {
	ID         string
	OrgID      string
	PrivateKey ed25519.PrivateKey
	Epoch      string
}

// EnrollDevice creates an enrollment token through admin and enrolls a new
// device.
func (e *Env) EnrollDevice(orgID string, admin *Clients, hostOS ownsandv1.HostOs, arch ownsandv1.Arch) *Device {
	e.T.Helper()
	return e.EnrollDeviceT(e.T, orgID, admin, hostOS, arch)
}

// EnrollDeviceT is EnrollDevice that reports a failure on t, which a subtest
// passes as its own handle so that the failure does not abort the parent. Both
// calls are bounded together by FixtureRPCTimeout and end with the context of
// t.
func (e *Env) EnrollDeviceT(t testing.TB, orgID string, admin *Clients, hostOS ownsandv1.HostOs, arch ownsandv1.Arch) *Device {
	t.Helper()
	ctx, cancel := e.fixtureContext(t)
	defer cancel()
	tok, err := admin.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: orgID, Ttl: durationpb.New(time.Hour)}))
	if err != nil {
		t.Fatalf("create enrollment token: %v", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := e.Clients("").Agent.Enroll(ctx, connect.NewRequest(&ownsandv1.EnrollRequest{
		EnrollmentToken: tok.Msg.GetEnrollmentToken(), PublicKey: pub, Name: "host", HostOs: hostOS, Arch: arch, AgentVersion: "1.0.0",
	}))
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	epoch, _ := uuidv7.NewString()
	return &Device{ID: resp.Msg.GetDeviceId(), OrgID: orgID, PrivateKey: priv, Epoch: epoch}
}

// Sign returns the device signature of purpose followed by nonce.
func (d *Device) Sign(purpose string, nonce []byte) []byte {
	return ed25519.Sign(d.PrivateKey, append([]byte(purpose), nonce...))
}

// Authenticate runs CreateChallenge and Authenticate for the device. It sets
// no deadline: a test that asserts on the result owns that. Fixture setup uses
// SessionCredentialT, which is bounded.
func (e *Env) Authenticate(d *Device) (*ownsandv1.AuthenticateResponse, error) {
	return e.authenticate(context.Background(), d)
}

// authenticate is Authenticate under ctx. An error names the stage that failed
// and wraps the Connect error, so Code still reads it.
func (e *Env) authenticate(ctx context.Context, d *Device) (*ownsandv1.AuthenticateResponse, error) {
	c := e.Clients("")
	ch, err := c.Agent.CreateChallenge(ctx, connect.NewRequest(&ownsandv1.CreateChallengeRequest{DeviceId: d.ID}))
	if err != nil {
		return nil, fmt.Errorf("create challenge: %w", err)
	}
	nonce := ch.Msg.GetNonce()
	resp, err := c.Agent.Authenticate(ctx, connect.NewRequest(&ownsandv1.AuthenticateRequest{
		DeviceId: d.ID, Nonce: nonce, Signature: d.Sign(auth.PurposeAuthenticate, nonce), StateEpoch: d.Epoch,
	}))
	if err != nil {
		return nil, fmt.Errorf("authenticate: %w", err)
	}
	return resp.Msg, nil
}

// SessionCredential authenticates the device and returns its `osd_`
// credential. A failure ends the test of the environment.
func (e *Env) SessionCredential(d *Device) string {
	e.T.Helper()
	return e.SessionCredentialT(e.T, d)
}

// SessionCredentialT is SessionCredential that reports a failure on t. A
// fake agent that connects on its own goroutine passes its own handle, so
// the failure ends that goroutine through the handle and is not raised on the
// test handle away from the test goroutine. CreateChallenge and Authenticate
// are bounded together by FixtureRPCTimeout and end with the context of t.
func (e *Env) SessionCredentialT(t testing.TB, d *Device) string {
	t.Helper()
	ctx, cancel := e.fixtureContext(t)
	defer cancel()
	resp, err := e.authenticate(ctx, d)
	if err != nil {
		t.Fatalf("authenticate device: %v", err)
	}
	if resp.GetSession() == nil {
		t.Fatalf("authenticate device: got a removal notice")
	}
	return resp.GetSession().GetDeviceSessionCredential()
}

// Code returns the Connect code of err, or 0 for nil.
func Code(err error) connect.Code {
	if err == nil {
		return 0
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Code()
	}
	return connect.CodeUnknown
}

// Discard is a logger that drops everything.
func Discard() *slog.Logger { return slog.New(slog.NewJSONHandler(io.Discard, nil)) }
