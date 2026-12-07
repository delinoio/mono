// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand/datapath"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/config"
	"github.com/delinoio/mono/servers/ownsand-api/internal/db"
	"github.com/delinoio/mono/servers/ownsand-api/internal/grants"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/relay"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// pathRecorder keeps every observed request path in order. Record never
// blocks, so a handler can report as many observations as the test provokes
// without a reader.
type pathRecorder struct {
	mu    sync.Mutex
	paths []string
}

func (r *pathRecorder) Record(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.paths = append(r.paths, path)
}

// Paths returns a copy of the recorded paths in order.
func (r *pathRecorder) Paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.paths)
}

func TestPathRecorderRetainsEveryObservation(t *testing.T) {
	t.Parallel()
	rec := &pathRecorder{}
	want := []string{"/a", "/b", "/a", "/c", "/d"}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, p := range want {
			rec.Record(p)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Record blocked without a reader")
	}
	if got := rec.Paths(); !slices.Equal(got, want) {
		t.Fatalf("Paths() = %v, want %v", got, want)
	}
}

// runningSandbox sets up an organization, a connected agent and a running
// sandbox.
func runningSandbox(t *testing.T, env *testenv.Env) (*testenv.Org, *testenv.FakeAgent, string) {
	t.Helper()
	org := env.NewOrg("alice")
	_, agent := setupAgent(t, env, org, nil)
	created, err := org.OwnerClient.Sandbox.CreateSandbox(context.Background(), connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	id := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, org.OwnerClient, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	return org, agent, id
}

func newExec(orgID, sandboxID string) *ownsandv1.ExecRequest {
	execID, _ := uuidv7.NewString()
	salt, _ := relaybinding.NewSalt()
	return &ownsandv1.ExecRequest{OrganizationId: orgID, SandboxId: sandboxID, ExecId: execID, Command: []string{"/bin/echo", "secret-command"},
		Env: map[string]string{"TOKEN": "secret-env"}, BindingSalt: salt}
}

func authorizeExec(t *testing.T, c *testenv.Clients, req *ownsandv1.ExecRequest) (*ownsandv1.AuthorizeRelayResponse, error) {
	t.Helper()
	authID, _ := uuidv7.NewString()
	resp, err := c.DataPath.AuthorizeRelay(context.Background(), connect.NewRequest(&ownsandv1.AuthorizeRelayRequest{
		OrganizationId: req.GetOrganizationId(), SandboxId: req.GetSandboxId(), OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID,
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func grantHeader(grantID string) http.Header {
	h := http.Header{}
	h.Set(api.RelayGrantHeader, grantID)
	return h
}

// serveExec answers an exec request like an agent: accepted, started, one
// stdout chunk and the exit code.
func serveExec(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
	s.Send(&ownsandv1.RequestAccepted{})
	execID := f.GetExecRequest().GetExecId()
	s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Started{Started: &ownsandv1.ExecStarted{ExecId: execID}}})
	s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 0, Data: []byte("secret-output\n")}}})
	s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}})
}

func collectExec(t *testing.T, stream *connect.ServerStreamForClient[ownsandv1.ExecResponse]) ([]*ownsandv1.ExecEvent, error) {
	t.Helper()
	var out []*ownsandv1.ExecEvent
	for stream.Receive() {
		out = append(out, stream.Msg().GetEvent())
	}
	return out, stream.Err()
}

func errDetail(err error) *ownsandv1.ErrorDetail {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return nil
	}
	for _, d := range ce.Details() {
		if v, err := d.Value(); err == nil {
			if detail, ok := v.(*ownsandv1.ErrorDetail); ok {
				return detail
			}
		}
	}
	return nil
}

func TestGetIceServersAndOpenSession(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	key := env.Clients(org.APIKey)
	ice, err := key.DataPath.GetIceServers(ctx, connect.NewRequest(&ownsandv1.GetIceServersRequest{OrganizationId: org.ID}))
	if err != nil || len(ice.Msg.GetIceServers()) != 1 ||
		len(ice.Msg.GetIceServers()[0].GetUrls()) == 0 || ice.Msg.GetIceServers()[0].GetUrls()[0] != "stun:127.0.0.1:3478" {
		t.Fatalf("ice servers: %v %v", ice, err)
	}
	resp, err := key.DataPath.OpenSession(ctx, connect.NewRequest(&ownsandv1.OpenSessionRequest{OrganizationId: org.ID, SandboxId: sandboxID, SdpOffer: "v=0 secret-offer"}))
	if err != nil || resp.Msg.GetSdpAnswer() != "v=0 answer" || resp.Msg.GetExpiresIn().AsDuration() > time.Hour {
		t.Fatalf("open session: %v %v", resp, err)
	}
	offer := agent.WaitFor("offer", func(e *ownsandv1.AgentEnvelope) bool { return e.GetSignaling().GetOffer() != nil }).GetSignaling().GetOffer()
	if offer.GetPrincipal().GetKind() != ownsandv1.PrincipalKind_PRINCIPAL_KIND_API_KEY || offer.GetSandboxId() != sandboxID || offer.GetSessionId() != resp.Msg.GetSessionId() {
		t.Fatalf("offer = %v", offer)
	}
	if strings.Contains(env.Logs.String(), "secret-offer") {
		t.Fatal("the SDP offer appears in the logs")
	}
	// The agent's error answer becomes the RPC error.
	agent.SetOnOffer(func(o *ownsandv1.SignalingOffer) *ownsandv1.SignalingAnswer {
		return &ownsandv1.SignalingAnswer{SessionId: o.GetSessionId(), Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "too many sessions"}}
	})
	if _, err := key.DataPath.OpenSession(ctx, connect.NewRequest(&ownsandv1.OpenSessionRequest{OrganizationId: org.ID, SandboxId: sandboxID, SdpOffer: "v=0"})); testenv.Code(err) != connect.CodeResourceExhausted {
		t.Fatalf("agent error: %v", err)
	}
	// Revoking the API key revokes its open session on the agent.
	if _, err := org.OwnerClient.APIKey.RevokeApiKey(ctx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: org.APIKeyID})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("session revocation", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetSessionId() == resp.Msg.GetSessionId()
	})
	testenv.Eventually(t, "revocation acknowledged", func() bool { return env.App.Plane.PendingRevocations() == 0 })
	// A paused sandbox gets failed_precondition.
	if _, err := org.OwnerClient.Sandbox.PauseSandbox(ctx, connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: sandboxID})); err != nil {
		t.Fatal(err)
	}
	if _, err := org.OwnerClient.DataPath.OpenSession(ctx, connect.NewRequest(&ownsandv1.OpenSessionRequest{OrganizationId: org.ID, SandboxId: sandboxID, SdpOffer: "v=0"})); testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("paused sandbox: %v", err)
	}
}

// sessionReauthorizationTrace advances the clock on the API key lookup that
// OpenSession runs after it registers the pending session.
type sessionReauthorizationTrace func()

func (advance sessionReauthorizationTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, query pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(query.SQL, "SELECT true FROM api_keys k JOIN organizations o") {
		advance()
	}
	return ctx
}

func (sessionReauthorizationTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
}

func TestOpenSessionOfferLifetime(t *testing.T) {
	t.Parallel()
	const lifetime = time.Hour
	for _, tc := range []struct {
		name   string
		setup  time.Duration
		answer time.Duration
	}{
		{name: "no elapsed time"},
		{name: "elapsed setup and signaling", setup: 2 * time.Minute, answer: time.Minute},
		{name: "at expiry", setup: lifetime},
		{name: "past expiry", setup: lifetime + time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := testenv.NewClock()
			advance := sync.OnceFunc(func() { clock.Advance(tc.setup) })
			env := testenv.New(t, func(o *app.Options) {
				cfg := o.DB.Pool.Config()
				cfg.ConnConfig.Tracer = sessionReauthorizationTrace(advance)
				pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(pool.Close)
				o.DB = &db.DB{Pool: pool}
				o.Now = clock.Now
				o.Timing.HeartbeatTimeout = 2 * lifetime
			})
			org, agent, sandboxID := runningSandbox(t, env)
			agent.SetOnOffer(func(offer *ownsandv1.SignalingOffer) *ownsandv1.SignalingAnswer {
				clock.Advance(tc.answer)
				return &ownsandv1.SignalingAnswer{SessionId: offer.GetSessionId(), Sdp: "v=0 answer"}
			})
			client := env.Clients(org.APIKey)
			open := func(sdp string) (*connect.Response[ownsandv1.OpenSessionResponse], error) {
				return client.DataPath.OpenSession(t.Context(), connect.NewRequest(&ownsandv1.OpenSessionRequest{
					OrganizationId: org.ID, SandboxId: sandboxID, SdpOffer: sdp,
				}))
			}
			wantExpiry := clock.Now().Add(lifetime)
			resp, err := open("v=0 test-offer")
			if tc.setup >= lifetime {
				if testenv.Code(err) != connect.CodeFailedPrecondition {
					t.Errorf("expired OpenSession error = %v, want failed_precondition", err)
				}
				if got := env.App.Plane.SessionCount(); got != 0 {
					t.Errorf("session count after expired OpenSession = %d, want 0", got)
				}
				// A successful retry drains earlier offers on the same agent channel.
				if _, err := open("v=0 retry-offer"); err != nil {
					t.Fatalf("retry OpenSession: %v", err)
				}
				for _, envelope := range agent.Received() {
					if envelope.GetSignaling().GetOffer().GetSdp() == "v=0 test-offer" {
						t.Error("the expired offer reached the agent")
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("OpenSession: %v", err)
			}
			offer := agent.WaitFor("offer", func(e *ownsandv1.AgentEnvelope) bool { return e.GetSignaling().GetOffer() != nil }).GetSignaling().GetOffer()
			if got := offer.GetExpireTime().AsTime(); !got.Equal(wantExpiry) {
				t.Errorf("offer expire_time = %v, want %v", got, wantExpiry)
			}
			if got := resp.Msg.GetExpireTime().AsTime(); !got.Equal(wantExpiry) {
				t.Errorf("response expire_time = %v, want %v", got, wantExpiry)
			}
			if got, want := offer.GetExpiresIn().AsDuration(), lifetime-tc.setup; got != want {
				t.Errorf("offer expires_in = %v, want %v", got, want)
			}
			if got, want := resp.Msg.GetExpiresIn().AsDuration(), lifetime-tc.setup-tc.answer; got != want {
				t.Errorf("response expires_in = %v, want %v", got, want)
			}
		})
	}
}

// AuthorizeRelay sends the configured relay origin, and no origin without
// one, so that callers keep relay requests on the origin that they called.
func TestAuthorizeRelayOrigin(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, origin string
	}{
		{"unset", ""},
		{"relay host", "https://ownsand-relay.api.delino.io"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t, func(o *app.Options) { o.RelayOrigin = tc.origin })
			org, _, sandboxID := runningSandbox(t, env)
			grant, err := authorizeExec(t, env.Clients(org.APIKey), newExec(org.ID, sandboxID))
			if err != nil {
				t.Fatal(err)
			}
			if got := grant.GetRelayOrigin(); got != tc.origin {
				t.Fatalf("relay_origin = %q, want %q", got, tc.origin)
			}
		})
	}
}

