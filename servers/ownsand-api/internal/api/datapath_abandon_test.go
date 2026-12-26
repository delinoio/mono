// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/api"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/config"
	"github.com/delinoio/mono/servers/ownsand-api/internal/hub"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

// shortSignaling shortens the signaling wait of OpenSession, so a test that
// lets it time out does not wait for the contract value.
func shortSignaling(d time.Duration) testenv.Option {
	return func(o *app.Options) {
		t := *o.RelayTiming
		t.Signaling = d
		o.RelayTiming = &t
	}
}

func openSessionRequest(orgID, sandboxID string) *connect.Request[ownsandv1.OpenSessionRequest] {
	return connect.NewRequest(&ownsandv1.OpenSessionRequest{OrganizationId: orgID, SandboxId: sandboxID, SdpOffer: "v=0"})
}

func isOffer(e *ownsandv1.AgentEnvelope) bool { return e.GetSignaling().GetOffer() != nil }

func sendSignalingAnswer(agent *testenv.FakeAgent, sessionID string) {
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_Signaling{Signaling: &ownsandv1.SignalingMessage{
		Message: &ownsandv1.SignalingMessage_Answer{Answer: &ownsandv1.SignalingAnswer{SessionId: sessionID, Sdp: "v=0"}},
	}}})
}

// silentAgent makes the fake agent receive offers without answering them.
func silentAgent(agent *testenv.FakeAgent) {
	agent.SetOnOffer(func(*ownsandv1.SignalingOffer) *ownsandv1.SignalingAnswer { return nil })
}

// revocationsOf returns the session revocations that the agent received for
// the session ID.
func revocationsOf(agent *testenv.FakeAgent, sessionID string) []*ownsandv1.SessionRevocation {
	var out []*ownsandv1.SessionRevocation
	for _, e := range agent.Received() {
		if r := e.GetSessionRevocation(); r != nil && r.GetSessionId() == sessionID {
			out = append(out, r)
		}
	}
	return out
}

// settleChannel makes a successful round trip over the agent channel. The
// channel is ordered, so every envelope that the server enqueued before the
// call has reached the agent when it returns.
func settleChannel(t *testing.T, env *testenv.Env, agent *testenv.FakeAgent, org *testenv.Org, sandboxID string) {
	t.Helper()
	agent.SetOnOffer(nil)
	resp, err := env.Clients(org.APIKey).DataPath.OpenSession(context.Background(), openSessionRequest(org.ID, sandboxID))
	if err != nil {
		t.Fatalf("settle round trip: %v", err)
	}
	agent.WaitFor("settle offer", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSignaling().GetOffer().GetSessionId() == resp.Msg.GetSessionId()
	})
}

// fixtureT is the part of testing.T that the revocation-count helpers use, so
// a test can check that a helper reports a failure.
type fixtureT interface {
	Helper()
	Fatalf(format string, args ...any)
}

// openSessionCompletions reports the OpenSession handlers that have returned,
// including their abandon cleanup. A client sees a canceled call before the
// handler has finished its cleanup, so a revocation that the cleanup queues
// late is only visible after the handler returned.
type openSessionCompletions struct{ done chan string }

func watchOpenSessionCompletions(env *testenv.Env) *openSessionCompletions {
	c := &openSessionCompletions{done: make(chan string, 64)}
	env.App.Plane.SetAfterOpenSession(func(sessionID string) { c.done <- sessionID })
	return c
}

// wait blocks until the handler of the session has returned.
func (c *openSessionCompletions) wait(t fixtureT, sessionID string) {
	t.Helper()
	timeout := time.After(15 * time.Second)
	for {
		select {
		case id := <-c.done:
			if id == sessionID {
				return
			}
		case <-timeout:
			t.Fatalf("the OpenSession handler of session %s did not return", sessionID)
			return
		}
	}
}

