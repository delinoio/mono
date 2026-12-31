// SPDX-License-Identifier: FSL-1.1-ALv2

package app

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	rpc "github.com/delinoio/mono/protos/delino/sandcrew/v1/sandcrewv1connect"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/api"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/config"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/db/dbtest"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/jobs"

	"github.com/delinoio/mono/servers/sandcrew-api/internal/sandrun/sandrunfake"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/secrets"
	"github.com/delinoio/mono/servers/sandcrew-api/internal/sessions"
)

const (
	alice = "alice" // owner of the organization
	bob   = "bob"   // admin
	carol = "carol" // member
	dave  = "dave"  // no member

	claude  = pb.AgentVendor_AGENT_VENDOR_CLAUDE_CODE
	codex   = pb.AgentVendor_AGENT_VENDOR_OPENAI_CODEX
	apiKey  = "sk-canary-credential"
	keyText = "k1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
)

// store is an R2 bucket. Hooks run without its lock.
type store struct {
	mu        sync.Mutex
	objects   map[string][]byte
	beforePut func(context.Context, string) error
	failGet   bool
	failDel   bool
	deleted   []string
}

func (s *store) PutObject(ctx context.Context, key string, data []byte) error {
	s.mu.Lock()
	hook := s.beforePut
	s.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, key); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = bytes.Clone(data)
	return nil
}
func (s *store) GetObject(_ context.Context, key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if data, ok := s.objects[key]; ok && !s.failGet {
		return bytes.Clone(data), nil
	}
	return nil, fmt.Errorf("no object")
}
func (s *store) DeleteObject(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failDel {
		return fmt.Errorf("offline")
	}
	delete(s.objects, key)
	s.deleted = append(s.deleted, key)
	return nil
}
func (s *store) keys(session string) (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k := range s.objects {
		if strings.Contains(k, session) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}
func (s *store) hook(fn func(context.Context, string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.beforePut = fn
}

type logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.buf.Write(p) }
func (l *logs) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.buf.String() }

// records returns the log records with the message.
func (l *logs) records(msg string) (out []map[string]any) {
	for line := range strings.Lines(l.String()) {
		var r map[string]any
		if json.Unmarshal([]byte(line), &r) == nil && r["msg"] == msg {
			out = append(out, r)
		}
	}
	return out
}

type env struct {
	t        *testing.T
	db       *db.DB
	fake     *sandrunfake.Fake
	store    *store
	logs     *logs
	metrics  *sdkmetric.ManualReader
	meter    *sdkmetric.MeterProvider
	config   config.Config
	options  Options
	org      string
	profile  string
	key      *ecdsa.PrivateKey
	pushURL  string
	posthog  *logs
	posted   *atomic.Int32
	postCode *atomic.Int32

	mu       sync.Mutex
	url      string
	instance func()
}

type option func(*env)

// captureDefaultLogs includes messages from packages that use slog directly.
// Only serial tests that check those messages or scan all logs for leaks use it.
func captureDefaultLogs(e *env) {
	previous := slog.Default()
	slog.SetDefault(e.options.Log)
	e.t.Cleanup(func() { slog.SetDefault(previous) })
}