func TestRelayExecReadWrite(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	r := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		switch {
		case f.GetExecRequest() != nil:
			serveExec(s, f)
		case f.GetFileReadRequest() != nil:
			s.Send(&ownsandv1.RequestAccepted{})
			s.Send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_Chunk{Chunk: &ownsandv1.FileChunk{Offset: 0, Data: []byte("secret-file")}}})
			s.Send(&ownsandv1.FileReadEvent{Event: &ownsandv1.FileReadEvent_End{End: &ownsandv1.FileReadEnd{SizeBytes: 11}}})
		case f.GetFileWriteChunk() != nil:
			w := f.GetFileWriteChunk()
			s.Send(&ownsandv1.WriteFileResponse{WriteId: w.GetWriteId(), Offset: w.GetOffset(), Length: int64(len(w.GetData()))})
		}
	})
	r.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })

	key := env.Clients(org.APIKey)
	req := newExec(org.ID, sandboxID)
	grant, err := authorizeExec(t, key, req)
	if err != nil {
		t.Fatal(err)
	}
	g := agent.WaitFor("relay grant", func(e *ownsandv1.AgentEnvelope) bool { return e.GetRelayGrant().GetGrantId() == grant.GetGrantId() }).GetRelayGrant()
	if !relaybinding.Equal(g.GetRequestDigest(), relaybinding.ExecDigest(req)) || g.GetStreamDeadlineIn().AsDuration() != 30*time.Minute || g.GetExpiresIn().AsDuration() != 15*time.Minute {
		t.Fatalf("grant = %v", g)
	}
	armed := &pathRecorder{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		env.App.Handler().ServeHTTP(&relayDeadlineWriter{
			ResponseWriter: w,
			onArm:          func(time.Time) { armed.Record(r.URL.Path) },
		}, r)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	relayClient := ownsandv1connect.NewRelayServiceClient(srv.Client(), srv.URL)
	stream, err := relayClient.Exec(ctx, relayRequestWithGrant(org.APIKey, grant.GetGrantId(), req))
	if err != nil {
		t.Fatal(err)
	}
	events, err := collectExec(t, stream)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range events {
		switch e.GetEvent().(type) {
		case *ownsandv1.ExecEvent_Accepted:
			kinds = append(kinds, "accepted")
		case *ownsandv1.ExecEvent_Started:
			kinds = append(kinds, "started")
		case *ownsandv1.ExecEvent_Stdout:
			kinds = append(kinds, "stdout:"+string(e.GetStdout().GetData()))
		case *ownsandv1.ExecEvent_Exited:
			kinds = append(kinds, "exited")
		case *ownsandv1.ExecEvent_Keepalive:
		}
	}
	if strings.Join(kinds, ",") != "accepted,started,stdout:secret-output\n,exited" {
		t.Fatalf("events = %v", kinds)
	}
	open := r.WaitFrame("stream open", func(f *ownsandv1.DataFrame) bool { return f.GetRelayStreamOpen() != nil })
	if open.GetStreamId() != 1 || open.GetRelayStreamOpen().GetGrantId() != grant.GetGrantId() || open.GetRelayStreamOpen().GetInitialWindowBytes() < 1<<20+64<<10 {
		t.Fatalf("stream open = %v", open)
	}
	r.WaitFrame("window update toward the agent", func(f *ownsandv1.DataFrame) bool { return f.GetStreamId() == 1 && f.GetRelayWindowUpdate() != nil })
	r.WaitFrame("stream close", func(f *ownsandv1.DataFrame) bool { return f.GetStreamId() == 1 && f.GetRelayStreamClose() != nil })

	// AttachExec under the EXEC grant uses a new stream_id.
	attach, err := relayClient.AttachExec(ctx, relayRequestWithGrant(org.APIKey, grant.GetGrantId(), &ownsandv1.AttachExecRequest{OrganizationId: org.ID, SandboxId: sandboxID, ExecId: req.GetExecId()}))
	if err != nil {
		t.Fatal(err)
	}
	attachFrame := r.WaitFrame("attach request", func(f *ownsandv1.DataFrame) bool { return f.GetExecAttachRequest() != nil })
	if attachFrame.GetStreamId() != 2 {
		t.Fatalf("attach stream_id = %d", attachFrame.GetStreamId())
	}
	r.SendFrame(attachEnd(attachFrame))
	for attach.Receive() {
	}
	if testenv.Code(attach.Err()) != connect.CodeNotFound {
		t.Fatalf("attach result: %v", attach.Err())
	}

	// ReadFile and WriteFile.
	readID, _ := uuidv7.NewString()
	salt, _ := relaybinding.NewSalt()
	read := &ownsandv1.ReadFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, ReadId: readID, Path: "/etc/secret-path", BindingSalt: salt}
	rg := authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_READ_FILE, readID, relaybinding.ReadFileDigest(read))
	rs, err := relayClient.ReadFile(ctx, relayRequestWithGrant(org.APIKey, rg, read))
	if err != nil {
		t.Fatal(err)
	}
	var data string
	var size int64
	for rs.Receive() {
		data += string(rs.Msg().GetEvent().GetChunk().GetData())
		if end := rs.Msg().GetEvent().GetEnd(); end != nil {
			size = end.GetSizeBytes()
		}
	}
	if rs.Err() != nil || data != "secret-file" || size != 11 {
		t.Fatalf("read: %q %d %v", data, size, rs.Err())
	}
	writeID, _ := uuidv7.NewString()
	write := &ownsandv1.WriteFileRequest{OrganizationId: org.ID, SandboxId: sandboxID, WriteId: writeID, Path: "/tmp/x", BindingSalt: salt, Data: []byte("secret-chunk")}
	wg := authorize(t, key, org.ID, sandboxID, ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_WRITE_FILE, writeID, relaybinding.WriteFileDigest(write))
	wr, err := relayClient.WriteFile(ctx, relayRequestWithGrant(org.APIKey, wg, write))
	if err != nil || wr.Msg.GetLength() != 12 {
		t.Fatalf("write: %v %v", wr, err)
	}
	procedures := armed.Paths()
	wantArmed := []string{ownsandv1connect.RelayServiceExecProcedure, ownsandv1connect.RelayServiceAttachExecProcedure, ownsandv1connect.RelayServiceReadFileProcedure, ownsandv1connect.RelayServiceWriteFileProcedure}
	if !slices.Equal(procedures, wantArmed) {
		t.Fatalf("responses with write deadlines: %v, want %v", procedures, wantArmed)
	}
	// Forwarding without persistence or logging of content.
	logs := env.Logs.String()
	for _, secret := range []string{"secret-command", "secret-env", "secret-output", "secret-file", "secret-chunk", "secret-path"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("%q appears in the logs", secret)
		}
	}
	if !strings.Contains(logs, `"msg":"relay_rpc"`) {
		t.Fatal("missing relay RPC log record")
	}
	// The agent releases a grant: it no longer counts and the RPC fails.
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrantRelease{RelayGrantRelease: &ownsandv1.RelayGrantRelease{GrantId: wg}}})
	testenv.Eventually(t, "grant released", func() bool { return env.App.Plane.Grants.Get(wg) == nil })
	if _, err := env.ClientsWith(org.APIKey, grantHeader(wg)).Relay.WriteFile(ctx, connect.NewRequest(write)); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("released grant: %v", err)
	}
}

func attachEnd(f *ownsandv1.DataFrame) *ownsandv1.DataFrame {
	return &ownsandv1.DataFrame{StreamId: f.GetStreamId(), SandboxId: f.GetSandboxId(), Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_ERROR,
		Payload: &ownsandv1.DataFrame_Error{Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, Message: "exec not found"}}}
}

func authorize(t *testing.T, c *testenv.Clients, orgID, sandboxID string, kind ownsandv1.RelayOperationKind, opID string, digest []byte) string {
	t.Helper()
	authID, _ := uuidv7.NewString()
	resp, err := c.DataPath.AuthorizeRelay(context.Background(), connect.NewRequest(&ownsandv1.AuthorizeRelayRequest{
		OrganizationId: orgID, SandboxId: sandboxID, OperationKind: kind, OperationId: opID, RequestDigest: digest, AuthorizationId: authID,
	}))
	if err != nil {
		t.Fatal(err)
	}
	return resp.Msg.GetGrantId()
}

// TestRelayGrantFailureLimit checks that every grant check rejection (an
// unknown grant, a grant of another principal and a request that does not
// match the grant) takes a token from one failures bucket per caller, that a
// valid grant takes none, and that the bucket refills.
func TestRelayGrantFailureLimit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	agent.ConnectRelay(serveExec)
	keyClients := env.Clients(org.APIKey)
	execWith := func(token, grantID string, r *ownsandv1.ExecRequest) error {
		stream, err := env.ClientsWith(token, grantHeader(grantID)).Relay.Exec(ctx, connect.NewRequest(r))
		if err != nil {
			return err
		}
		_, err = collectExec(t, stream)
		return err
	}
	validExec := func() error {
		// AuthorizeRelay allows 10 calls per second per principal; the short
		// advance keeps it under that limit and adds less than a tenth of a
		// token to the failures bucket (one token per 6 seconds).
		env.Clock.Advance(200 * time.Millisecond)
		req := newExec(org.ID, sandboxID)
		grant, err := authorizeExec(t, keyClients, req)
		if err != nil {
			t.Fatal(err)
		}
		return execWith(org.APIKey, grant.GetGrantId(), req)
	}
	// The grant of the API key, used for the principal and binding mismatch.
	req := newExec(org.ID, sandboxID)
	grant, err := authorizeExec(t, keyClients, req)
	if err != nil {
		t.Fatal(err)
	}
	unknown := func(token string) func() error {
		return func() error {
			id, _ := uuidv7.NewString()
			return execWith(token, id, req)
		}
	}
	otherPrincipal := func() error { return execWith(testenv.UserToken(org.Member), grant.GetGrantId(), req) }
	otherOperation := func() error { return execWith(org.APIKey, grant.GetGrantId(), newExec(org.ID, sandboxID)) }
	requireGrantInvalid := func(err error, what string) {
		t.Helper()
		if testenv.Code(err) != connect.CodeUnavailable || errDetail(err).GetSessionEndReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_INVALID {
			t.Fatalf("%s: %v %v", what, err, errDetail(err))
		}
	}
	requireDenied := func(err error, what string) {
		t.Helper()
		if testenv.Code(err) != connect.CodePermissionDenied {
			t.Fatalf("%s: %v", what, err)
		}
	}
	requireLimited := func(err error, what string) {
		t.Helper()
		if testenv.Code(err) != connect.CodeResourceExhausted || errDetail(err).GetRetryAfter().AsDuration() <= 0 {
			t.Fatalf("%s: want resource_exhausted with retry_after, got %v %v", what, err, errDetail(err))
		}
	}

	// Valid requests never take a token, also beyond the burst of 10.
	for i := 0; i < 12; i++ {
		if err := validExec(); err != nil {
			t.Fatalf("valid request %d: %v", i, err)
		}
	}

	// The API key takes the whole burst with a mix of the three rejections:
	// they share one bucket.
	for i := 0; i < 4; i++ {
		requireDenied(otherOperation(), "binding mismatch under the limit")
	}
	for i := 0; i < 3; i++ {
		requireGrantInvalid(unknown(org.APIKey)(), "unknown grant under the limit")
	}
	// A valid request between failures does not take a token.
	if err := validExec(); err != nil {
		t.Fatalf("valid request between failures: %v", err)
	}
	// The member's rejections go to the member's own bucket; the API key's
	// bucket has 3 tokens left, so 3 further failures of any category pass.
	for i := 0; i < 3; i++ {
		requireDenied(otherOperation(), "binding mismatch with the last tokens")
	}
	requireLimited(otherOperation(), "binding mismatch with an empty bucket")
	requireLimited(unknown(org.APIKey)(), "unknown grant with an empty bucket")
	// Another caller has its own bucket: the member gets permission_denied
	// for the API key's grant until its own 10 tokens are gone.
	for i := 0; i < 10; i++ {
		requireDenied(otherPrincipal(), "principal mismatch under the limit")
	}
	requireLimited(otherPrincipal(), "principal mismatch with an empty bucket")
	requireLimited(unknown(testenv.UserToken(org.Member))(), "member unknown grant with an empty bucket")
	// A valid grant of the limited API key still opens the stream.
	if err := validExec(); err != nil {
		t.Fatalf("valid request with an empty failures bucket: %v", err)
	}
	// The retry delay is the refill time of one token: 10 per minute.
	env.Clock.Advance(6 * time.Second)
	requireDenied(otherOperation(), "binding mismatch after one token refilled")
	requireLimited(otherOperation(), "binding mismatch after the refilled token")
	// The RPC log records the status and no credential or payload.
	logs := env.Logs.String()
	if !strings.Contains(logs, `"code":"resource_exhausted"`) || !strings.Contains(logs, `"code":"permission_denied"`) {
		t.Fatal("the RPC log does not record the rejection statuses")
	}
	for _, secret := range []string{"secret-command", "secret-env", org.APIKey, testenv.UserToken(org.Member)} {
		if strings.Contains(logs, secret) {
			t.Fatalf("%q appears in the logs", secret)
		}
	}
}