// requireRevocationCount waits for the handler of the session to finish, then
// makes a round trip over the ordered agent channel, so every revocation that
// the handler queued has reached the agent, and counts all revocations of the
// session.
func requireRevocationCount(t fixtureT, env *testenv.Env, agent *testenv.FakeAgent, org *testenv.Org, sandboxID string, handlers *openSessionCompletions, sessionID string, want int) {
	t.Helper()
	handlers.wait(t, sessionID)
	agent.SetOnOffer(nil)
	resp, err := org.OwnerClient.DataPath.OpenSession(context.Background(), openSessionRequest(org.ID, sandboxID))
	if err != nil {
		t.Fatalf("settle round trip: %v", err)
	}
	agent.WaitFor("settle offer", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSignaling().GetOffer().GetSessionId() == resp.Msg.GetSessionId()
	})
	if got := len(revocationsOf(agent, sessionID)); got != want {
		t.Fatalf("revocations of the session = %d, want %d", got, want)
	}
}

func ackRevocation(agent *testenv.FakeAgent, revocationID string) {
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_RevocationAck{RevocationAck: &ownsandv1.RevocationAck{RevocationId: revocationID}}})
}

// requireAbandonedSessionRevoked checks the effects of an OpenSession that
// ended after its offer was sent: the session is forgotten, the agent got one
// revocation for it, and the revocation stays pending until the agent
// acknowledges it; a repeated acknowledgement is harmless.
func requireAbandonedSessionRevoked(t *testing.T, env *testenv.Env, agent *testenv.FakeAgent, sessionID string) {
	t.Helper()
	rev := agent.WaitFor("revocation of the abandoned session", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetSessionId() == sessionID
	}).GetSessionRevocation()
	if n := env.App.Plane.OpenSessionCount(); n != 0 {
		t.Fatalf("tracked sessions = %d, want 0", n)
	}
	if n := env.App.Plane.PendingRevocations(); n != 1 {
		t.Fatalf("pending revocations = %d, want 1 until the acknowledgement", n)
	}
	ackRevocation(agent, rev.GetRevocationId())
	testenv.Eventually(t, "revocation acknowledged", func() bool { return env.App.Plane.PendingRevocations() == 0 })
	ackRevocation(agent, rev.GetRevocationId())
	// The server handles the messages of one channel in order, so the reply to
	// a later heartbeat proves that it processed the repeated acknowledgement
	// without dropping the channel.
	syncAgentChannel(agent, repeatedAckCheckpointSequence)
	select {
	case <-agent.Closed():
		t.Fatalf("agent channel closed while the server processed a repeated acknowledgement: %v", agent.CloseErr())
	default:
	}
	if n := env.App.Plane.PendingRevocations(); n != 0 {
		t.Fatalf("pending revocations after the repeated acknowledgement = %d, want 0", n)
	}
	if n := env.App.Plane.OpenSessionCount(); n != 0 {
		t.Fatalf("tracked sessions after the repeated acknowledgement = %d, want 0", n)
	}
}

// repeatedAckCheckpointSequence is the heartbeat sequence that
// requireAbandonedSessionRevoked uses to wait for the repeated acknowledgement.
const repeatedAckCheckpointSequence = 9001