func newEnv(t *testing.T, opts ...option) *env {
	t.Helper()
	e := &env{t: t, db: dbtest.New(t), fake: sandrunfake.New(t), store: &store{objects: map[string][]byte{}}, logs: &logs{}, posthog: &logs{},
		org: dbtest.ID(t), profile: dbtest.ID(t), posted: &atomic.Int32{}, postCode: &atomic.Int32{}}
	e.postCode.Store(201)
	e.key, _ = ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	jwks, _ := json.Marshal(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &e.key.PublicKey, KeyID: "k", Algorithm: string(jose.ES384), Use: "sig"}}})
	logto := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/jwks" {
			_, _ = w.Write(jwks)
			return
		}
		id, secret, _ := r.BasicAuth()
		if id != "machine" || secret != "machine-secret-canary" || (r.FormValue("scope") != "sandrun:act-for-user" && r.FormValue("scope") != "accounts:product-access" && !(r.FormValue("scope") == "ownsand:act-for-user" && r.FormValue("resource") == config.OwnSandResource)) {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"access_token":%q,"expires_in":3600,"token_type":"Bearer"}`, sandrunfake.Token)
	}))
	t.Cleanup(logto.Close)
	push := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		e.posted.Add(1)
		w.WriteHeader(int(e.postCode.Load()))
	}))
	t.Cleanup(push.Close)
	posthog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(e.posthog, r.Body)
		_, _ = e.posthog.Write([]byte("\n"))
	}))
	t.Cleanup(posthog.Close)
	vapid, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	public, _ := vapid.PublicKey.Bytes()
	keys, err := secrets.ParseKeys(keyText)
	if err != nil {
		t.Fatal(err)
	}
	e.pushURL = push.URL
	e.config = config.Config{LogtoIssuer: "https://logto.test/oidc", LogtoJWKSURL: logto.URL + "/jwks", LogtoAudience: config.DefaultAudience,
		LogtoTokenEndpoint: logto.URL + "/token", SandRunM2MClientID: "machine", SandRunM2MClientSecret: "machine-secret-canary", SandRunAPIOrigin: e.fake.URL, AccountsAPIURL: e.fake.URL,
		Keys: keys, PostHogAPIKey: "phc_key", PostHogHost: posthog.URL,
		VAPID: &config.VAPID{PublicKey: base64.RawURLEncoding.EncodeToString(public), Subject: "mailto:ops@delino.io", PrivateKey: vapid}}
	e.metrics = sdkmetric.NewManualReader()
	e.meter = sdkmetric.NewMeterProvider(sdkmetric.WithReader(e.metrics))
	const fast = 40 * time.Millisecond
	e.options = Options{Meter: e.meter, Log: slog.New(slog.NewJSONHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})), Bridges: bridges{}, Objects: e.store, PushClient: push.Client(),

		Timing: sessions.Timing{Poll: fast, PausedPoll: fast, Evaluate: fast, BackoffMin: 5 * time.Millisecond, BackoffMax: 50 * time.Millisecond, Provision: 5 * time.Second},
		// The recovery and the reconciliation run only when a test asks for it.
		Intervals: jobs.Intervals{Startup: time.Hour, Recover: fast, Reconcile: fast, Retention: fast, Sweep: fast, Reencrypt: time.Hour, Cleanup: time.Hour, Sample: fast, Lag: fast, Scan: fast},
		Watch:     api.WatchTiming{Recheck: 150 * time.Millisecond, Deadline: time.Second, Keepalive: 100 * time.Millisecond, Rotation: time.Minute, Heartbeat: fast}}
	for user, role := range map[string]sandrunv1.Role{alice: 1, bob: 2, carol: 3} {
		e.fake.SetMember(e.org, user, role)
	}
	e.fake.SetProfiles(e.org, sandrunfake.Profile(e.profile))
	for _, o := range opts {
		o(e)
	}
	e.start()
	t.Cleanup(e.stop)
	return e
}

type bridges struct{}

// The binary needs more than one chunk of a file write.
var bridgeBinary = bytes.Repeat([]byte("bridge!\n"), 200_000)

func (bridges) Binary(target string) ([]byte, error) {
	if target != "linux-amd64" {
		return nil, fmt.Errorf("no bridge")
	}
	return bridgeBinary, nil
}

// start runs a new server instance on the same database, as a restart does.
func (e *env) start() {
	e.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	a, err := New(ctx, e.config, e.db, e.options)
	if err != nil {
		e.t.Fatal(err)
	}
	s := httptest.NewServer(a.Handler())
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	e.mu.Lock()
	defer e.mu.Unlock()
	e.url = s.URL
	e.instance = func() {
		a.Drain()
		cancel()
		<-done
		// The open streams end with their status.
		end, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = s.Config.Shutdown(end)
		s.CloseClientConnections()
		s.Close()
	}
}
func (e *env) stop() {
	e.mu.Lock()
	stop := e.instance
	e.instance = nil
	e.mu.Unlock()
	if stop != nil {
		stop()
	}
}
func (e *env) restart() { e.t.Helper(); e.stop(); e.start() }

func (e *env) token(user string, change ...func(map[string]any)) string {
	claims := map[string]any{"iss": e.config.LogtoIssuer, "aud": e.config.LogtoAudience, "sub": user, "client_id": "console", "scope": "sandcrew:use",
		"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix()}
	for _, fn := range change {
		fn(claims)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES384, Key: e.key}, (&jose.SignerOptions{}).WithHeader("kid", "k").WithType("at+jwt"))
	if err != nil {
		e.t.Fatal(err)
	}
	raw, err := jwt.Signed(signer).Claims(claims).Serialize()
	if err != nil {
		e.t.Fatal(err)
	}
	return raw
}

type api4 struct {
	rpc.SessionServiceClient
	orgs  rpc.OrganizationServiceClient
	creds rpc.CredentialServiceClient
	push  rpc.NotificationServiceClient
}

var addresses atomic.Uint32

type transport struct{ token string }

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	// Each call comes from another client address, so that the address limit
	// does not stop a test.
	n := addresses.Add(1)
	r.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.1, 10.%d.%d.%d", n>>16&255, n>>8&255, n&255))
	return http.DefaultTransport.RoundTrip(r)
}

func (e *env) as(user string) api4 { return e.with(e.token(user)) }
func (e *env) with(token string) api4 {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := &http.Client{Transport: transport{token}}
	return api4{rpc.NewSessionServiceClient(c, e.url), rpc.NewOrganizationServiceClient(c, e.url), rpc.NewCredentialServiceClient(c, e.url), rpc.NewNotificationServiceClient(c, e.url)}
}

// call runs a unary RPC and expects success.
func call[Req, Res any](t *testing.T, fn func(context.Context, *connect.Request[Req]) (*connect.Response[Res], error), req *Req) *Res {
	t.Helper()
	res, err := fn(t.Context(), connect.NewRequest(req))
	if err != nil {
		t.Fatalf("%T: %v", req, err)
	}
	return res.Msg
}

// fails runs a unary RPC and expects the code.
func fails[Req, Res any](t *testing.T, code connect.Code, fn func(context.Context, *connect.Request[Req]) (*connect.Response[Res], error), req *Req) string {
	t.Helper()
	_, err := fn(t.Context(), connect.NewRequest(req))
	if err == nil || connect.CodeOf(err) != code {
		t.Fatalf("%T: got %v, want %v", req, err, code)
	}
	return err.Error()
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.db.Pool.Exec(e.t.Context(), sql, args...); err != nil {
		e.t.Fatal(sql, err)
	}
}
func scalar[T any](e *env, sql string, args ...any) T {
	e.t.Helper()
	var v T
	if err := e.db.Pool.QueryRow(e.t.Context(), sql, args...).Scan(&v); err != nil {
		e.t.Fatal(sql, err)
	}
	return v
}
func (e *env) count(table string) int {
	e.t.Helper()
	return scalar[int](e, "SELECT count(*) FROM "+table)
}

// eventually waits for a condition.
func (e *env) eventually(what string, ok func() bool) {
	e.t.Helper()
	for end := time.Now().Add(15 * time.Second); !ok(); time.Sleep(3 * time.Millisecond) {
		if time.Now().After(end) {
			text := e.logs.String()
			e.t.Fatalf("timeout: %s\n%s", what, text[max(0, len(text)-3000):])
		}
	}
}

// quiet checks that a condition stays false while the background work runs.
func (e *env) quiet(what string, bad func() bool) {
	e.t.Helper()
	for end := time.Now().Add(250 * time.Millisecond); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if bad() {
			e.t.Fatal("unexpected: " + what)
		}
	}
}

// metric returns the sum of a counter, or the count of a histogram, over the
// series that have all of the labels.
func (e *env) metric(name string, labels ...string) (total int64) {
	e.t.Helper()
	var data metricdata.ResourceMetrics
	if err := e.metrics.Collect(e.t.Context(), &data); err != nil {
		e.t.Fatal(err)
	}
	for _, scope := range data.ScopeMetrics {
		for _, m := range scope.Metrics {
			if m.Name != "sandcrew_"+name {
				continue
			}
			match := func(text string) bool {
				for _, l := range labels {
					if !strings.Contains(text, l) {
						return false
					}
				}
				return true
			}
			switch v := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, p := range v.DataPoints {
					if match(fmt.Sprint(p.Attributes.ToSlice())) {
						total += p.Value
					}
				}
			case metricdata.Gauge[int64]:
				for _, p := range v.DataPoints {
					if match(fmt.Sprint(p.Attributes.ToSlice())) {
						total += p.Value
					}
				}
			case metricdata.Histogram[int64]:
				for _, p := range v.DataPoints {
					total += int64(p.Count)
				}
			case metricdata.Histogram[float64]:
				for _, p := range v.DataPoints {
					if match(fmt.Sprint(p.Attributes.ToSlice())) {
						total += int64(p.Count)
					}
				}
			}
		}
	}
	return total
}

// setup allows the profile and stores an organization credential.
func (e *env) setup() *env {
	e.t.Helper()
	e.settings(&pb.OrganizationSettings{AllowedRunnerProfileIds: []string{e.profile}}, "allowed_runner_profile_ids")
	call(e.t, e.as(alice).creds.SetVendorCredential, &pb.SetVendorCredentialRequest{OrganizationId: e.org, Scope: 1, Vendor: claude, Kind: 1, Value: []byte(apiKey)})
	return e
}

// push registration needs a real P-256 key of the browser.
func (e *env) subscribe(user string) {
	e.t.Helper()
	key, _ := ecdh.P256().GenerateKey(rand.Reader)
	call(e.t, e.as(user).push.RegisterPushSubscription, &pb.RegisterPushSubscriptionRequest{Endpoint: e.pushURL + "/push/" + user, Label: "Firefox",
		P256DhKey: base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), AuthKey: base64.RawURLEncoding.EncodeToString(make([]byte, 16))})
}

func (e *env) create(user, message string, change ...func(*pb.CreateSessionRequest)) *pb.Session {
	e.t.Helper()
	req := e.creation(message, change...)
	return call(e.t, e.as(user).CreateSession, req).Session
}
func (e *env) creation(message string, change ...func(*pb.CreateSessionRequest)) *pb.CreateSessionRequest {
	req := &pb.CreateSessionRequest{OrganizationId: e.org, Vendor: claude, RunnerProfileId: e.profile, FirstMessage: message, ClientRequestId: dbtest.ID(e.t)}
	for _, fn := range change {
		fn(req)
	}
	return req
}

func (e *env) get(user, id string) *pb.Session {
	e.t.Helper()
	return call(e.t, e.as(user).GetSession, &pb.GetSessionRequest{OrganizationId: e.org, SessionId: id}).Session
}
func (e *env) state(id string) pb.SessionState {
	e.t.Helper()
	return pb.SessionState(scalar[int32](e, "SELECT state::int FROM sessions WHERE session_id=$1", id))
}
func (e *env) reach(id string, want pb.SessionState) {
	e.t.Helper()
	e.eventually(id+" to reach "+want.String(), func() bool { return e.state(id) == want })
}
func (e *env) reason(id string) pb.SessionEndReason {
	e.t.Helper()
	e.reach(id, ended)
	return pb.SessionEndReason(scalar[int32](e, "SELECT end_reason::int FROM sessions WHERE session_id=$1", id))
}

// guest returns the dev session of a session.
func (e *env) guest(id string) *sandrunfake.Guest {
	e.t.Helper()
	dev := scalar[string](e, "SELECT dev_session_id::text FROM sessions WHERE session_id=$1", id)
	for _, g := range e.fake.Guests() {
		if g.ID() == dev {
			return g
		}
	}
	e.t.Fatal("no guest")
	return nil
}

const (
	queued   = pb.SessionState_SESSION_STATE_QUEUED
	starting = pb.SessionState_SESSION_STATE_STARTING
	running  = pb.SessionState_SESSION_STATE_RUNNING
	waiting  = pb.SessionState_SESSION_STATE_WAITING_FOR_INPUT
	pausing  = pb.SessionState_SESSION_STATE_PAUSING
	paused   = pb.SessionState_SESSION_STATE_PAUSED
	resuming = pb.SessionState_SESSION_STATE_RESUME_QUEUED
	offline  = pb.SessionState_SESSION_STATE_DISCONNECTED
	ended    = pb.SessionState_SESSION_STATE_ENDED
)

// Events of the scripted bridge.
func hello(major uint32) *pb.BridgeEvent {
	return &pb.BridgeEvent{Event: &pb.BridgeEvent_Hello{Hello: &pb.BridgeHello{BridgeVersion: "1.2.3", AgentVersion: "9.9", ProtocolVersion: &pb.ProtocolVersion{Major: major, Minor: pb.BridgeControlMinor}}}}
}
func activity(a pb.AgentActivity) *pb.BridgeEvent {
	return &pb.BridgeEvent{Event: &pb.BridgeEvent_SessionState{SessionState: &pb.AgentSessionState{State: a}}}
}
func accepted(id string) *pb.BridgeEvent {
	return &pb.BridgeEvent{Event: &pb.BridgeEvent_InputAccepted{InputAccepted: &pb.InputAccepted{InputId: id}}}
}
func text(s string) *pb.ContentChunk {
	return &pb.ContentChunk{Content: &pb.ContentBlock{Block: &pb.ContentBlock_Text{Text: s}}}
}
func says(s string) *pb.BridgeEvent {
	return &pb.BridgeEvent{Event: &pb.BridgeEvent_AgentMessageChunk{AgentMessageChunk: text(s)}}
}
func heard(s string) *pb.BridgeEvent {
	return &pb.BridgeEvent{Event: &pb.BridgeEvent_UserMessageChunk{UserMessageChunk: text(s)}}
}
func turnEnded() *pb.BridgeEvent {
	return &pb.BridgeEvent{Event: &pb.BridgeEvent_TurnEnded{TurnEnded: &pb.TurnEnded{StopReason: pb.StopReason_STOP_REASON_END_TURN}}}
}
func bridgeError(kind pb.BridgeErrorKind) *pb.BridgeEvent {
	return &pb.BridgeEvent{Event: &pb.BridgeEvent_BridgeError{BridgeError: &pb.BridgeError{Kind: kind, Message: "canary-bridge-message"}}}
}
func mode(m pb.PermissionMode) *pb.BridgeEvent {
	return &pb.BridgeEvent{Event: &pb.BridgeEvent_ModeChanged{ModeChanged: &pb.ModeChanged{CurrentModeId: "default", PermissionMode: m, AvailableModes: []*pb.SessionMode{{ModeId: "default", Name: "Default"}}}}}
}

const (
	idle    = pb.AgentActivity_AGENT_ACTIVITY_IDLE
	working = pb.AgentActivity_AGENT_ACTIVITY_WORKING
)

// boot writes the events of a bridge start up to the first IDLE.
func boot(g *sandrunfake.Guest, x *sandrunfake.Exec) {
	g.Emit(x, sandrunfake.Both, hello(1))
	g.Emit(x, sandrunfake.Both, activity(pb.AgentActivity_AGENT_ACTIVITY_STARTING))
	g.Emit(x, sandrunfake.Both, &pb.BridgeEvent{Event: &pb.BridgeEvent_AgentReady{AgentReady: &pb.AgentReady{AgentSessionId: "s"}}})
	g.Emit(x, sandrunfake.Both, &pb.BridgeEvent{Event: &pb.BridgeEvent_ConfigOptions{ConfigOptions: &pb.ConfigOptions{Options: []*pb.ConfigOption{{ConfigOptionId: "model", Name: "Model", CurrentValueId: "large"}}}}})
	g.Emit(x, sandrunfake.Both, mode(pb.PermissionMode_PERMISSION_MODE_AUTO_APPROVE))
	g.Emit(x, sandrunfake.Both, activity(idle))
}

// chat is a bridge that answers every prompt with one agent message.
func chat(ctx context.Context) func(*sandrunfake.Guest, *sandrunfake.Exec) {
	return func(g *sandrunfake.Guest, x *sandrunfake.Exec) {
		boot(g, x)
		for in := g.TakeInput(ctx); in != nil; in = g.TakeInput(ctx) {
			g.Emit(x, sandrunfake.Both, accepted(in.InputId))
			switch v := in.Input.(type) {
			case *pb.BridgeInput_Prompt:
				g.Emit(x, sandrunfake.Both, heard(v.Prompt.Text))
				g.Emit(x, sandrunfake.Both, activity(working))
				g.Emit(x, sandrunfake.Both, says("canary-agent-output"))
				g.Emit(x, sandrunfake.Both, turnEnded())
				g.Emit(x, sandrunfake.Both, activity(idle))
			case *pb.BridgeInput_SetMode:
				event := mode(v.SetMode.GetPermissionMode())
				if v.SetMode.GetPermissionMode() != pb.PermissionMode_PERMISSION_MODE_UNSPECIFIED {
					event.GetModeChanged().PermissionInputId = in.InputId
				}
				g.Emit(x, sandrunfake.Both, event)
			}
		}
	}
}

// manual hands each bridge exec to the test, which plays the bridge.
type manual struct {
	g *sandrunfake.Guest
	x *sandrunfake.Exec
}

// emit writes events that the collector stores in one transaction, so that a
// flush after the end of a turn also covers the IDLE that follows it.
func (m manual) emit(events ...*pb.BridgeEvent) *pb.BridgeEvent {
	return m.g.Emit(m.x, sandrunfake.Both, events...)
}

func (e *env) manual() <-chan manual {
	c := make(chan manual, 16)
	e.fake.OnBridge(func(g *sandrunfake.Guest, x *sandrunfake.Exec) { c <- manual{g, x} })
	return c
}

// idleSession plays a session up to the end of its first turn.
func (e *env) idleSession(c <-chan manual) (*pb.Session, manual) {
	e.t.Helper()
	s := e.create(alice, "canary-prompt")
	m := e.next(c)
	boot(m.g, m.x)
	in := m.g.TakeInput(e.t.Context())
	m.emit(accepted(in.InputId), activity(working), says("canary-agent-output"), turnEnded(), activity(idle))
	e.reach(s.SessionId, waiting)
	// The turn end flushes the tail.
	e.eventually("the flush", func() bool { return e.tail(s.SessionId) == 0 })
	return s, m
}
func (e *env) tail(id string) int {
	return scalar[int](e, "SELECT count(*) FROM transcript_tail WHERE session_id=$1", id)
}

func (e *env) next(c <-chan manual) manual {
	e.t.Helper()
	select {
	case m := <-c:
		return m
	case <-time.After(15 * time.Second):
		e.t.Fatal("no bridge started\n" + e.logs.String())
		return manual{}
	}
}

func (e *env) events(user, id string) (out []*pb.TranscriptEvent) {
	e.t.Helper()
	for after := uint64(0); ; {
		res := call(e.t, e.as(user).ListSessionEvents, &pb.ListSessionEventsRequest{OrganizationId: e.org, SessionId: id, AfterSequence: after, PageSize: 3})
		out = append(out, res.Events...)
		if after = res.NextSequence; after == 0 {
			break
		}
	}
	for i, ev := range out {
		if ev.Sequence != uint64(i+1) {
			e.t.Fatalf("event %d has sequence %d", i, ev.Sequence)
		}
	}
	return out
}

func (e *env) settings(v *pb.OrganizationSettings, paths ...string) *pb.OrganizationSettings {
	e.t.Helper()
	req := &pb.UpdateOrganizationSettingsRequest{OrganizationId: e.org, Settings: v}
	req.UpdateMask = mask(paths...)
	return call(e.t, e.as(alice).orgs.UpdateOrganizationSettings, req).Settings
}

var parseKeys = secrets.ParseKeys

func seconds() *timestamppb.Timestamp { return timestamppb.New(time.Now().Truncate(time.Second)) }

func compactJSON(t *testing.T, raw []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := json.Compact(&out, raw); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// pause ends the pause delay of a waiting session and waits for PAUSED.
func (e *env) pause(id string) {
	e.t.Helper()
	e.reach(id, waiting)
	e.exec("UPDATE sessions SET waiting_since=waiting_since-interval '1 hour' WHERE session_id=$1 AND state=4", id)
	e.reach(id, paused)
}