func TestRelayAuthentication(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	agent.ConnectRelay(serveExec)
	key := env.Clients(org.APIKey)
	req := newExec(org.ID, sandboxID)
	grant, err := authorizeExec(t, key, req)
	if err != nil {
		t.Fatal(err)
	}
	execWith := func(token, grantID string, r *ownsandv1.ExecRequest) error {
		stream, err := env.ClientsWith(token, grantHeader(grantID)).Relay.Exec(ctx, connect.NewRequest(r))
		if err != nil {
			return err
		}
		_, err = collectExec(t, stream)
		return err
	}
	unknown, _ := uuidv7.NewString()
	err = execWith(org.APIKey, unknown, req)
	if testenv.Code(err) != connect.CodeUnavailable || errDetail(err).GetSessionEndReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_GRANT_INVALID {
		t.Fatalf("unknown grant: %v %v", err, errDetail(err))
	}
	if err := execWith(testenv.UserToken(org.Member), grant.GetGrantId(), req); testenv.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("other principal: %v", err)
	}
	other := newExec(org.ID, sandboxID)
	if err := execWith(org.APIKey, grant.GetGrantId(), other); testenv.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("other operation: %v", err)
	}
	// Revoking the API key revokes the grant on the agent and the key no
	// longer authenticates.
	if _, err := org.OwnerClient.APIKey.RevokeApiKey(ctx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: org.APIKeyID})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("grant revocation", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetRelayGrantId() == grant.GetGrantId()
	})
	if err := execWith(org.APIKey, grant.GetGrantId(), req); testenv.Code(err) != connect.CodeUnauthenticated {
		t.Fatalf("revoked key: %v", err)
	}
	// A member's grant ends when the membership ends.
	member := env.User(org.Member)
	mreq := newExec(org.ID, sandboxID)
	mgrant, err := authorizeExec(t, member, mreq)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := org.OwnerClient.Member.RemoveMember(ctx, connect.NewRequest(&ownsandv1.RemoveMemberRequest{OrganizationId: org.ID, UserId: org.Member})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("membership revocation", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetRelayGrantId() == mgrant.GetGrantId()
	})
	if err := execWith(testenv.UserToken(org.Member), mgrant.GetGrantId(), mreq); testenv.Code(err) != connect.CodeNotFound && testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("ended membership: %v", err)
	}
	// Expiry: admittable within the 30-second tolerance, not after it.
	oreq := newExec(org.ID, sandboxID)
	ogrant, err := authorizeExec(t, org.OwnerClient, oreq)
	if err != nil {
		t.Fatal(err)
	}
	env.Clock.Advance(15*time.Minute + 20*time.Second)
	if err := execWith(testenv.UserToken(org.Owner), ogrant.GetGrantId(), oreq); err != nil {
		t.Fatalf("within the tolerance: %v", err)
	}
	env.Clock.Advance(20 * time.Second)
	if err := execWith(testenv.UserToken(org.Owner), ogrant.GetGrantId(), oreq); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("past the tolerance: %v", err)
	}
}

func TestAuthorizeRelayRules(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient
	req := newExec(org.ID, sandboxID)
	authID, _ := uuidv7.NewString()
	areq := &ownsandv1.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID}
	// No acknowledgement: unavailable; a late acknowledgement installs the
	// pending grant and a retry with the same authorization_id returns it.
	heldCh := make(chan *ownsandv1.RelayGrant, 1)
	agent.SetOnGrant(func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck { heldCh <- g; return nil })
	// The callback stays installed until the grant arrived: without it, a
	// grant that arrives late is acknowledged by the fake agent default.
	t.Cleanup(func() { agent.SetOnGrant(nil) })
	_, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("no ack: %v", err)
	}
	var held *ownsandv1.RelayGrant
	select {
	case held = <-heldCh:
	case <-time.After(10 * time.Second):
		t.Fatalf("AuthorizeRelay returned [%v] without delivering the grant to the agent", err)
	}
	agent.SetOnGrant(nil)
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrantAck{RelayGrantAck: &ownsandv1.RelayGrantAck{GrantId: held.GetGrantId(), Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED}}})
	testenv.Eventually(t, "late ack", func() bool { return env.App.Plane.Grants.Admittable(held.GetGrantId()) != nil })
	retry, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if err != nil || retry.Msg.GetGrantId() != held.GetGrantId() {
		t.Fatalf("retry after a lost response: %v %v", retry, err)
	}
	// Replacement names the swap.
	authID2, _ := uuidv7.NewString()
	rep := proto.Clone(areq).(*ownsandv1.AuthorizeRelayRequest)
	rep.AuthorizationId = authID2
	prev := held.GetGrantId()
	rep.ReplacesGrantId = &prev
	repl, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(rep))
	if err != nil {
		t.Fatal(err)
	}
	g := agent.WaitFor("replacement grant", func(e *ownsandv1.AgentEnvelope) bool { return e.GetRelayGrant().GetGrantId() == repl.Msg.GetGrantId() }).GetRelayGrant()
	if g.GetReplacesGrantId() != prev {
		t.Fatalf("replacement grant = %v", g)
	}
	testenv.Eventually(t, "predecessor removed", func() bool { return env.App.Plane.Grants.Get(prev) == nil })
	// An exact retry of the replacement returns its grant, also after the
	// predecessor was removed. A retry that drops or changes the predecessor
	// reuses the authorization_id for another request.
	if again, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(rep)); err != nil || again.Msg.GetGrantId() != repl.Msg.GetGrantId() {
		t.Fatalf("exact retry of a replacement: %v %v", again, err)
	}
	dropped := proto.Clone(rep).(*ownsandv1.AuthorizeRelayRequest)
	dropped.ReplacesGrantId = nil
	if _, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(dropped)); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("retry without the predecessor: %v", err)
	}
	changedPrev := repl.Msg.GetGrantId()
	changed := proto.Clone(rep).(*ownsandv1.AuthorizeRelayRequest)
	changed.ReplacesGrantId = &changedPrev
	if _, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(changed)); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("retry with another predecessor: %v", err)
	}
	// The three calls above used part of the per-principal rate budget.
	env.Clock.Advance(2 * time.Second)
	// The agent's grant limit rejection.
	agent.SetOnGrant(func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck {
		return &ownsandv1.RelayGrantAck{GrantId: g.GetGrantId(), Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_REJECTED_GRANT_LIMIT}
	})
	other := newExec(org.ID, sandboxID)
	_, err = authorizeExec(t, c, other)
	if testenv.Code(err) != connect.CodeResourceExhausted || errDetail(err).GetRetryAfter() == nil {
		t.Fatalf("agent limit: %v", err)
	}
	agent.SetOnGrant(nil)
	// Use a fresh authorization ID so only the digest makes the attach invalid.
	attachAuthID, _ := uuidv7.NewString()
	attach := &ownsandv1.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC,
		OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: attachAuthID}
	_, err = c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(attach))
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeInvalidArgument ||
		connectErr.Message() != "invalid request_digest: must be absent for ATTACH_EXEC" {
		t.Fatalf("expected the attach digest validation error, got %v", err)
	}
	attach.RequestDigest = nil
	attached, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(attach))
	if err != nil {
		t.Fatalf("attach without a digest using the same authorization_id: %v", err)
	}
	attachGrantID := attached.Msg.GetGrantId()
	if attachGrantID == "" {
		t.Fatal("attach without a digest returned no grant ID")
	}
	attachGrant := agent.WaitFor("attach grant", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetRelayGrant().GetGrantId() == attachGrantID
	}).GetRelayGrant()
	if attachGrant.GetOperationKind() != attach.GetOperationKind() || attachGrant.GetOperationId() != attach.GetOperationId() || len(attachGrant.GetRequestDigest()) != 0 {
		t.Fatalf("unexpected attach grant: %v", attachGrant)
	}
	// EXEC and ATTACH_EXEC grants need the canonical lowercase operation_id
	// and nothing is reserved for a rejected request, so the same
	// authorization_id still works with the lowercase spelling.
	upperReq := newExec(org.ID, sandboxID)
	// Use a UUID with a hex letter so uppercasing always changes it.
	upperReq.ExecId = "01991234-5678-7000-8000-00000000000a"
	upperAuthID, _ := uuidv7.NewString()
	upperExec := &ownsandv1.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: strings.ToUpper(upperReq.GetExecId()), RequestDigest: relaybinding.ExecDigest(upperReq), AuthorizationId: upperAuthID}
	if _, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(upperExec)); testenv.Code(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "operation_id") {
		t.Fatalf("EXEC with an uppercase operation_id: %v", err)
	}
	upperAttach := &ownsandv1.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_ATTACH_EXEC,
		OperationId: strings.ToUpper(upperReq.GetExecId()), AuthorizationId: upperAuthID}
	if _, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(upperAttach)); testenv.Code(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "operation_id") {
		t.Fatalf("ATTACH_EXEC with an uppercase operation_id: %v", err)
	}
	upperExec.OperationId = upperReq.GetExecId()
	if _, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(upperExec)); err != nil {
		t.Fatalf("EXEC with the lowercase operation_id after a rejected uppercase one: %v", err)
	}
	// The per-principal rate limit of 10 calls per second.
	limited := false
	for i := 0; i < 15 && !limited; i++ {
		_, err := authorizeExec(t, c, newExec(org.ID, sandboxID))
		limited = testenv.Code(err) == connect.CodeResourceExhausted
	}
	if !limited {
		t.Fatal("no rate limit")
	}
	// A stale replaces_grant_id after the agent channel was lost creates a
	// separate grant.
	agent.Close()
	agent2 := env.NewFakeAgent(agent.Device)
	agent2.SetSandbox(sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0)
	agent2.Connect()
	env.Clock.Advance(2 * time.Second)
	authID3, _ := uuidv7.NewString()
	stale := proto.Clone(areq).(*ownsandv1.AuthorizeRelayRequest)
	stale.AuthorizationId = authID3
	stalePrev := repl.Msg.GetGrantId()
	stale.ReplacesGrantId = &stalePrev
	fresh, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(stale))
	if err != nil {
		t.Fatal(err)
	}
	g = agent2.WaitFor("fresh grant", func(e *ownsandv1.AgentEnvelope) bool { return e.GetRelayGrant().GetGrantId() == fresh.Msg.GetGrantId() }).GetRelayGrant()
	if g.ReplacesGrantId != nil {
		t.Fatalf("stale replacement forwarded: %v", g)
	}
}