// abandonCauses returns the cause of every data_path_session_abandoned log
// line that the server wrote for the session.
func abandonCauses(t *testing.T, env *testenv.Env, sessionID string) []string {
	t.Helper()
	var causes []string
	for line := range strings.SplitSeq(env.Logs.String(), "\n") {
		if !strings.Contains(line, `"msg":"data_path_session_abandoned"`) {
			continue
		}
		var entry struct {
			SessionID string `json:"session_id"`
			Cause     string `json:"cause"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("parse abandon log %q: %v", line, err)
		}
		if entry.SessionID == sessionID {
			causes = append(causes, entry.Cause)
		}
	}
	return causes
}

// requireAbandonCause checks that the server abandoned the session once and
// for the given cause. The revocation alone cannot tell the causes apart: the
// request cancellation and the signaling timeout send the same one.
func requireAbandonCause(t *testing.T, env *testenv.Env, sessionID, want string) {
	t.Helper()
	// The server writes the log line before it sends the revocation, so it is
	// there once the agent has received the revocation.
	if got := abandonCauses(t, env, sessionID); len(got) != 1 || got[0] != want {
		t.Fatalf("abandon causes of session %s = %v, want [%s]", sessionID, got, want)
	}
}

// A caller that cancels OpenSession after the offer reached the agent gets
// the session revoked on the originating channel, although the request
// context is canceled.
//
// The signaling wait is far longer than the test, so the server cannot time
// out before the cancellation. The server's abandon log names the cause, which
// proves that the cancellation and not a timeout produced the revocation.
func TestOpenSessionCancelRevokesSession(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, shortSignaling(10*time.Minute))
	org, agent, sandboxID := runningSandbox(t, env)
	agent.SetAckRevocations(false)
	silentAgent(agent)
	handlers := watchOpenSessionCompletions(env)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errs := make(chan error, 1)
	go func() {
		_, err := env.Clients(org.APIKey).DataPath.OpenSession(ctx, openSessionRequest(org.ID, sandboxID))
		errs <- err
	}()
	offer := agent.WaitFor("offer", isOffer).GetSignaling().GetOffer()
	cancel()
	if err := <-errs; testenv.Code(err) != connect.CodeCanceled {
		t.Fatalf("OpenSession error: %v, want canceled", err)
	}
	requireAbandonedSessionRevoked(t, env, agent, offer.GetSessionId())
	requireAbandonCause(t, env, offer.GetSessionId(), "request_canceled")
	requireRevocationCount(t, env, agent, org, sandboxID, handlers, offer.GetSessionId(), 1)
}

// A duplicate revocation that the cleanup of a canceled OpenSession queues
// after the client saw the cancellation must fail the revocation count. The
// cleanup waits for the cancellation to reach the client, then queues a second
// revocation, so a count that ignores handler completion would pass.
func TestOpenSessionCancelWithLateDuplicateRevocationFails(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	agent.SetAckRevocations(false)
	silentAgent(agent)
	handlers := watchOpenSessionCompletions(env)
	clientDone := make(chan struct{})
	env.App.Plane.SetDuringAbandon(func(ctx context.Context, _ string, queueDuplicate func()) {
		select {
		case <-clientDone:
		case <-ctx.Done():
		}
		// Stay longer than a round trip over the agent channel, so a count
		// that does not wait for the handler misses the duplicate.
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
		}
		queueDuplicate()
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errs := make(chan error, 1)
	go func() {
		_, err := env.Clients(org.APIKey).DataPath.OpenSession(ctx, openSessionRequest(org.ID, sandboxID))
		errs <- err
	}()
	offer := agent.WaitFor("offer", isOffer).GetSignaling().GetOffer()
	cancel()
	if err := <-errs; testenv.Code(err) != connect.CodeCanceled {
		t.Fatalf("OpenSession error: %v, want canceled", err)
	}
	close(clientDone)
	rec := &recordingT{}
	requireRevocationCount(rec, env, agent, org, sandboxID, handlers, offer.GetSessionId(), 1)
	if !rec.failed || !strings.Contains(rec.message, "revocations of the session = 2, want 1") {
		t.Fatalf("the late duplicate revocation did not fail the count: failed=%t message=%q", rec.failed, rec.message)
	}
}

// recordingT records the first failure instead of ending the test.
type recordingT struct {
	failed  bool
	message string
}

func (r *recordingT) Helper() {}

func (r *recordingT) Fatalf(format string, args ...any) {
	if !r.failed {
		r.failed, r.message = true, fmt.Sprintf(format, args...)
	}
}

// endOnAnswerContext stays active while OpenSession waits for the answer.
// After answerReady closes, the next Err check ends the context. The test
// closes answerReady only from the decision hook, after OpenSession has
// selected a timely answer, so the context ends strictly after the select.
type endOnAnswerContext struct {
	context.Context
	answerReady <-chan struct{}
	end         context.CancelCauseFunc
	cause       error
}

func (c endOnAnswerContext) Err() error {
	select {
	case <-c.answerReady:
		c.end(c.cause)
	default:
	}
	return context.Cause(c.Context)
}

func TestOpenSessionEndedContextOnSuccessfulAnswer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		cause       error
		code        connect.Code
		revokeFirst bool
	}{
		{name: "canceled", cause: context.Canceled, code: connect.CodeCanceled},
		{name: "deadline", cause: context.DeadlineExceeded, code: connect.CodeDeadlineExceeded},
		{name: "already_revoked", cause: context.Canceled, code: connect.CodeCanceled, revokeFirst: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := testenv.New(t)
			org, agent, sandboxID := runningSandbox(t, env)
			agent.SetAckRevocations(false)
			silentAgent(agent)

			handlers := watchOpenSessionCompletions(env)
			answerReady := make(chan struct{})
			// End the context only once the handler has selected a timely
			// answer. When the signaling timer wins instead, the context
			// stays active, the handler reports a timeout and the test fails.
			decisions := make(chan bool, 4)
			var endOnce sync.Once
			env.App.Plane.SetAfterSignalingDecision(func(answered, timely bool) {
				// The settle round trip below calls the hook again; only the
				// first decision, for the abandoned request, counts.
				endOnce.Do(func() {
					decisions <- answered && timely
					if answered && timely {
						close(answerReady)
					}
				})
			})
			t.Cleanup(func() { env.App.Plane.SetAfterSignalingDecision(nil) })
			handlerErrors := make(chan error, 1)
			svc := env.App.Service
			interceptors := svc.Interceptors(&api.Authenticator{Service: svc}, config.ClientAddressDirect)
			interceptors = append(interceptors, connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc {
				return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
					ctx, end := context.WithCancelCause(ctx)
					defer end(nil)
					resp, err := next(endOnAnswerContext{Context: ctx, answerReady: answerReady, end: end, cause: tc.cause}, req)
					handlerErrors <- err
					return resp, err
				}
			}))
			_, handler := ownsandv1connect.NewDataPathServiceHandler(api.DataPathHandler{DataPlane: env.App.Plane}, connect.WithInterceptors(interceptors...))
			server := httptest.NewServer(handler)
			t.Cleanup(server.Close)

			client := ownsandv1connect.NewDataPathServiceClient(server.Client(), server.URL)
			req := openSessionRequest(org.ID, sandboxID)
			req.Header().Set("Authorization", "Bearer "+org.APIKey)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			type result struct {
				resp *connect.Response[ownsandv1.OpenSessionResponse]
				err  error
			}
			results := make(chan result, 1)
			go func() {
				resp, err := client.OpenSession(ctx, req)
				results <- result{resp: resp, err: err}
			}()

			offer := agent.WaitFor("offer", isOffer).GetSignaling().GetOffer()
			sessionID := offer.GetSessionId()
			if tc.revokeFirst {
				revokeKey(t, org)
				agent.WaitFor("revocation by the event", func(e *ownsandv1.AgentEnvelope) bool {
					return e.GetSessionRevocation().GetSessionId() == sessionID
				})
			}
			sendSignalingAnswer(agent, sessionID)

			got := <-results
			select {
			case timelyAnswer := <-decisions:
				if !timelyAnswer {
					t.Fatal("OpenSession did not select a timely answer")
				}
			default:
				t.Fatal("OpenSession did not decide between the answer and the timeout")
			}
			if got.resp != nil || connect.CodeOf(got.err) != tc.code {
				t.Fatalf("OpenSession returned a response: %t, error: %v, want %v", got.resp != nil, got.err, tc.code)
			}
			select {
			case err := <-handlerErrors:
				if !errors.Is(err, tc.cause) {
					t.Fatalf("handler error = %v, want %v", err, tc.cause)
				}
			default:
				t.Fatal("OpenSession did not reach the handler")
			}

			want := 1
			if tc.revokeFirst {
				// The answer arrived after the event removed the session, and
				// the agent can have reserved it after the event's revocation,
				// so the answer is revoked too.
				want = 2
				testenv.Eventually(t, "revocation of the late answer", func() bool { return len(revocationsOf(agent, sessionID)) == 2 })
				if n := env.App.Plane.OpenSessionCount(); n != 0 {
					t.Fatalf("tracked sessions = %d, want 0", n)
				}
			} else {
				requireAbandonedSessionRevoked(t, env, agent, sessionID)
			}
			requireRevocationCount(t, env, agent, org, sandboxID, handlers, sessionID, want)
		})
	}
}

// An agent channel that closes after OpenSession accepted the answer's
// timing, but before the final decision, fails the call with unavailable and
// names the channel. The channel closes before the hub unregisters it, so the
// final decision can run before or after the close listeners removed the
// session; the session is forgotten and no success is logged.
func TestOpenSessionChannelClosedBeforeFinalDecision(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		unregister bool
	}{
		{name: "closed"},
		{name: "unregistered", unregister: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			openSessionChannelClosedBeforeFinalDecision(t, tc.unregister)
		})
	}
}

func openSessionChannelClosedBeforeFinalDecision(t *testing.T, unregister bool) {
	t.Helper()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	conn := env.App.Service.Hub.Get(agent.Device.ID)
	if conn == nil {
		t.Fatal("the agent has no live channel")
	}
	var hooked atomic.Int32
	env.App.Plane.SetAfterSignalingDecision(func(answered, timely bool) {
		if !answered || !timely {
			return
		}
		// The earlier checks have passed. Close the channel, and in one case
		// also run the close listeners, which remove the session.
		hooked.Add(1)
		if unregister {
			env.App.Service.Hub.Unregister(conn)
			return
		}
		conn.Close(hub.ErrChannelClosed)
	})
	t.Cleanup(func() { env.App.Plane.SetAfterSignalingDecision(nil) })
	handlers := watchOpenSessionCompletions(env)

	resp, err := org.OwnerClient.DataPath.OpenSession(context.Background(), openSessionRequest(org.ID, sandboxID))
	if resp != nil || testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("OpenSession returned a response: %t, error: %v, want unavailable", resp != nil, err)
	}
	if !strings.Contains(err.Error(), "the agent channel closed") {
		t.Fatalf("OpenSession error = %v, want the closed channel message", err)
	}
	if n := hooked.Load(); n != 1 {
		t.Fatalf("the decision hook closed the channel %d times, want 1", n)
	}
	offer := agent.WaitFor("offer", isOffer).GetSignaling().GetOffer()
	handlers.wait(t, offer.GetSessionId())
	if n := env.App.Plane.OpenSessionCount(); n != 0 {
		t.Fatalf("tracked sessions = %d, want 0", n)
	}
	if strings.Contains(env.Logs.String(), "data_path_session_opened") {
		t.Fatal("OpenSession logged a successful open for a closed channel")
	}
	// The agent ends its sessions with the channel, so no revocation is owed.
	if n := env.App.Plane.PendingRevocations(); n != 0 {
		t.Fatalf("pending revocations = %d, want 0", n)
	}
}

// An OpenSession whose agent does not answer within the signaling wait
// revokes the session as well.
func TestOpenSessionSignalingTimeoutRevokesSession(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, shortSignaling(50*time.Millisecond))
	org, agent, sandboxID := runningSandbox(t, env)
	agent.SetAckRevocations(false)
	silentAgent(agent)
	_, err := env.Clients(org.APIKey).DataPath.OpenSession(context.Background(), openSessionRequest(org.ID, sandboxID))
	if testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("OpenSession error: %v, want unavailable", err)
	}
	offer := agent.WaitFor("offer", isOffer).GetSignaling().GetOffer()
	requireAbandonedSessionRevoked(t, env, agent, offer.GetSessionId())
	requireAbandonCause(t, env, offer.GetSessionId(), "signaling_timeout")
}

func TestOpenSessionAnswerWhileCommandResultIsBlocked(t *testing.T) {
	t.Parallel()
	env := testenv.New(t, shortSignaling(2*time.Second))
	org, agent, sandboxID := runningSandbox(t, env)
	silentAgent(agent)
	agent.SetOnCommand(func(*testenv.FakeAgent, *ownsandv1.AgentCommand) *ownsandv1.AgentCommandResult { return nil })
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	created, err := org.OwnerClient.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	otherID := created.Msg.GetSandbox().GetSandboxId()
	command := agent.WaitFor("create of the unrelated sandbox", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetCommand().GetCreateSandbox().GetSandboxId() == otherID
	}).GetCommand()
	tx := holdFixtureLock(t, env.DB.Pool, "SELECT 1 FROM sandboxes WHERE sandbox_id = $1 FOR UPDATE", otherID)
	result := agent.DefaultAnswer(command)
	result.CommandId = command.GetCommandId()
	agent.Send(&ownsandv1.AgentEnvelope{Message: &ownsandv1.AgentEnvelope_CommandResult{CommandResult: result}})
	waitForLockWaiter(t, env, "WHERE s.sandbox_id = $1 AND s.device_id = $2 FOR UPDATE OF s")

	deadlines := make(chan time.Time, 1)
	resume := make(chan struct{})
	var paused atomic.Bool
	env.App.Plane.SetBeforeSignalingWait(func(ctx context.Context, deadline time.Time) {
		if paused.CompareAndSwap(false, true) {
			deadlines <- deadline
			select {
			case <-resume:
			case <-ctx.Done():
			}
		}
	})
	// receipts carries the server's own receipt time of each answer, so
	// timeliness is judged by the clock reading the server used and not by
	// when this goroutine happens to run.
	var receiptsMu sync.Mutex
	receipts := map[string]time.Time{}
	env.App.Plane.SetAfterSignalingReceipt(func(sessionID string, receivedAt time.Time) {
		receiptsMu.Lock()
		defer receiptsMu.Unlock()
		receipts[sessionID] = receivedAt
	})
	type openResult struct {
		response *connect.Response[ownsandv1.OpenSessionResponse]
		err      error
	}
	open := func() <-chan openResult {
		result := make(chan openResult, 1)
		go func() {
			resp, err := org.OwnerClient.DataPath.OpenSession(ctx, openSessionRequest(org.ID, sandboxID))
			result <- openResult{resp, err}
		}()
		return result
	}
	requireAnswer := func(result <-chan openResult, sessionID string) {
		t.Helper()
		select {
		case got := <-result:
			if got.err != nil || got.response.Msg.GetSessionId() != sessionID || got.response.Msg.GetSdpAnswer() != "v=0" {
				t.Fatalf("OpenSession for %s: response %v, error %v", sessionID, got.response, got.err)
			}
		case <-ctx.Done():
			t.Fatal("OpenSession did not finish")
		}
	}
	opened := open()
	offer := agent.WaitFor("offer for the running sandbox", isOffer).GetSignaling().GetOffer()
	var deadline time.Time
	select {
	case deadline = <-deadlines:
	case <-ctx.Done():
		t.Fatal("OpenSession did not start its signaling timer")
	}
	sessionID := offer.GetSessionId()
	sendSignalingAnswer(agent, sessionID)
	// The reader sees the first answer before the probe answer. A successful
	// probe before the first deadline confirms that the reader reached both
	// answers while the command result was still blocked.
	probe := open()
	probeOffer := agent.WaitFor("probe offer", func(e *ownsandv1.AgentEnvelope) bool {
		return isOffer(e) && e.GetSignaling().GetOffer().GetSessionId() != sessionID
	}).GetSignaling().GetOffer()
	sendSignalingAnswer(agent, probeOffer.GetSessionId())
	requireAnswer(probe, probeOffer.GetSessionId())
	// Both answers were received while the result was blocked. Judge the
	// first by the receipt time the server recorded for it.
	receiptsMu.Lock()
	firstReceipt, ok := receipts[sessionID]
	receiptsMu.Unlock()
	if !ok {
		t.Fatal("the server did not record receipt of the first answer")
	}
	if !firstReceipt.Before(deadline) {
		t.Fatalf("the first answer was received at %v, not before its deadline %v", firstReceipt, deadline)
	}
	const sequence = 43
	agent.Heartbeat(sequence)
	// Keep the result blocked through the deadline. The later heartbeat
	// must still depend on ordered dispatch.
	time.Sleep(time.Until(deadline))
	for _, env := range agent.Received() {
		if env.GetHeartbeatAck().GetSequence() == sequence {
			t.Fatal("the heartbeat was acknowledged while command result dispatch was blocked")
		}
	}
	finishFixtureLock(t, "roll back", tx.Rollback)
	close(resume)
	requireAnswer(opened, sessionID)
	waitHeartbeatAck(agent, sequence)
	waitState(t, org.OwnerClient, org.ID, otherID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
}

// answerReceiptTimely reports whether the server received an answer before the
// signaling deadline. The server judges an answer by its receipt time with a
// strict Before, so a receipt equal to the deadline is late. A missing receipt
// is an error: the test cannot judge timeliness without the server's reading.
func answerReceiptTimely(receivedAt time.Time, recorded bool, deadline time.Time) (bool, error) {
	if !recorded {
		return false, errors.New("the server did not record receipt of the original answer")
	}
	return receivedAt.Before(deadline), nil
}

func TestOpenSessionAnswerDeadline(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		late    bool
		cancel  bool
		replace bool
		code    connect.Code
	}{
		{name: "timely_answer_consumed_late"},
		{name: "late_answer", late: true, code: connect.CodeUnavailable},
		{name: "canceled_with_timely_answer", cancel: true, code: connect.CodeCanceled},
		{name: "replaced_channel_with_timely_answer", replace: true, code: connect.CodeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := testenv.New(t)
			org, agent, sandboxID := runningSandbox(t, env)
			agent.SetAckRevocations(false)
			silentAgent(agent)
			handlers := watchOpenSessionCompletions(env)

			deadlines := make(chan time.Time, 1)
			resume := make(chan struct{})
			env.App.Plane.SetBeforeSignalingWait(func(ctx context.Context, deadline time.Time) {
				deadlines <- deadline
				select {
				case <-resume:
				case <-ctx.Done():
				}
			})

			// receipts holds the server's own receipt time of the original
			// answer, so timeliness is judged by the clock reading the server
			// used and not by when this goroutine observes the heartbeat
			// acknowledgment. Only the first receipt of a session counts: a
			// replacement agent answers the same session later.
			var receiptsMu sync.Mutex
			receipts := map[string]time.Time{}
			env.App.Plane.SetAfterSignalingReceipt(func(sessionID string, receivedAt time.Time) {
				receiptsMu.Lock()
				defer receiptsMu.Unlock()
				if _, ok := receipts[sessionID]; !ok {
					receipts[sessionID] = receivedAt
				}
			})

			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			type result struct {
				resp *connect.Response[ownsandv1.OpenSessionResponse]
				err  error
			}
			results := make(chan result, 1)
			go func() {
				resp, err := env.Clients(org.APIKey).DataPath.OpenSession(ctx, openSessionRequest(org.ID, sandboxID))
				results <- result{resp: resp, err: err}
			}()

			offer := agent.WaitFor("offer", isOffer).GetSignaling().GetOffer()
			var deadline time.Time
			select {
			case deadline = <-deadlines:
			case <-ctx.Done():
				t.Fatalf("OpenSession did not start its signaling timer: %v", ctx.Err())
			}
			if tc.late {
				time.Sleep(time.Until(deadline))
			}
			sessionID := offer.GetSessionId()
			sendSignalingAnswer(agent, sessionID)
			// The server reads the answer before the heartbeat, whose
			// acknowledgment confirms that the answer reached the waiter.
			const sequence = 42
			agent.Heartbeat(sequence)
			waitHeartbeatAck(agent, sequence)
			if !tc.late {
				// Read the receipt before any replacement agent starts.
				receiptsMu.Lock()
				receivedAt, recorded := receipts[sessionID]
				receiptsMu.Unlock()
				timely, err := answerReceiptTimely(receivedAt, recorded, deadline)
				if err != nil {
					t.Fatal(err)
				}
				if !timely {
					t.Fatalf("the timely answer was received at %v, not before its deadline %v", receivedAt, deadline)
				}
			}
			if tc.replace {
				replacement := env.NewFakeAgent(agent.Device)
				replacement.Connect()
				sendSignalingAnswer(replacement, sessionID)
				replacement.Heartbeat(sequence)
				waitHeartbeatAck(replacement, sequence)
				close(resume)
			} else if tc.cancel {
				cancel()
			} else {
				// Let the timer expire before resuming the handler so both
				// select cases are ready.
				time.Sleep(time.Until(deadline) + time.Millisecond)
				close(resume)
			}

			got := <-results
			if tc.code != 0 {
				if got.resp != nil || connect.CodeOf(got.err) != tc.code {
					t.Fatalf("OpenSession response: %v, error: %v, want %v", got.resp, got.err, tc.code)
				}
				if tc.late && got.err.Error() != "unavailable: the agent did not answer the offer" {
					t.Fatalf("OpenSession error: %v, want signaling timeout", got.err)
				}
				if tc.replace {
					if got.err.Error() != "unavailable: the agent channel closed" {
						t.Fatalf("OpenSession error: %v, want channel closed", got.err)
					}
					testenv.Eventually(t, "old session removed", func() bool { return env.App.Plane.OpenSessionCount() == 0 })
					return
				}
				requireAbandonedSessionRevoked(t, env, agent, sessionID)
				if tc.cancel {
					requireAbandonCause(t, env, sessionID, "request_canceled")
				}
				if tc.late {
					requireAbandonCause(t, env, sessionID, "signaling_timeout")
				}
				// The settle round trip opens another session, which must not
				// block on the single-use deadline channel.
				env.App.Plane.SetBeforeSignalingWait(nil)
				requireRevocationCount(t, env, agent, org, sandboxID, handlers, sessionID, 1)
				return
			}
			if got.err != nil || got.resp.Msg.GetSessionId() != sessionID || got.resp.Msg.GetSdpAnswer() != "v=0" {
				t.Fatalf("OpenSession response: %v, error: %v, want timely answer", got.resp, got.err)
			}
			if n := env.App.Plane.OpenSessionCount(); n != 1 {
				t.Fatalf("tracked sessions = %d, want 1", n)
			}
		})
	}
}

// The control cases send no revocation: a successful open keeps its session,
// and an agent error answer, a channel that closes while the offer waits and a
// failure before the offer is dispatched have nothing to revoke.
func TestOpenSessionEndsWithoutRevocation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	key := env.Clients(org.APIKey)
	ctx := context.Background()

	resp, err := key.DataPath.OpenSession(ctx, openSessionRequest(org.ID, sandboxID))
	if err != nil {
		t.Fatal(err)
	}
	opened := resp.Msg.GetSessionId()

	agent.SetOnOffer(func(o *ownsandv1.SignalingOffer) *ownsandv1.SignalingAnswer {
		return &ownsandv1.SignalingAnswer{SessionId: o.GetSessionId(), Error: &ownsandv1.ErrorDetail{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "too many sessions"}}
	})
	if _, err := key.DataPath.OpenSession(ctx, openSessionRequest(org.ID, sandboxID)); testenv.Code(err) != connect.CodeResourceExhausted {
		t.Fatalf("agent error answer: %v", err)
	}
	settleChannel(t, env, agent, org, sandboxID)
	if n := len(revocationsOf(agent, opened)); n != 0 {
		t.Fatalf("a successful open was revoked %d times", n)
	}
	for _, e := range agent.Received() {
		if e.GetSessionRevocation() != nil {
			t.Fatalf("unexpected revocation %v", e.GetSessionRevocation())
		}
	}
	// The opened session and the settle session are tracked; the failed one
	// is not.
	if n := env.App.Plane.OpenSessionCount(); n != 2 {
		t.Fatalf("tracked sessions = %d, want 2", n)
	}
	if n := env.App.Plane.PendingRevocations(); n != 0 {
		t.Fatalf("pending revocations = %d, want 0", n)
	}

	// A channel that closes while the offer waits needs no revocation: the
	// agent ends its sessions with the channel.
	agent.SetOnOffer(func(*ownsandv1.SignalingOffer) *ownsandv1.SignalingAnswer {
		agent.Close()
		return nil
	})
	if _, err := key.DataPath.OpenSession(ctx, openSessionRequest(org.ID, sandboxID)); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("closed channel: %v, want unavailable", err)
	}
	if n := env.App.Plane.PendingRevocations(); n != 0 {
		t.Fatalf("pending revocations after a channel close = %d, want 0", n)
	}
	for _, e := range agent.Received() {
		if e.GetSessionRevocation() != nil {
			t.Fatalf("unexpected revocation after a channel close: %v", e.GetSessionRevocation())
		}
	}
}

// A session that a revocation event already removed was revoked by the event
// handler, so canceling its OpenSession later sends no second revocation.
func TestOpenSessionCancelAfterRevocationEventSendsNoSecondRevocation(t *testing.T) {
	t.Parallel()
	env := testenv.New(t)
	org, agent, sandboxID := runningSandbox(t, env)
	silentAgent(agent)
	handlers := watchOpenSessionCompletions(env)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errs := make(chan error, 1)
	go func() {
		_, err := env.Clients(org.APIKey).DataPath.OpenSession(ctx, openSessionRequest(org.ID, sandboxID))
		errs <- err
	}()
	offer := agent.WaitFor("offer", isOffer).GetSignaling().GetOffer()
	if _, err := org.OwnerClient.APIKey.RevokeApiKey(ctx, connect.NewRequest(&ownsandv1.RevokeApiKeyRequest{OrganizationId: org.ID, ApiKeyId: org.APIKeyID})); err != nil {
		t.Fatal(err)
	}
	agent.WaitFor("revocation by the event", func(e *ownsandv1.AgentEnvelope) bool {
		return e.GetSessionRevocation().GetSessionId() == offer.GetSessionId()
	})
	cancel()
	<-errs
	// The API key is revoked, so the round trip uses the owner.
	requireRevocationCount(t, env, agent, org, sandboxID, handlers, offer.GetSessionId(), 1)
}