func TestAuthorizeRelayRequestBindingAfterAdmissionExpiry(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) {
		// Keep the device online when the test advances the grant clock.
		o.Timing.OfflineSweep = time.Hour
	})
	org, agent, sandboxID := runningSandbox(t, env)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exec := newExec(org.ID, sandboxID)
	authID, _ := uuidv7.NewString()
	request := &ownsandv1.AuthorizeRelayRequest{
		OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: exec.GetExecId(), RequestDigest: relaybinding.ExecDigest(exec), AuthorizationId: authID,
	}
	first, err := org.OwnerClient.DataPath.AuthorizeRelay(ctx, connect.NewRequest(request))
	if err != nil {
		t.Fatal(err)
	}
	firstID := first.Msg.GetGrantId()
	env.Clock.Advance(grants.Lifetime + grants.AdmissionTolerance)
	registry := env.App.Plane.Grants
	original := registry.Get(firstID)
	if original == nil || registry.Admittable(firstID) != nil {
		t.Fatal("expected the original grant to be retained past admission expiry")
	}

	conflict := proto.Clone(request).(*ownsandv1.AuthorizeRelayRequest)
	conflict.RequestDigest[0] ^= 1
	if _, err := org.OwnerClient.DataPath.AuthorizeRelay(ctx, connect.NewRequest(conflict)); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("conflict after admission expiry: %v", err)
	}
	if registry.Get(firstID) != original || registry.Len() != 1 {
		t.Fatal("conflict changed the original registration")
	}

	retry, err := org.OwnerClient.DataPath.AuthorizeRelay(ctx, connect.NewRequest(request))
	if err != nil {
		t.Fatal(err)
	}
	retryID := retry.Msg.GetGrantId()
	if retryID == firstID || registry.Admittable(retryID) == nil {
		t.Fatal("identical retry did not install a fresh grant")
	}
	if got := grantsReceived(agent); len(got) != 2 || got[0] != firstID || got[1] != retryID {
		t.Fatalf("agent received %v, want only the initial and identical-retry grants", got)
	}
	t.Log("Connect rejected the conflicting retry with invalid_argument and the agent acknowledged a fresh grant for the identical retry")
}

// TestAuthorizeRelayChannelLostWhilePending verifies that closing the agent
// channel removes its pending grant and ends the RPC with unavailable and
// no retry delay.
func TestAuthorizeRelayChannelLostWhilePending(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) {
		// Give grant delivery, channel shutdown, and the RPC response time
		// to complete before the acknowledgement timer can fire.
		o.RelayTiming.GrantAck = 30 * time.Second
	})
	org, agent, sandboxID := runningSandbox(t, env)
	req := newExec(org.ID, sandboxID)
	authID, _ := uuidv7.NewString()
	areq := &ownsandv1.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID}
	receivedCh := make(chan *ownsandv1.RelayGrant, 1)
	agent.SetOnGrant(func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck { receivedCh <- g; return nil })
	// The cleanup cancels the call when the test fails before it returns.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, err := org.OwnerClient.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
		errCh <- err
	}()
	received, err := awaitRelayGrant(receivedCh, errCh, time.After(10*time.Second))
	if err != nil {
		t.Fatalf("waiting for the relay grant: %v", err)
	}
	agent.Close()
	select {
	case err = <-errCh:
	case <-time.After(10 * time.Second):
		t.Fatal("AuthorizeRelay did not return after the agent channel closed")
	}
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeUnavailable {
		t.Fatalf("channel lost while pending: %v", err)
	}
	if errDetail(err).GetRetryAfter() != nil {
		t.Fatalf("channel loss carries a retry delay: %v", err)
	}
	if env.App.Plane.Grants.Get(received.GetGrantId()) != nil {
		t.Fatal("pending grant kept after the channel closed")
	}
	if connectErr.Message() != "the agent channel closed before it acknowledged the relay grant" {
		t.Fatalf("expected the agent channel closure to end the grant wait, got %v", err)
	}
}

func TestRelayConnectionEcho(t *testing.T) {
	t.Parallel()
	limits := relay.DefaultLimits()
	limits.Keepalive = 100 * time.Millisecond
	// Keep elapsed time fixed so the periodic writer cannot supply the reply.
	env := testenv.New(t, func(o *app.Options) {
		o.RelayClock = testenv.NewClock()
		o.RelayLimits = &limits
	})
	_, agent := setupAgent(t, env, env.NewOrg("alice"), nil)
	r := agent.ConnectRelay(nil)
	r.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	r.SendFrame(datapath.MustNewFrame(0, "", &ownsandv1.RelayKeepalive{EchoRequested: true}))
	r.WaitFrame("keepalive echo reply", func(f *ownsandv1.DataFrame) bool {
		return f.GetStreamId() == 0 && f.GetRelayKeepalive() != nil && !f.GetRelayKeepalive().GetEchoRequested()
	})
}

func TestRelayConnectionRules(t *testing.T) {
	t.Parallel()
	limits := relay.Limits{StreamBuffer: 2 << 20, MaxStreamsPerConn: 64, MaxStreamsPerGrant: 4, Keepalive: 100 * time.Millisecond, IdleTimeout: 400 * time.Millisecond}
	env := testenv.New(t, func(o *app.Options) { o.RelayLimits = &limits })
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	// Wrong credentials.
	stream := env.Clients(org.APIKey).RelayAgent.Connect(ctx)
	_ = stream.Send(&ownsandv1.ConnectRequest{})
	if _, err := stream.Receive(); testenv.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("api key on Connect: %v", err)
	}
	r := agent.ConnectRelay(serveExec)
	// The agent sends nothing after its initial frame. The server sends a
	// periodic keepalive before closing the connection for receive inactivity.
	r.WaitFrame("periodic keepalive", func(f *ownsandv1.DataFrame) bool {
		return f.GetStreamId() == 0 && f.GetRelayKeepalive() != nil && !f.GetRelayKeepalive().GetEchoRequested()
	})
	select {
	case <-r.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("idle connection stayed open")
	}
	// Replacement: a second connection replaces the first.
	r1 := agent.ConnectRelay(serveExec)
	stop := keepAlive(r1)
	// stop is idempotent; the deferred call stops the keepalive when the
	// fixture fails before the explicit stop below.
	defer stop()
	// ConnectRelay does not wait for the server. The server registers a
	// connection before it serves its frames, so the echo proves that r1 is
	// registered; without it, r2 can register first and r1 replaces r2.
	r1.SendFrame(&ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE, Payload: &ownsandv1.DataFrame_RelayKeepalive{RelayKeepalive: &ownsandv1.RelayKeepalive{EchoRequested: true}}})
	r1.WaitFrame("keepalive on the first connection", func(f *ownsandv1.DataFrame) bool { return f.GetRelayKeepalive() != nil })
	r2 := agent.ConnectRelay(serveExec)
	stop2 := keepAlive(r2)
	defer stop2()
	select {
	case <-r1.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("replaced connection stayed open")
	}
	stop()
	// A frame beyond the credit window closes the connection.
	//
	// The control plane returns the credit of a frame as soon as the handler
	// has forwarded it to the caller. While the caller reads, an agent that
	// ignores its credit can stay within the window when each frame is
	// forwarded before the next frame arrives, which happens on a busy runner.
	// The caller therefore reads nothing until the connection closes: the
	// handler blocks once the caller's HTTP/2 stream window is full, and the
	// control plane returns no more credit. The agent sends until the
	// connection closes, so its frames go beyond the window. Connect
	// compresses the responses, so the payload is random to fill the caller's
	// window. The agent accepts the request first, so the acceptance timeout
	// does not end the stream before the frames arrive. maxFrames bounds the
	// agent when the connection stays open.
	req := newExec(org.ID, sandboxID)
	grant, err := authorizeExec(t, org.OwnerClient, req)
	if err != nil {
		t.Fatal(err)
	}
	const maxFrames = 64
	r2.SetOnRequest(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		s.Send(&ownsandv1.RequestAccepted{})
		big := make([]byte, 1<<20)
		_, _ = rand.Read(big)
		for i := 0; i < maxFrames; i++ {
			select {
			case <-r2.Closed():
				return
			default:
			}
			s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: int64(i) << 20, Data: big}}})
		}
	})
	es, err := env.ClientsWith(testenv.UserToken(org.Owner), grantHeader(grant.GetGrantId())).Relay.Exec(ctx, connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-r2.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("a connection beyond its window stayed open")
	}
	// Reading the response unblocks the handler, which then ends the call.
	_, _ = collectExec(t, es)
	// Closing the agent channel closes the relay connection.
	r3 := agent.ConnectRelay(serveExec)
	stop3 := keepAlive(r3)
	defer stop3()
	// ConnectRelay does not wait for the server, and a connection that the
	// server rejected before it registered also reports Closed. The echo
	// proves that r3 is registered, so the close below is caused by the agent
	// channel.
	r3.SendFrame(&ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE, Payload: &ownsandv1.DataFrame_RelayKeepalive{RelayKeepalive: &ownsandv1.RelayKeepalive{EchoRequested: true}}})
	r3.WaitFrame("keepalive on the third connection", func(f *ownsandv1.DataFrame) bool { return f.GetRelayKeepalive() != nil })
	select {
	case <-r3.Closed():
		t.Fatal("the third connection closed before its agent channel")
	default:
	}
	agent.Close()
	select {
	case <-r3.Closed():
	case <-time.After(5 * time.Second):
		t.Fatal("relay connection outlived its agent channel")
	}
}

// stalledExecCaller sets up an Exec whose caller reads nothing while the
// agent fills the buffers between the handler and the caller with stdout, so
// that the handler blocks in its send and stops dequeuing frames. The relay
// stream buffer exceeds the HTTP/2 and socket buffers on the path, so the
// agent stays within its credit window while the handler blocks. The stdout
// is incompressible, so the replies keep their size when the caller accepts
// gzip. The returned observer reports whether the handler send is blocked;
// call requireBlocked before any assertion that depends on it.
func stalledExecCaller(t *testing.T, env *testenv.Env, org *testenv.Org, sandboxID string, r *testenv.FakeRelay, afterFill func(s *testenv.RelayStream)) (*connect.ServerStreamForClient[ownsandv1.ExecResponse], *blockedSendObserver) {
	t.Helper()
	req := newExec(org.ID, sandboxID)
	grant, err := authorizeExec(t, org.OwnerClient, req)
	if err != nil {
		t.Fatal(err)
	}
	chunk := stalledFillChunk()
	r.SetOnRequest(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		s.Send(&ownsandv1.RequestAccepted{})
		for i := 0; i < stalledFillChunks; i++ {
			s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: int64(i) * stalledFillChunkBytes, Data: chunk}}})
		}
		afterFill(s)
	})
	server, observer := observedExecServer(t, env)
	es, err := execClient(server, testenv.UserToken(org.Owner), grantHeader(grant.GetGrantId())).Exec(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	return es, observer
}

// stalledCallerOptions configures an environment for the stalled caller
// fixture: the relay stream buffer holds all the filler plus the control
// frames, and a low control frame limit makes queued frames without credit
// observable.
func stalledCallerOptions(o *app.Options) {
	limits := relay.Limits{StreamBuffer: 48 << 20, MaxStreamsPerConn: 64, MaxStreamsPerGrant: 4, Keepalive: time.Second, IdleTimeout: time.Minute,
		MaxQueuedControlFrames: 4, MaxQueuedControlBytes: 64 << 10}
	o.RelayLimits = &limits
	// The test environment rotates an accepted stream after 3 s with an OK
	// status. The caller here reads nothing until the agent connection
	// closed, which can take longer than that on a loaded machine. The
	// handler then rotates the stream instead of reporting the closed
	// connection. Keep the rotation out of this test's time window.
	o.RelayTiming.Rotation = time.Minute
}

func TestRelayBoundsFramesWithoutCredit(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, stalledCallerOptions)
	org, agent, sandboxID := runningSandbox(t, env)

	// An agent that queues frames without credit beyond the limit while the
	// caller reads nothing loses its connection, and the call ends with
	// unavailable.
	r := agent.ConnectRelay(serveExec)
	es, observer := stalledExecCaller(t, env, org, sandboxID, r, func(s *testenv.RelayStream) {
		for i := 0; i < 20; i++ {
			s.Send(&ownsandv1.RequestAccepted{})
		}
	})
	// The queue limit only applies while the handler is blocked in its send.
	observer.requireBlocked(t)
	select {
	case <-r.Closed():
	case <-time.After(10 * time.Second):
		t.Fatal("a connection that queued frames without credit stayed open")
	}
	if _, err := collectExec(t, es); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("call on the closed connection: %v, want unavailable", err)
	}

	// A compliant exchange with a slow caller (one accepted frame, credit
	// frames, one terminal frame) never reaches the limit.
	r2 := agent.ConnectRelay(serveExec)
	stop := keepAlive(r2)
	defer stop()
	es, observer = stalledExecCaller(t, env, org, sandboxID, r2, func(s *testenv.RelayStream) {
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}})
	})
	// The handler is blocked while the caller reads nothing.
	observer.requireBlocked(t)
	events, err := collectExec(t, es)
	if err != nil {
		t.Fatalf("compliant exchange: %v", err)
	}
	if last := events[len(events)-1]; last.GetExited() == nil {
		t.Fatalf("last event = %v, want the exit", last)
	}
	select {
	case <-r2.Closed():
		t.Fatal("a compliant exchange closed the connection")
	default:
	}

	// An unknown frame kind fails only its stream; the connection stays open.
	r2.SetOnRequest(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		r2.SendFrame(&ownsandv1.DataFrame{StreamId: s.ID, SandboxId: s.SandboxID, Kind: ownsandv1.DataFrameKind(9999)})
	})
	req := newExec(org.ID, sandboxID)
	grant, err := authorizeExec(t, org.OwnerClient, req)
	if err != nil {
		t.Fatal(err)
	}
	es, err = env.ClientsWith(testenv.UserToken(org.Owner), grantHeader(grant.GetGrantId())).Relay.Exec(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collectExec(t, es); err == nil {
		t.Fatal("a stream with an unknown frame kind completed")
	}
	select {
	case <-r2.Closed():
		t.Fatal("an unknown frame kind closed the connection")
	case <-time.After(300 * time.Millisecond):
	}
}

// TestRelayUnknownFrameKind checks that an unknown frame kind from the agent
// on a stream ends only that stream: the control plane sends one UNIMPLEMENTED
// error frame on it, no stream close frame, and the RPC returns unimplemented,
// while another stream of the same connection continues.
func TestRelayUnknownFrameKind(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	r := agent.ConnectRelay(serveExec)
	stop := keepAlive(r)
	defer stop()

	reqOK, reqBad := newExec(org.ID, sandboxID), newExec(org.ID, sandboxID)
	release := make(chan struct{})
	// Release the healthy callback on every exit path so an early t.Fatal does
	// not leave it blocked while the relay is torn down.
	var releaseOnce sync.Once
	releaseHealthy := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseHealthy)
	r.SetOnRequest(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		if f.GetExecRequest().GetExecId() == reqOK.GetExecId() {
			// The healthy stream answers only after the other stream failed.
			s.Send(&ownsandv1.RequestAccepted{})
			<-release
			serveExec(s, f)
			return
		}
		s.Send(&ownsandv1.RequestAccepted{})
		r.SendFrame(&ownsandv1.DataFrame{StreamId: s.ID, SandboxId: s.SandboxID, Kind: ownsandv1.DataFrameKind(9999)})
	})
	call := func(req *ownsandv1.ExecRequest) *connect.ServerStreamForClient[ownsandv1.ExecResponse] {
		t.Helper()
		grant, err := authorizeExec(t, org.OwnerClient, req)
		if err != nil {
			t.Fatal(err)
		}
		es, err := env.ClientsWith(testenv.UserToken(org.Owner), grantHeader(grant.GetGrantId())).Relay.Exec(context.Background(), connect.NewRequest(req))
		if err != nil {
			t.Fatal(err)
		}
		return es
	}
	ok := call(reqOK)
	// The healthy stream is open (its stream open frame reached the agent)
	// before the failing one starts.
	r.WaitFrame("healthy request", func(f *ownsandv1.DataFrame) bool { return f.GetExecRequest().GetExecId() == reqOK.GetExecId() })
	bad := call(reqBad)

	_, err := collectExec(t, bad)
	if testenv.Code(err) != connect.CodeUnimplemented {
		t.Fatalf("stream with an unknown frame kind: %v, want unimplemented", err)
	}
	var badID uint64
	for _, f := range r.Frames() {
		if f.GetExecRequest().GetExecId() == reqBad.GetExecId() {
			badID = f.GetStreamId()
		}
	}
	ef := r.WaitFrame("error frame", func(f *ownsandv1.DataFrame) bool { return f.GetStreamId() == badID && f.GetError() != nil })
	if ef.GetError().GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNIMPLEMENTED || ef.GetKind() != ownsandv1.DataFrameKind_DATA_FRAME_KIND_ERROR {
		t.Fatalf("error frame = %v, want ERROR_CODE_UNIMPLEMENTED", ef)
	}
	if msg := ef.GetError().GetMessage(); !strings.Contains(msg, "9999") || !strings.Contains(msg, fmt.Sprintf("stream %d", badID)) {
		t.Fatalf("message %q does not name the kind and the stream", msg)
	}
	// Neither a second error frame nor a stream close frame follows.
	time.Sleep(300 * time.Millisecond)
	errorFrames := 0
	for _, f := range r.Frames() {
		if f.GetStreamId() != badID {
			continue
		}
		if f.GetError() != nil {
			errorFrames++
		}
		if f.GetRelayStreamClose() != nil {
			t.Fatalf("a stream close frame followed the error frame: %v", f)
		}
	}
	if errorFrames != 1 {
		t.Fatalf("error frames on the stream = %d, want 1", errorFrames)
	}

	// The other stream and the connection continue.
	releaseHealthy()
	events, err := collectExec(t, ok)
	if err != nil {
		t.Fatalf("healthy stream: %v", err)
	}
	if last := events[len(events)-1]; last.GetExited() == nil {
		t.Fatalf("last event of the healthy stream = %v, want the exit", last)
	}
	select {
	case <-r.Closed():
		t.Fatal("an unknown frame kind closed the connection")
	default:
	}
}

func hasAccepted(events []*ownsandv1.ExecEvent) bool {
	for _, e := range events {
		if e.GetAccepted() != nil {
			return true
		}
	}
	return false
}

// endsWithZeroExitCode reports whether the last event is an Exited event whose
// status is the explicit exit_code arm with value 0. ExecExited.GetExitCode
// returns 0 for the signal arm and for an unset status, so a plain getter
// comparison cannot tell a delivered zero exit code from a lost status.
func endsWithZeroExitCode(events []*ownsandv1.ExecEvent) bool {
	if len(events) == 0 {
		return false
	}
	exited := events[len(events)-1].GetExited()
	if exited == nil {
		return false
	}
	code, ok := exited.GetStatus().(*ownsandv1.ExecExited_ExitCode)
	return ok && code.ExitCode == 0
}

// TestEndsWithZeroExitCode pins the terminal-status predicate that the relay
// acceptance tests use: only an explicit zero exit code in the final Exited
// event passes.
func TestEndsWithZeroExitCode(t *testing.T) {
	t.Parallel()

	accepted := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Accepted{Accepted: &ownsandv1.RequestAccepted{}}}
	exited := func(e *ownsandv1.ExecExited) *ownsandv1.ExecEvent {
		return &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: e}}
	}
	tests := []struct {
		name   string
		events []*ownsandv1.ExecEvent
		want   bool
	}{
		{"explicit zero exit code", []*ownsandv1.ExecEvent{accepted, exited(&ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}})}, true},
		{"nonzero exit code", []*ownsandv1.ExecEvent{accepted, exited(&ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 7}})}, false},
		{"signal", []*ownsandv1.ExecEvent{accepted, exited(&ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_Signal{Signal: 15}})}, false},
		{"unset status", []*ownsandv1.ExecEvent{accepted, exited(&ownsandv1.ExecExited{})}, false},
		{"accepted only", []*ownsandv1.ExecEvent{accepted}, false},
		{"no events", nil, false},
		{"exit code before a later non-exited event", []*ownsandv1.ExecEvent{exited(&ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}), accepted}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := endsWithZeroExitCode(tt.events); got != tt.want {
				t.Errorf("endsWithZeroExitCode(%v) = %v, want %v", tt.events, got, tt.want)
			}
		})
	}
}

// keepAlive sends relay keepalives until stopped.
func keepAlive(r *testenv.FakeRelay) func() {
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				r.SendFrame(&ownsandv1.DataFrame{Kind: ownsandv1.DataFrameKind_DATA_FRAME_KIND_RELAY_KEEPALIVE, Payload: &ownsandv1.DataFrame_RelayKeepalive{RelayKeepalive: &ownsandv1.RelayKeepalive{}}})
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}

func TestRelayStreamTimers(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	var modeV atomic.Value
	modeV.Store("")
	r := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		switch modeV.Load().(string) {
		case "silent":
		case "session-end":
			s.Send(&ownsandv1.SessionEnd{Reason: ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED})
		case "long":
			s.Send(&ownsandv1.RequestAccepted{})
		case "large-then-accepted", "small-then-accepted":
			// The acceptance timeout is 1 s in tests. A frame at 0.6 s moves the
			// deadline to 1.6 s only when it is large; the notice at 1.3 s
			// comes after the original deadline.
			size := 1
			if modeV.Load().(string) == "large-then-accepted" {
				size = 2 * relay.LargeFrameBytes
			}
			time.Sleep(600 * time.Millisecond)
			s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 0, Data: make([]byte, size)}}})
			time.Sleep(700 * time.Millisecond)
			s.Send(&ownsandv1.RequestAccepted{})
			s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}})
		}
	})
	stop := keepAlive(r)
	defer func() { stop() }()
	run := func() ([]*ownsandv1.ExecEvent, error, time.Duration) {
		req := newExec(org.ID, sandboxID)
		grant, err := authorizeExec(t, org.OwnerClient, req)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		es, err := env.ClientsWith(testenv.UserToken(org.Owner), grantHeader(grant.GetGrantId())).Relay.Exec(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err, time.Since(start)
		}
		events, err := collectExec(t, es)
		return events, err, time.Since(start)
	}
	// Session end from the agent: unavailable with the reason.
	modeV.Store("session-end")
	_, err, _ := run()
	if testenv.Code(err) != connect.CodeUnavailable || errDetail(err).GetSessionEndReason() != ownsandv1.SessionEndReason_SESSION_END_REASON_REVOKED {
		t.Fatalf("session end: %v", err)
	}
	// No accepted notice while the agent keeps sending keepalives every 50 ms:
	// the keepalives do not extend the wait, so the call ends with
	// unavailable after the acceptance timeout (1 s in tests), with keepalive
	// events before it and a stream close sent.
	modeV.Store("silent")
	events, err, took := run()
	if testenv.Code(err) != connect.CodeUnavailable || len(events) == 0 || events[0].GetKeepalive() == nil {
		t.Fatalf("acceptance timeout: %v, %d events", err, len(events))
	}
	if took > 2*time.Second {
		t.Fatalf("acceptance timeout after %v, want about 1 s although keepalives kept arriving", took)
	}
	// A small frame of the stream does not extend the wait either: the notice
	// after the original deadline finds the call already ended.
	modeV.Store("small-then-accepted")
	if _, err, took = run(); testenv.Code(err) != connect.CodeUnavailable || took > 1500*time.Millisecond {
		t.Fatalf("small frame: %v after %v, want unavailable at about 1 s", err, took)
	}
	// A large frame extends the wait by one acceptance timeout from its
	// arrival, so the notice behind it is accepted.
	modeV.Store("large-then-accepted")
	events, err, took = run()
	if err != nil || took < 1300*time.Millisecond {
		t.Fatalf("large frame: %v after %v, want the notice accepted after the original deadline", err, took)
	}
	if !hasAccepted(events) {
		t.Fatalf("large frame: events = %v, want an accepted event", events)
	}
	// Accepted and silent: keepalives, then the rotation with an OK status
	// and no final event before the rotation limit (3 s in tests).
	modeV.Store("long")
	events, err, took = run()
	requireRotation(t, events, err, took)
}

// requireRotation asserts the result of a relay call that the rotation limit
// ended: no error, the full rotation time, keepalives as the last event and at
// least five keepalives. It checks for an empty event list first so that a
// call that ended early reports its error instead of an index panic.
func requireRotation(t fixtureT, events []*ownsandv1.ExecEvent, err error, took time.Duration) {
	t.Helper()
	if len(events) == 0 {
		t.Fatalf("rotation: no events after %v, stream error: %v", took, err)
	}
	if err != nil || took < 2900*time.Millisecond || events[len(events)-1].GetKeepalive() == nil {
		t.Fatalf("rotation: %v after %v", err, took)
	}
	keepalives := 0
	for _, e := range events {
		if e.GetKeepalive() != nil {
			keepalives++
		}
	}
	if keepalives < 5 {
		t.Fatalf("keepalives = %d", keepalives)
	}
}

// exitingT is a fixtureT whose Fatalf records the message and ends the
// calling goroutine, as testing.T does. Unlike recordingT it never lets the
// helper continue past a failed check.
type exitingT struct {
	failed  bool
	message string
}

func (r *exitingT) Helper() {}

func (r *exitingT) Fatalf(format string, args ...any) {
	r.failed = true
	r.message = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// runRequireRotation runs requireRotation on its own goroutine, because a
// failed Fatalf ends that goroutine.
func runRequireRotation(events []*ownsandv1.ExecEvent, err error, took time.Duration) *exitingT {
	rec := &exitingT{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		requireRotation(rec, events, err, took)
	}()
	<-done
	return rec
}

func TestRequireRotation(t *testing.T) {
	t.Parallel()
	keepalive := &ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Keepalive{Keepalive: &ownsandv1.Keepalive{}}}
	var normal []*ownsandv1.ExecEvent
	for range 5 {
		normal = append(normal, keepalive)
	}
	if rec := runRequireRotation(normal, nil, 3*time.Second); rec.failed {
		t.Fatalf("normal result failed: %s", rec.message)
	}
	// A clean, long call without events is the case that indexed an empty
	// slice before the guard: it must fail through the test handle.
	if rec := runRequireRotation(nil, nil, 3*time.Second); !rec.failed || !strings.Contains(rec.message, "no events after 3s") {
		t.Fatalf("empty clean result: failed=%t message=%q", rec.failed, rec.message)
	}
	rec := runRequireRotation(nil, connect.NewError(connect.CodeUnavailable, errors.New("stream gone")), 120*time.Millisecond)
	if !rec.failed {
		t.Fatal("empty result passed")
	}
	for _, want := range []string{"no events", "120ms", "stream gone"} {
		if !strings.Contains(rec.message, want) {
			t.Fatalf("message %q lacks %q", rec.message, want)
		}
	}
}

// failGrantSender makes the relay grant enqueue fail with err while the
// returned switch is on, and queues on the live channel otherwise. It
// reproduces a live channel whose outbound queue cannot take the grant before
// the caller's context ends.
func failGrantSender(env *testenv.Env, err error) (fail *atomic.Bool, entered chan struct{}) {
	fail = &atomic.Bool{}
	fail.Store(true)
	entered = make(chan struct{}, 8)
	env.App.Plane.SetDataPathSender(func(ctx context.Context, conn *hub.Conn, e *ownsandv1.AgentEnvelope) error {
		entered <- struct{}{}
		if fail.Load() {
			return err
		}
		return conn.Send(ctx, e)
	})
	return fail, entered
}

func grantsReceived(agent *testenv.FakeAgent) (ids []string) {
	for _, e := range agent.Received() {
		if g := e.GetRelayGrant(); g != nil {
			ids = append(ids, g.GetGrantId())
		}
	}
	return ids
}

// TestAuthorizeRelayEnqueueFailure covers a relay grant that cannot be queued
// on a live agent channel: the reservation is released, so a retry with the
// same authorization_id sends the grant again and returns its ID after the
// agent acknowledges it; the failure is logged with the grant ID and an error
// category.
func TestAuthorizeRelayEnqueueFailure(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient
	req := newExec(org.ID, sandboxID)
	authID, _ := uuidv7.NewString()
	areq := &ownsandv1.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID}
	fail, _ := failGrantSender(env, context.Canceled)
	_, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if testenv.Code(err) != connect.CodeCanceled || errDetail(err).GetRetryAfter() != nil {
		t.Fatalf("enqueue failure: %v", err)
	}
	if n := env.App.Plane.Grants.Len(); n != 0 {
		t.Fatalf("%d grants after the failed enqueue", n)
	}
	if len(grantsReceived(agent)) != 0 {
		t.Fatal("the agent received a grant that was never queued")
	}
	logs := env.Logs.String()
	if !strings.Contains(logs, `"msg":"relay_grant_enqueue_failed"`) || !strings.Contains(logs, `"error_category":"context_canceled"`) || !strings.Contains(logs, `"grant_id"`) {
		t.Fatalf("no structured enqueue failure event in the logs")
	}
	// The retry reserves and sends again, and returns the ID after the ack.
	fail.Store(false)
	retry, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if ids := grantsReceived(agent); len(ids) != 1 || ids[0] != retry.Msg.GetGrantId() {
		t.Fatalf("grants sent = %v, returned %s", ids, retry.Msg.GetGrantId())
	}
	if env.App.Plane.Grants.Len() != 1 || env.App.Plane.Grants.Admittable(retry.Msg.GetGrantId()) == nil {
		t.Fatal("the retried grant is not the one live grant")
	}
	// An identical retry of the installed grant returns the same ID.
	again, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if err != nil || again.Msg.GetGrantId() != retry.Msg.GetGrantId() {
		t.Fatalf("identical retry: %v %v", again, err)
	}
}

// TestAuthorizeRelayReplacementEnqueueFailure covers a replacement whose
// grant cannot be queued: the predecessor stays live and can be replaced
// again, and the retry of the replacement succeeds.
func TestAuthorizeRelayReplacementEnqueueFailure(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient
	req := newExec(org.ID, sandboxID)
	authID, _ := uuidv7.NewString()
	areq := &ownsandv1.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID}
	first, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if err != nil {
		t.Fatal(err)
	}
	prev := first.Msg.GetGrantId()
	repID, _ := uuidv7.NewString()
	rep := proto.Clone(areq).(*ownsandv1.AuthorizeRelayRequest)
	rep.AuthorizationId = repID
	rep.ReplacesGrantId = &prev
	fail, _ := failGrantSender(env, context.Canceled)
	if _, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(rep)); testenv.Code(err) != connect.CodeCanceled {
		t.Fatalf("replacement enqueue failure: %v", err)
	}
	if env.App.Plane.Grants.Admittable(prev) == nil || env.App.Plane.Grants.Len() != 1 {
		t.Fatalf("the predecessor was not kept alone: len=%d", env.App.Plane.Grants.Len())
	}
	if got := env.App.Plane.Grants.Get(prev); got.Successor != "" {
		t.Fatalf("the predecessor keeps the successor link %q", got.Successor)
	}
	// The retry is a replacement again (not aborted by a stale successor).
	fail.Store(false)
	repl, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(rep))
	if err != nil {
		t.Fatalf("replacement retry: %v", err)
	}
	agent.WaitFor("replacement grant", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetRelayGrant().GetGrantId() == repl.Msg.GetGrantId() && e.GetRelayGrant().GetReplacesGrantId() == prev
	})
	testenv.Eventually(t, "predecessor replaced", func() bool {
		return env.App.Plane.Grants.Get(prev) == nil && env.App.Plane.Grants.Admittable(repl.Msg.GetGrantId()) != nil
	})
}

// installPredecessorReleaseHook installs a grant sender hook that, before it
// queues the grant, makes the agent release the grant prev (when release is
// set) and waits up to wait until the registry has freed it. The hook runs on
// an RPC handler goroutine, where a fatal test helper such as
// testenv.Eventually must not run: FailNow ends the calling goroutine with
// runtime.Goexit, which skips the enqueue and the handler's cleanup. A wait
// that times out returns an error from the hook instead, which takes the
// ordinary grant-enqueue failure path, and records the diagnostic. The
// returned function reports the recorded diagnostic to the test goroutine,
// because the server redacts a sender error from the RPC error.
func installPredecessorReleaseHook(env *testenv.Env, agent *testenv.FakeAgent, prev string, release bool, wait time.Duration) func() error {
	var (
		mu       sync.Mutex
		hookFail error
	)
	env.App.Plane.SetDataPathSender(func(ctx context.Context, conn *hub.Conn, e *ownsandv1.AgentEnvelope) error {
		if release {
			agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RelayGrantRelease{RelayGrantRelease: &ownsandv1.RelayGrantRelease{GrantId: prev}}})
		}
		deadline := time.NewTimer(wait)
		defer deadline.Stop()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for env.App.Plane.Grants.Get(prev) != nil {
			select {
			case <-tick.C:
			case <-deadline.C:
				err := fmt.Errorf("the predecessor %s stayed registered %v after its release", prev, wait)
				mu.Lock()
				hookFail = err
				mu.Unlock()
				return err
			case <-ctx.Done():
				err := fmt.Errorf("waiting for the release of the predecessor %s: %w", prev, ctx.Err())
				mu.Lock()
				hookFail = err
				mu.Unlock()
				return err
			}
		}
		return conn.Send(ctx, e)
	})
	return func() error {
		mu.Lock()
		defer mu.Unlock()
		return hookFail
	}
}

// TestAuthorizeRelayKeepsPredecessorAfterRelease covers a predecessor that the
// agent releases after the replacement message was built and before it is
// queued: the queued grant keeps its original replaces_grant_id, and the
// registry has already freed the predecessor.
func TestAuthorizeRelayKeepsPredecessorAfterRelease(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient
	req := newExec(org.ID, sandboxID)
	authID, _ := uuidv7.NewString()
	areq := &ownsandv1.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID}
	first, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if err != nil {
		t.Fatal(err)
	}
	prev := first.Msg.GetGrantId()
	repID, _ := uuidv7.NewString()
	rep := proto.Clone(areq).(*ownsandv1.AuthorizeRelayRequest)
	rep.AuthorizationId = repID
	rep.ReplacesGrantId = &prev
	// The sender hook runs after the message is built and before it is
	// queued: release the predecessor through the agent channel there.
	hookErr := installPredecessorReleaseHook(env, agent, prev, true, 10*time.Second)
	repl, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(rep))
	if err != nil {
		// The server redacts the sender error, so the hook's own diagnostic
		// is the more precise failure.
		if err := hookErr(); err != nil {
			t.Fatal(err)
		}
		t.Fatalf("replacement: %v", err)
	}
	g := agent.WaitFor("replacement grant", func(e *ownsandv1.AgentEnvelope) bool { return e.GetRelayGrant().GetGrantId() == repl.Msg.GetGrantId() }).GetRelayGrant()
	if g.ReplacesGrantId == nil || g.GetReplacesGrantId() != prev {
		t.Fatalf("queued grant lost its predecessor: replaces_grant_id = %v", g.ReplacesGrantId)
	}
	if env.App.Plane.Grants.Get(prev) != nil || env.App.Plane.Grants.Admittable(repl.Msg.GetGrantId()) == nil {
		t.Fatal("the registry did not free the predecessor and install the successor")
	}
}

// TestAuthorizeRelayReportsPredecessorReleaseTimeout covers a predecessor that
// stays registered: the sender hook returns an error on the RPC handler
// goroutine, the grant takes the enqueue failure path, and the diagnostic
// reaches the test goroutine.
func TestAuthorizeRelayReportsPredecessorReleaseTimeout(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, _, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient
	req := newExec(org.ID, sandboxID)
	authID, _ := uuidv7.NewString()
	areq := &ownsandv1.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID}
	first, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if err != nil {
		t.Fatal(err)
	}
	prev := first.Msg.GetGrantId()
	repID, _ := uuidv7.NewString()
	rep := proto.Clone(areq).(*ownsandv1.AuthorizeRelayRequest)
	rep.AuthorizationId = repID
	rep.ReplacesGrantId = &prev
	// The agent never releases the predecessor.
	hookErr := installPredecessorReleaseHook(env, nil, prev, false, 200*time.Millisecond)
	if _, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(rep)); err == nil {
		t.Fatal("the replacement succeeded although the predecessor was never released")
	}
	err = hookErr()
	if err == nil || !strings.Contains(err.Error(), prev) {
		t.Fatalf("the hook did not report the predecessor timeout: %v", err)
	}
	if env.App.Plane.Grants.Get(prev) == nil {
		t.Fatal("the predecessor was removed although the agent never released it")
	}
}

// TestAuthorizeRelayAckWithoutReplacedGrant covers an acknowledgement of a
// replacement that does not name the predecessor: the predecessor stays
// installed and a later replacement of it succeeds instead of aborting.
func TestAuthorizeRelayAckWithoutReplacedGrant(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient
	req := newExec(org.ID, sandboxID)
	authID, _ := uuidv7.NewString()
	areq := &ownsandv1.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID}
	first, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
	if err != nil {
		t.Fatal(err)
	}
	prev := first.Msg.GetGrantId()
	agent.SetOnGrant(func(g *ownsandv1.RelayGrant) *ownsandv1.RelayGrantAck {
		return &ownsandv1.RelayGrantAck{GrantId: g.GetGrantId(), Result: ownsandv1.RelayGrantResult_RELAY_GRANT_RESULT_ACCEPTED}
	})
	replace := func() (*connect.Response[ownsandv1.AuthorizeRelayResponse], error) {
		id, _ := uuidv7.NewString()
		rep := proto.Clone(areq).(*ownsandv1.AuthorizeRelayRequest)
		rep.AuthorizationId = id
		rep.ReplacesGrantId = &prev
		return c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(rep))
	}
	if _, err := replace(); err != nil {
		t.Fatalf("first replacement: %v", err)
	}
	if env.App.Plane.Grants.Admittable(prev) == nil {
		t.Fatal("the predecessor was removed by an acknowledgement that did not name it")
	}
	if _, err := replace(); err != nil {
		t.Fatalf("second replacement of the same predecessor: %v", err)
	}
}

// TestAuthorizeRelayEnqueueFailureWakesWaiters covers a concurrent call of
// the same authorization_id that waits on the reservation: when the enqueue
// fails, the waiter is woken by the delivery failure and returns unavailable
// (retryable, no grant-limit delay), not resource_exhausted. The test orders
// the two calls with the sender and wait observer instead of sleeping, and
// tells a woken waiter from an acknowledgement timeout or a second enqueue
// attempt by the exact message and the count of sender calls.
func TestAuthorizeRelayEnqueueFailureWakesWaiters(t *testing.T) {
	t.Parallel()
	const barrierTimeout = 10 * time.Second
	env := testenv.New(t)
	ctx := context.Background()
	org, _, sandboxID := runningSandbox(t, env)
	c := org.OwnerClient
	req := newExec(org.ID, sandboxID)
	authID, _ := uuidv7.NewString()
	areq := &ownsandv1.AuthorizeRelayRequest{OrganizationId: org.ID, SandboxId: sandboxID, OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
		OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID}
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseSender := func() { releaseOnce.Do(func() { close(release) }) }
	// Release a sender that is still blocked when the test ends early.
	t.Cleanup(releaseSender)
	var senderCalls atomic.Int32
	entered := make(chan struct{}, 2)
	env.App.Plane.SetDataPathSender(func(ctx context.Context, conn *hub.Conn, e *ownsandv1.AgentEnvelope) error {
		senderCalls.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return context.DeadlineExceeded
	})
	waiting := make(chan struct{}, 2)
	env.App.Plane.SetGrantWaitObserver(func(string) { waiting <- struct{}{} })
	first := make(chan error, 1)
	second := make(chan error, 1)
	go func() {
		_, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
		first <- err
	}()
	select {
	case <-entered:
	case <-time.After(barrierTimeout):
		t.Fatal("the first call did not reach the grant sender")
	}
	go func() {
		_, err := c.DataPath.AuthorizeRelay(ctx, connect.NewRequest(areq))
		second <- err
	}()
	// The second call must find the pending reservation and wait on it before
	// the sender fails; it must not enqueue the grant itself.
	select {
	case <-waiting:
	case <-entered:
		t.Fatal("the second call entered the grant sender instead of waiting on the reservation")
	case <-time.After(barrierTimeout):
		t.Fatal("the second call did not wait on the pending reservation")
	}
	releaseSender()
	check := func(name string, ch <-chan error, wantCode connect.Code, wantMessage string) {
		t.Helper()
		select {
		case err := <-ch:
			var ce *connect.Error
			if !errors.As(err, &ce) {
				t.Fatalf("%s call: %v, want a connect error", name, err)
			}
			if ce.Code() != wantCode || errDetail(err).GetRetryAfter() != nil || ce.Message() != wantMessage {
				t.Fatalf("%s call: code %v message %q retry_after %v, want %v %q without retry_after",
					name, ce.Code(), ce.Message(), errDetail(err).GetRetryAfter(), wantCode, wantMessage)
			}
		case <-time.After(barrierTimeout):
			t.Fatalf("the %s call did not return after the enqueue failure", name)
		}
	}
	check("first", first, connect.CodeDeadlineExceeded, context.DeadlineExceeded.Error())
	check("second", second, connect.CodeUnavailable, "the relay grant could not be delivered to the agent")
	if n := senderCalls.Load(); n != 1 {
		t.Fatalf("grant sender called %d times, want 1", n)
	}
	if n := env.App.Plane.Grants.Len(); n != 0 {
		t.Fatalf("%d grants left", n)
	}
}

// TestRelayRotationWithQueuedFrames checks that the rotation deadline holds
// on every receive, not only on an empty wake. The long keepalive keeps the
// handler's ticker from waking it near the deadline, so the only receives
// after the deadline carry frames: the call must end with an OK status at the
// first of them, and neither that frame nor the exit event behind it is
// forwarded.
func TestRelayRotationWithQueuedFrames(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, func(o *app.Options) {
		o.RelayTiming = &api.RelayTiming{Rotation: 2 * time.Second, Keepalive: 30 * time.Second, Acceptance: 30 * time.Second,
			RequestDeadline: 10 * time.Second, GrantAck: time.Second, Signaling: 2 * time.Second}
	})
	org, agent, sandboxID := runningSandbox(t, env)
	r := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		s.Send(&ownsandv1.RequestAccepted{})
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 0, Data: []byte("before")}}})
		time.Sleep(2500 * time.Millisecond) // past the rotation deadline
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Stdout{Stdout: &ownsandv1.ExecOutput{Offset: 6, Data: []byte("after")}}})
		s.Send(&ownsandv1.ExecEvent{Event: &ownsandv1.ExecEvent_Exited{Exited: &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: 0}}}})
	})
	stop := keepAlive(r)
	defer stop()
	req := newExec(org.ID, sandboxID)
	grant, err := authorizeExec(t, org.OwnerClient, req)
	if err != nil {
		t.Fatal(err)
	}
	classABefore := usageOf(t, env, org.ID)[meterClassA]
	es, err := env.ClientsWith(testenv.UserToken(org.Owner), grantHeader(grant.GetGrantId())).Relay.Exec(context.Background(), connect.NewRequest(req))
	if err != nil {
		t.Fatal(err)
	}
	events, err := collectExec(t, es)
	if err != nil {
		t.Fatalf("rotation with queued frames: %v", err)
	}
	// A rotation ends with OK, so the call meter counts the stream once. The
	// handler records the usage just after the client read the end of the
	// stream.
	testenv.Eventually(t, "rotated stream counted once", func() bool { return usageOf(t, env, org.ID)[meterClassA] == classABefore+1 })
	// The events are the accepted notice and the output before the deadline.
	if len(events) != 2 || events[0].GetAccepted() == nil || string(events[1].GetStdout().GetData()) != "before" {
		t.Fatalf("events = %v, want only the events before the deadline", events)
	}
}

// sweepRevocationsNow calls the revocation sweep directly and returns the
// number of pending revocations that remain.
func sweepRevocationsNow(env *testenv.Env) int {
	env.App.Plane.SweepExpired(context.Background())
	return env.App.Plane.PendingRevocations()
}

// TestUnacknowledgedSessionRevocationExpires checks that a pending session
// revocation that the agent never acknowledges is deleted at the absolute
// expiry of the session, and not before, while the channel stays open.
func TestUnacknowledgedSessionRevocationExpires(t *testing.T) {
	t.Parallel()
	env := testenv.NewWithoutPeriodicRevocationSweep(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	agent.SetAckRevocations(false)
	key := env.Clients(org.APIKey)
	resp, err := key.DataPath.OpenSession(ctx, connect.NewRequest(&ownsandv1.OpenSessionRequest{OrganizationId: org.ID, SandboxId: sandboxID, SdpOffer: "v=0"}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := org.OwnerClient.APIKey.RevokeApiKey(ctx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: org.APIKeyID})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("session revocation", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetSessionId() == resp.Msg.GetSessionId()
	})
	if n := env.App.Plane.PendingRevocations(); n != 1 {
		t.Fatalf("pending revocations = %d, want 1", n)
	}
	env.Clock.Advance(time.Hour - time.Second)
	if n := sweepRevocationsNow(env); n != 1 {
		t.Fatalf("pending revocations one second before the session expiry = %d, want 1", n)
	}
	env.Clock.Advance(time.Second)
	if n := sweepRevocationsNow(env); n != 0 {
		t.Fatalf("pending revocations at the session expiry = %d, want 0", n)
	}
	if !strings.Contains(env.Logs.String(), "session_revocation_expired") {
		t.Fatal("the expiry of the revocation is not logged")
	}
}

// TestUnacknowledgedGrantRevocationExpires checks the same for a relay grant:
// the revocation lives until the grant stops being revocable (stream deadline
// plus the delivery margin), and OpenSession sweeps it without the periodic
// worker.
func TestUnacknowledgedGrantRevocationExpires(t *testing.T) {
	t.Parallel()
	env := testenv.NewWithoutPeriodicRevocationSweep(t)
	ctx := context.Background()
	org, agent, sandboxID := runningSandbox(t, env)
	agent.SetAckRevocations(false)
	req := newExec(org.ID, sandboxID)
	grant, err := authorizeExec(t, env.Clients(org.APIKey), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := org.OwnerClient.APIKey.RevokeApiKey(ctx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: org.APIKeyID})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("grant revocation", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetRelayGrantId() == grant.GetGrantId()
	})
	end := grants.StreamDeadline + grants.DeliveryMargin
	env.Clock.Advance(end - time.Second)
	if n := sweepRevocationsNow(env); n != 1 {
		t.Fatalf("pending revocations one second before the grant stops being revocable = %d, want 1", n)
	}
	env.Clock.Advance(time.Second)
	if n := env.App.Plane.PendingRevocations(); n != 1 {
		t.Fatalf("pending revocations at the grant expiry before OpenSession = %d, want 1", n)
	}
	// An OpenSession of another principal runs the sweep.
	if _, err := org.OwnerClient.DataPath.OpenSession(ctx, connect.NewRequest(&ownsandv1.OpenSessionRequest{OrganizationId: org.ID, SandboxId: sandboxID, SdpOffer: "v=0"})); err != nil {
		t.Fatal(err)
	}
	if n := env.App.Plane.PendingRevocations(); n != 0 {
		t.Fatalf("pending revocations after OpenSession at the grant expiry = %d, want 0", n)
	}
}

// enqueueWaitContext signals when Conn.Send reaches its full-queue wait.
// Conn.Send checks Err without calling Done when the queue has room.
type enqueueWaitContext struct {
	context.Context
	waiting chan struct{}
}

func (c enqueueWaitContext) Done() <-chan struct{} {
	close(c.waiting)
	return c.Context.Done()
}

func TestDataPathSaturatedEnqueue(t *testing.T) {
	t.Parallel()
	for _, rpc := range []string{"OpenSession", "AuthorizeRelay"} {
		for _, tc := range []struct {
			name    string
			code    connect.Code
			sendErr error
		}{
			{"canceled", connect.CodeCanceled, context.Canceled},
			{"deadline", connect.CodeDeadlineExceeded, context.DeadlineExceeded},
			{"closed", connect.CodeUnavailable, hub.ErrChannelClosed},
		} {
			t.Run(rpc+"/"+tc.name, func(t *testing.T) {
				env := testenv.New(t)
				env.App.Service.Hub.QueueFullWait = committedStateQueueFullWait
				org, agent, sandboxID := runningSandbox(t, env)
				saturate(t, env, agent)
				defer agent.ResumeReads()
				conn := env.App.Service.Hub.Get(agent.Device.ID)
				queued := conn.PendingOutbound()

				req := newExec(org.ID, sandboxID)
				authID, _ := uuidv7.NewString()
				grantReq := &ownsandv1.AuthorizeRelayRequest{
					OrganizationId: org.ID, SandboxId: sandboxID, AuthorizationId: authID,
					OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC,
					OperationId:   req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req),
				}
				// Scope cancellation to the server handler so the client can
				// still receive the status over HTTP.
				var cancelHandler context.CancelFunc
				svc := env.App.Service
				interceptors := svc.Interceptors(&api.Authenticator{Service: svc}, config.ClientAddressDirect)
				interceptors = append(interceptors, connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
					return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
						ctx, cancel := context.WithCancel(ctx)
						defer cancel()
						cancelHandler = cancel
						return next(ctx, req)
					}
				}))
				_, handler := ownsandv1connect.NewDataPathServiceHandler(api.DataPathHandler{DataPlane: env.App.Plane}, connect.WithInterceptors(interceptors...))
				server := httptest.NewServer(handler)
				t.Cleanup(server.Close)

				client := ownsandv1connect.NewDataPathServiceClient(server.Client(), server.URL)
				call := func(ctx context.Context) error {
					if rpc == "OpenSession" {
						req := openSessionRequest(org.ID, sandboxID)
						req.Header().Set("Authorization", "Bearer "+org.APIKey)
						_, err := client.OpenSession(ctx, req)
						return err
					}
					req := connect.NewRequest(grantReq)
					req.Header().Set("Authorization", "Bearer "+org.APIKey)
					_, err := client.AuthorizeRelay(ctx, req)
					return err
				}
				waiting := make(chan struct{})
				sendResult := make(chan error, 1)
				env.App.Plane.SetDataPathSender(func(ctx context.Context, conn *hub.Conn, e *ownsandv1.AgentEnvelope) error {
					if tc.code == connect.CodeDeadlineExceeded {
						deadline, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
						defer cancel()
						ctx = deadline
					}
					err := conn.Send(enqueueWaitContext{Context: ctx, waiting: waiting}, e)
					if tc.code == connect.CodeUnavailable {
						// A cancellation after Send returns must leave the
						// channel failure status intact.
						cancelHandler()
					}
					sendResult <- err
					return err
				})
				ctx, cancel := context.WithTimeout(t.Context(), rpcTimeout)
				defer cancel()
				result := make(chan error, 1)
				go func() { result <- call(ctx) }()

				select {
				case <-waiting:
				case err := <-result:
					t.Fatalf("RPC returned before the full-queue wait: %v", err)
				case <-ctx.Done():
					t.Fatal("RPC did not reach the full-queue wait")
				}
				switch tc.code {
				case connect.CodeCanceled:
					cancelHandler()
				case connect.CodeUnavailable:
					conn.Close(hub.ErrChannelClosed)
				}
				if err := <-result; testenv.Code(err) != tc.code {
					t.Fatalf("RPC returned %v, want %v", err, tc.code)
				}
				select {
				case err := <-sendResult:
					if !errors.Is(err, tc.sendErr) {
						t.Fatalf("agent enqueue returned %v, want %v", err, tc.sendErr)
					}
				default:
					t.Fatal("agent enqueue did not return")
				}
				if n := conn.PendingOutbound(); n != queued {
					t.Errorf("queued envelopes after failed send = %d, want %d", n, queued)
				}
				if n := env.App.Plane.SessionCount(); n != 0 {
					t.Errorf("sessions after failed send = %d, want 0", n)
				}
				if n := env.App.Plane.Grants.Len(); n != 0 {
					t.Errorf("grants after failed send = %d, want 0", n)
				}
				if n := env.App.Plane.PendingRevocations(); n != 0 {
					t.Errorf("pending revocations after failed send = %d, want 0", n)
				}
				if tc.code == connect.CodeUnavailable {
					return
				}

				env.App.Plane.SetDataPathSender(nil)
				agent.ResumeReads()
				testenv.Eventually(t, "agent queue drained", func() bool { return conn.PendingOutbound() == 0 })
				retryCtx, cancelRetry := context.WithTimeout(t.Context(), rpcTimeout)
				defer cancelRetry()
				if err := call(retryCtx); err != nil {
					t.Fatalf("retry: %v", err)
				}
				var offers, grants int
				for _, msg := range agent.Received() {
					if isOffer(msg) {
						offers++
					}
					if msg.GetRelayGrant() != nil {
						grants++
					}
				}
				if rpc == "OpenSession" && (offers != 1 || grants != 0) ||
					rpc == "AuthorizeRelay" && (offers != 0 || grants != 1) {
					t.Fatalf("agent received %d offers and %d grants after retrying %s", offers, grants, rpc)
				}
			})
		}
	}
}
