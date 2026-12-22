// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex"
	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex/codexfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/app"
	"github.com/delinoio/mono/servers/sandrun-api/internal/layers"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
)

const (
	codexEnvKey = "sk-proj-codex-environment-key-0123"
	codexAPIKey = "sk-proj-codex-application-key-4567"
	// The webhook secret: whsec_ and base64 of 32 bytes.
	codexWebhookSecret = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw+sKt9nqXC6E="
)

type codexWorld struct {
	*agentWorld
	openai        *codexfake.Fake
	sender        *codexfake.Sender
	integrationID string
	profileID     string
}

// newCodexWorld wires the Codex adapter with the guest OSes of the
// adapter's scripts, which the interim rule does not verify yet.
func newCodexWorld(t *testing.T, guest sandrunv1.GuestOs, opts ...testenv.Option) *codexWorld {
	t.Helper()
	return newCodexWorldWithTiming(t, guest, fastAgentTiming(), opts...)
}

func newCodexWorldWithTiming(t *testing.T, guest sandrunv1.GuestOs, timing agent.Timing, opts ...testenv.Option) *codexWorld {
	t.Helper()
	fake := codexfake.New(t, codexAPIKey)
	w := newAgentWorld(t, layers.Options{
		Codex: codex.Options{BaseURL: fake.Server.URL}, AgentTiming: timing,
		CodexGuestOSes: []sandrunv1.GuestOs{sandrunv1.GuestOs_GUEST_OS_LINUX, sandrunv1.GuestOs_GUEST_OS_MACOS},
	}, opts...)
	cw := &codexWorld{agentWorld: w, openai: fake}
	cw.integrationID = w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX, Name: "codex",
		Settings: &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodex{OpenaiCodex: &sandrunv1.OpenAiCodexSettings{}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodexCredentials{OpenaiCodexCredentials: &sandrunv1.OpenAiCodexCredentials{
			EnvironmentKey: codexEnvKey, WebhookSecret: codexWebhookSecret, ApiKey: codexAPIKey}},
	})
	cw.profileID = w.createProfile(t, agentProfileProto("codex-agents", cw.integrationID, guest, 5*time.Minute))
	cw.sender = &codexfake.Sender{URL: w.env.Server.URL + "/webhooks/openai/" + cw.integrationID, Secret: codexWebhookSecret, Now: w.env.Clock.Now,
		Client: w.env.Server.Client()}
	return cw
}

// asyncDelivery is a webhook delivery that a worker goroutine sends. The worker
// never calls t.Fatal: it returns the HTTP status or the fixture error on
// result, and also on errs when the delivery failed, so a test goroutine that
// waits for a lock the delivery never reached can select on errs.
type asyncDelivery struct {
	result chan deliveryResult
	errs   chan error
}

type deliveryResult struct {
	status int
	err    error
}

// startDelivery sends d from a goroutine that deliveries joins. The test
// context ends a delivery that is still waiting when the test returns.
func startDelivery(t *testing.T, deliveries *sync.WaitGroup, sender *codexfake.Sender, d codexfake.Delivery) *asyncDelivery {
	a := &asyncDelivery{result: make(chan deliveryResult, 1), errs: make(chan error, 1)}
	ctx := t.Context()
	deliveries.Go(func() {
		defer close(a.result)
		status, err := sender.SendErr(ctx, d)
		if err != nil {
			a.errs <- err
		}
		a.result <- deliveryResult{status: status, err: err}
	})
	return a
}

// status waits for the delivery and returns its HTTP status. A delivery error
// fails the test with the original error.
func (a *asyncDelivery) status(t *testing.T, description string) int {
	t.Helper()
	r := directAdmissionResult(t, a.result, description, a.errs)
	if r.err != nil {
		t.Fatalf("%s failed: %v", description, r.err)
	}
	return r.status
}

func (w *codexWorld) deliver(t *testing.T, id string, body []byte) int {
	t.Helper()
	return w.sender.Send(t, codexfake.Delivery{ID: id, Body: body})
}

func newCodexWebhookWorld(t *testing.T, opts ...testenv.Option) *codexWorld {
	t.Helper()
	timing := fastAgentTiming()
	// Keep background session lookups out of the webhook read counts.
	timing.PollInterval = time.Hour
	return newCodexWorldWithTiming(t, sandrunv1.GuestOs_GUEST_OS_LINUX, timing, opts...)
}

func (w *codexWorld) expectDelivery(t *testing.T, id string, body []byte, wantCode int, wantResult webhook.Result) {
	t.Helper()
	w.assertDelivery(t, id, w.deliver(t, id, body), wantCode, wantResult)
}

func (w *codexWorld) assertDelivery(t *testing.T, id string, code, wantCode int, wantResult webhook.Result) {
	t.Helper()
	seen, err := webhook.Seen(t.Context(), w.env.DB.Pool, webhook.SenderOpenAI, id)
	if err != nil {
		t.Fatal(err)
	}
	var deliveryLog string
	for line := range strings.Lines(w.env.Logs.String()) {
		if strings.Contains(line, `"msg":"openai_webhook_delivery"`) && strings.Contains(line, `"delivery_id":"`+id+`"`) {
			deliveryLog = line
		}
	}
	wantSeen := wantCode == http.StatusOK
	t.Logf("delivery %s: HTTP %d, recorded=%t, expected result %s", id, code, seen, wantResult)
	if code != wantCode || seen != wantSeen || !strings.Contains(deliveryLog, `"result":"`+string(wantResult)+`"`) {
		t.Fatalf("want HTTP %d, recorded=%t, result %s. Delivery log: %s", wantCode, wantSeen, wantResult, deliveryLog)
	}
}

func TestCodexAdmissionDuringOwnSandUnlink(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"removing", "removed", "replaced"} {
		t.Run(change, func(t *testing.T) {
			// Admission holds one application connection at its lock wait
			// while the link change needs another.
			w := newCodexWebhookWorld(t, testenv.WithPoolCapacityAtLeast(t, 2))
			w.env.StopBackground()
			const sessionID, environmentID = "sess_unlink", "ccarenv_unlink"
			const deliveryID = "wh_unlink"
			w.openai.AddSession(sessionID, environmentID)
			body := codexfake.ActionRequired(sessionID)

			var deliveries sync.WaitGroup
			t.Cleanup(deliveries.Wait)
			// The webhook takes this advisory lock after reading the link and
			// before it locks the organization or creates demand.
			holder := holdTxOn(t, directAdmissionSession(t, w.env.DB).Begin, `SELECT pg_advisory_xact_lock(
				hashtextextended('sandrun.direct-demand:' || $1::uuid::text || ':' || $2::smallint::text || ':' || $3::text, 0))`,
				w.org.ID, int16(sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX), sessionID)
			sender := *w.sender
			client := *sender.Client
			client.Timeout = 3 * lockWaitTimeout
			sender.Client = &client
			done := startDelivery(t, &deliveries, &sender, codexfake.Delivery{ID: deliveryID, Body: body})
			waitForLockWaiterOrError(t, w.env, lockWait{blockerPID: holder.pid, query: "SELECT pg_advisory_xact_lock("}, done.errs)

			ctx, cancel := context.WithTimeout(t.Context(), lockWaitTimeout)
			defer cancel()
			if change == "removing" {
				claim, err := w.l.Links.ClaimRemoval(ctx, w.org.ID, nil)
				if err != nil || !claim.HasLink() {
					t.Fatalf("claim removal: has link = %t, error = %v", claim.HasLink(), err)
				}
				defer w.l.Links.ReleaseRemoval(context.WithoutCancel(ctx), claim)
			} else {
				client := w.env.User(w.org.Admin).OwnSandLink
				if _, err := client.RemoveOwnSandLink(ctx, connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID})); err != nil {
					t.Fatal(err)
				}
			}
			if change == "replaced" {
				if _, err := w.setLink(w.org.Admin, w.osOrg, ownsandKey('a')); err != nil {
					t.Fatal(err)
				}
			}
			holder.commit()
			w.assertDelivery(t, deliveryID, done.status(t, "paused Codex delivery"), http.StatusOK, webhook.ResultIgnored)
			w.assertNoRequestsOrClaims(t)

			if change == "replaced" {
				reads := w.openai.Reads()
				w.expectDelivery(t, deliveryID, body, http.StatusOK, webhook.ResultDuplicate)
				if got := w.openai.Reads(); got != reads {
					t.Fatalf("session reads after replay = %d, want %d", got, reads)
				}
				w.assertNoRequestsOrClaims(t)
				w.expectDelivery(t, "wh_active_link", body, http.StatusOK, webhook.ResultProcessed)
				requireDirectAdmissionRows(t, directAdmissionSession(t, w.env.DB), w.agentWorld, 1, 0)
			}
		})
	}
}

func TestOwnSandUnlinkWaitsForCodexAdmission(t *testing.T) {
	t.Parallel()
	// Admission pauses at commit while the unlink RPC needs another
	// application connection.
	w := newCodexWebhookWorld(t, testenv.WithPoolCapacityAtLeast(t, 2))
	w.env.StopBackground()
	const environmentID = "ccarenv_unlink"
	w.openai.AddSession(concurrentDemandID, environmentID)

	var deliveries sync.WaitGroup
	t.Cleanup(deliveries.Wait)
	barrier := holdDirectAdmission(t, w.env.DB)
	sender := *w.sender
	client := *sender.Client
	client.Timeout = 3 * lockWaitTimeout
	sender.Client = &client
	delivery := startDelivery(t, &deliveries, &sender, codexfake.Delivery{ID: "wh_before_unlink", Body: codexfake.ActionRequired(concurrentDemandID)})
	admissionPID := waitForLockWaiterOrError(t, w.env, lockWait{blockerPID: barrier.pid, query: "commit"}, delivery.errs)

	ctx, cancel := context.WithTimeout(t.Context(), 3*lockWaitTimeout)
	defer cancel()
	unlink := make(chan error, 1)
	go func() {
		_, err := w.env.User(w.org.Admin).OwnSandLink.RemoveOwnSandLink(ctx,
			connect.NewRequest(&sandrunv1.RemoveOwnSandLinkRequest{OrganizationId: w.org.ID}))
		unlink <- err
	}()
	waitForLockWaiterOrError(t, w.env, lockWait{blockerPID: admissionPID, query: "FROM ownsand_links WHERE organization_id = $1 FOR UPDATE"}, delivery.errs)
	barrier.commit()

	w.assertDelivery(t, "wh_before_unlink", delivery.status(t, "Codex admission"), http.StatusOK, webhook.ResultProcessed)
	if err := directAdmissionResult(t, unlink, "OwnSand unlink", nil); err != nil {
		t.Fatal(err)
	}
	req := w.requestBySource(t, concurrentDemandID+":"+environmentID)
	if got := req.GetState(); got != sandrunv1.RequestState_REQUEST_STATE_CANCELED {
		t.Fatalf("request state after unlink = %v, want CANCELED", got)
	}
}

func TestCreateDirectDuringProfileChange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, change string
		args         []any
	}{
		{"deleted", "DELETE FROM runner_profiles WHERE runner_profile_id = $1", nil},
		{"integration changed", "UPDATE runner_profiles SET agent_integration_id = NULL WHERE runner_profile_id = $1", nil},
		{"kind changed", "UPDATE runner_profiles SET workload_kind = $2 WHERE runner_profile_id = $1", []any{int16(sandrunv1.WorkloadKind_WORKLOAD_KIND_GITHUB_JOB)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newCodexWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			ctx, cancel := context.WithTimeout(t.Context(), 2*lockWaitTimeout)
			defer cancel()
			in, err := w.l.Integrations.Get(ctx, w.env.DB.Pool, w.org.ID, w.integrationID)
			if err != nil {
				t.Fatal(err)
			}
			lk, ok, err := w.l.Links.Get(ctx, w.env.DB.Pool, w.org.ID)
			if err != nil || !ok {
				t.Fatalf("load OwnSand link: found = %t, error = %v", ok, err)
			}
			args := append([]any{w.profileID}, tc.args...)
			holder := holdTxOutsidePool(t, w.env, tc.change, args...)
			waiterPID := make(chan int32, 1)
			done := make(chan error, 1)
			go func() {
				done <- w.env.DB.InTx(ctx, func(tx pgx.Tx) error {
					waiterPID <- int32(tx.Conn().PgConn().PID())
					_, _, err := w.l.Agents.CreateDirectTx(ctx, tx, w.l.Codex, in, agent.DirectDemand{
						VendorRequestID: "sess_profile_changed", RequiredLinkID: lk.LinkID,
					})
					return err
				})
			}()
			var pid int32
			select {
			case pid = <-waiterPID:
			case err := <-done:
				t.Fatalf("direct admission finished before its transaction started: %v", err)
			case <-ctx.Done():
				t.Fatalf("start direct admission transaction: %v", ctx.Err())
			}
			waitForLockWaiter(t, w.env, lockWait{blockerPID: holder.pid, waiterPID: pid,
				query: "SELECT 1 FROM runner_profiles WHERE organization_id = $1 AND runner_profile_id = $2 FOR SHARE"})
			holder.commit()
			if err := <-done; !errors.Is(err, agent.ErrNoProfile) {
				t.Fatalf("create direct: %v, want ErrNoProfile", err)
			}
			w.assertNoRequestsOrClaims(t)
		})
	}
}

// TestCodexSessionLifecycle: an environment_connection webhook makes SandRun
// read the session with the API key and queue a request keyed by the
// session and environment IDs; the runner gets only the environment key,
// creates the session workspace and starts `codex exec-server`; it becomes
// BUSY when the session no longer asks for a connection, and the executor
// exit ends the request. No webhook secret or API key reaches the guest,
// and no secret or body reaches the log.
func TestCodexSessionLifecycle(t *testing.T) {
	t.Parallel()
	w := newCodexWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	const remoteURL = "https://Relay.openai.test:443/v1/agents/%61pi?mode=connect"
	w.openai.AddSession("sess_1", "ccarenv_1")
	w.openai.Update("sess_1", func(s *codexfake.Session) { s.RemoteURL = remoteURL })
	body := codexfake.ActionRequired("sess_1")
	const pendingWithoutEnvironment = `{"id":"sess_1","status":"requires_action","required_actions":[{"type":"environment_connection","environment_id":"ccarenv_1"}]}`
	w.openai.Respond("sess_1", http.StatusOK, pendingWithoutEnvironment)
	if code := w.deliver(t, "wh_missing_environment", body); code != http.StatusOK {
		t.Fatalf("delivery without environment %d", code)
	}
	w.assertNoRequestsOrClaims(t)
	w.openai.Respond("sess_1", 0, "")
	if code := w.deliver(t, "wh_1", body); code != http.StatusOK {
		t.Fatalf("delivery %d", code)
	}
	req := w.requestBySource(t, "sess_1:ccarenv_1")
	// Startup polling can read the session during redelivery. The focused
	// webhook test checks that the handler skips the session read.
	w.expectDelivery(t, "wh_1", body, http.StatusOK, webhook.ResultDuplicate)
	// A new delivery of the same connection request while the request is
	// open creates no second request.
	if code := w.deliver(t, "wh_2", body); code != http.StatusOK {
		t.Fatalf("second delivery %d", code)
	}
	stays(t, "one request", func() bool { return len(w.requests(t)) == 1 })

	var runner *sandrunv1.Runner
	eventually(t, "runner waits for work", func() bool {
		r := w.request(t, req.GetRequestId())
		if r.GetRunnerId() == "" {
			return false
		}
		runner = w.runner(t, r.GetRunnerId())
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	sandboxID := runner.GetOwnsandSandboxId()
	dir := agent.RunnerDir(sandrunv1.GuestOs_GUEST_OS_LINUX, runner.GetRunnerId())
	files := w.fake.Files(w.osOrg, sandboxID)
	if len(files) != 1 || string(files[dir+"/"+agent.CredentialFile]) != codexEnvKey {
		t.Fatalf("guest files %q", files)
	}
	script := w.guest.startScript(sandboxID)
	for _, want := range []string{
		"CODEX_API_KEY=$(cat '" + dir + "/credential')",
		"exec 'codex' 'exec-server' '--remote' '" + remoteURL + "' '--environment-id' 'ccarenv_1' >>'" + dir + "/runner.log' 2>&1",
		`export PATH="$HOME/.local/bin:$PATH"`,
		`export PATH="$HOME/.local/share/sandrun/node-v` + codex.NodeVersion + `/bin:$PATH"`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("start script lacks %q:\n%s", want, script)
		}
	}
	all := w.guest.all()
	for _, want := range []string{
		"mkdir -p '/tmp/codex-workspace'",
		`npm install -g --include=optional "@openai/codex@` + codex.CodexVersion + `"`,
		"https://nodejs.org/dist/v" + codex.NodeVersion + "/$file",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("guest execs lack %q", want)
		}
	}
	for _, secret := range []string{codexEnvKey, codexAPIKey, codexWebhookSecret} {
		if strings.Contains(all, secret) {
			t.Fatal("an exec command or environment carries a Codex credential")
		}
	}
	for _, f := range w.fake.Files(w.osOrg, sandboxID) {
		if bytes.Contains(f, []byte(codexAPIKey)) || bytes.Contains(f, []byte(codexWebhookSecret)) {
			t.Fatal("a sandrun-only credential reached a guest file")
		}
	}
	in, err := w.l.Integrations.Get(t.Context(), w.env.DB.Pool, w.org.ID, w.integrationID)
	if err != nil {
		t.Fatal(err)
	}
	w.openai.AddSession("sess_connected", "ccarenv_connected")
	w.openai.Update("sess_connected", func(s *codexfake.Session) { s.NeedsConnection, s.Status = false, "in_progress" })
	claims := []*agent.Claim{
		{RequestID: req.GetRequestId(), VendorRequestID: "sess_1"},
		{RequestID: "connected_request", VendorRequestID: "sess_connected"},
	}
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		wantErr bool
	}{
		{"pending", 0, "", false},
		{"empty", http.StatusOK, "", true},
		{"whitespace", http.StatusOK, " \t\n", true},
		{"no-content", http.StatusNoContent, "", true},
		{"null", http.StatusOK, "null", true},
		{"empty-object", http.StatusOK, "{}", true},
		{"wrong-id", http.StatusOK, `{"id":"sess_other","status":"in_progress"}`, true},
		{"missing-status", http.StatusOK, `{"id":"sess_1"}`, true},
		{"blank-status", http.StatusOK, `{"id":"sess_1","status":" "}`, true},
		{"pending-without-environment", http.StatusOK, pendingWithoutEnvironment, false},
		{"pending-without-remote", http.StatusOK, `{"id":"sess_1","status":"requires_action","required_actions":[{"type":"environment_connection","environment_id":"ccarenv_1"}],"environment":{"type":"self_hosted","id":"ccarenv_1"}}`, false},
		{"failed", http.StatusOK, `{"id":"sess_1","status":"failed"}`, false},
		{"not-found", http.StatusNotFound, "", false},
	} {
		if !t.Run(tc.name, func(t *testing.T) {
			w.openai.Respond("sess_1", tc.status, tc.body)
			w.l.Agents.Poll(t.Context())
			requestState := w.request(t, req.GetRequestId()).GetState()
			runnerState := w.runner(t, runner.GetRunnerId()).GetState()
			if requestState != sandrunv1.RequestState_REQUEST_STATE_STARTING || runnerState != sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK {
				t.Fatalf("request %s, runner %s, want STARTING and WAITING_FOR_WORK", requestState, runnerState)
			}
			var confirmed []string
			err := w.l.Codex.CheckStarted(t.Context(), in, claims, func(id string) { confirmed = append(confirmed, id) })
			if len(confirmed) != 1 || confirmed[0] != "connected_request" {
				t.Fatalf("confirmed %v, want only connected_request", confirmed)
			}
			if (err != nil) != tc.wantErr || (err != nil && !strings.Contains(err.Error(), req.GetRequestId())) {
				t.Fatalf("startup error = %v, want error for the pending claim = %t", err, tc.wantErr)
			}
		}) {
			return
		}
	}
	w.openai.Respond("sess_1", 0, "")
	w.openai.Update("sess_1", func(s *codexfake.Session) { s.NeedsConnection, s.Status = false, "in_progress" })
	w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_BUSY)
	w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if err := w.guest.exitProgram(sandboxID, 0); err != nil {
		t.Fatalf("exit the program: %v", err)
	}
	r := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_ENDED)
	if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_COMPLETED {
		t.Fatalf("end reason %v", r.GetEndReason())
	}
	w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_DELETED)

	// A later connection request of the same session is new demand.
	w.openai.Update("sess_1", func(s *codexfake.Session) { s.NeedsConnection, s.Status = true, "requires_action" })
	if code := w.deliver(t, "wh_3", body); code != http.StatusOK {
		t.Fatalf("third delivery %d", code)
	}
	w.requestBySource(t, "sess_1:ccarenv_1#2")

	logs := w.env.Logs.String()
	for _, secret := range []string{codexEnvKey, codexAPIKey, codexWebhookSecret, `"required_action"`} {
		if strings.Contains(logs, secret) {
			t.Fatalf("the log contains %q", secret)
		}
	}
}

func TestCodexIgnoresInvalidRemote(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		url  string
	}{
		{"hostless", "https:///executor"},
		{"malformed host", "https://[::1/executor"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newCodexWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
			w.openai.AddSession("sess_invalid_remote", "ccarenv_invalid_remote")
			w.openai.Update("sess_invalid_remote", func(s *codexfake.Session) { s.RemoteURL = tc.url })

			const deliveryID = "wh_invalid_remote"
			if code := w.deliver(t, deliveryID, codexfake.ActionRequired("sess_invalid_remote")); code != http.StatusOK {
				t.Fatalf("delivery status %d, want 200", code)
			}
			seen, err := webhook.Seen(t.Context(), w.env.DB.Pool, webhook.SenderOpenAI, deliveryID)
			if err != nil || !seen {
				t.Fatalf("delivery recorded = %t, error = %v", seen, err)
			}
			w.assertNoRequestsOrClaims(t)
			var runners int
			if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM runners WHERE organization_id = $1", w.org.ID).Scan(&runners); err != nil {
				t.Fatal(err)
			}
			if runners != 0 {
				t.Fatalf("%d runners, want none", runners)
			}
			logs := w.env.Logs.String()
			if !strings.Contains(logs, `"result":"ignored"`) || !strings.Contains(logs, `"detail":"invalid environment"`) {
				t.Fatal("delivery was not logged as ignored due to an invalid environment")
			}
		})
	}
}

// TestCodexWebhookSignature: a missing, wrong or stale signature gets 401
// and creates nothing; a delivery signed with any listed v1 signature is
// accepted; deliveries that SandRun does not act on are recorded as ignored.
func TestCodexWebhookSignature(t *testing.T) {
	t.Parallel()
	w := newCodexWorld(t, sandrunv1.GuestOs_GUEST_OS_MACOS)
	w.openai.AddSession("sess_sig", "ccarenv_sig")
	body := codexfake.ActionRequired("sess_sig")
	now := w.env.Clock.Now().Unix()
	for name, d := range map[string]codexfake.Delivery{
		"wrong signature":  {ID: "wh_bad", Body: body, Signature: "v1,AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="},
		"other version":    {ID: "wh_v2", Body: body, Signature: "v2,abc"},
		"stale timestamp":  {ID: "wh_old", Body: body, Timestamp: now - 301},
		"future timestamp": {ID: "wh_new", Body: body, Timestamp: now + 301},
	} {
		if code := w.sender.Send(t, d); code != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, code)
		}
	}
	// A body changed after signing.
	other := &codexfake.Sender{URL: w.sender.URL, Secret: "whsec_" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=", Now: w.env.Clock.Now, Client: w.env.Server.Client()}
	if code := other.Send(t, codexfake.Delivery{ID: "wh_key", Body: body}); code != http.StatusUnauthorized {
		t.Errorf("another secret: %d", code)
	}
	unknown := &codexfake.Sender{URL: w.env.Server.URL + "/webhooks/openai/019a0000-0000-7000-8000-000000000000", Secret: codexWebhookSecret,
		Now: w.env.Clock.Now, Client: w.env.Server.Client()}
	if code := unknown.Send(t, codexfake.Delivery{ID: "wh_unknown", Body: body}); code != http.StatusUnauthorized {
		t.Errorf("unknown integration: %d", code)
	}
	req, _ := http.NewRequest(http.MethodPost, w.sender.URL, bytes.NewReader(body))
	resp, err := w.env.Server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no headers: %d", resp.StatusCode)
	}
	if n := len(w.requests(t)); n != 0 || w.openai.Reads() != 0 {
		t.Fatalf("%d requests and %d session reads after invalid deliveries", n, w.openai.Reads())
	}
	// Within the tolerance, with a rotated secret listed first.
	if code := w.sender.Send(t, codexfake.Delivery{ID: "wh_ok", Body: body, Timestamp: now - 299, ExtraSignatures: []string{"v1,b2xkLXNlY3JldA=="}}); code != http.StatusOK {
		t.Fatalf("valid delivery %d", code)
	}
	w.requestBySource(t, "sess_sig:ccarenv_sig")
	// Other events and other actions are recorded and ignored.
	if code := w.deliver(t, "wh_idle", codexfake.Event("agent.session.idle", "sess_sig")); code != http.StatusOK {
		t.Fatalf("idle %d", code)
	}
	if code := w.deliver(t, "wh_fn", bytes.Replace(body, []byte("environment_connection"), []byte("function_call"), 1)); code != http.StatusOK {
		t.Fatalf("function_call %d", code)
	}
	// A signed body that does not parse.
	if code := w.deliver(t, "wh_json", []byte("{")); code != http.StatusBadRequest {
		t.Fatalf("bad JSON %d", code)
	}
	logs := w.env.Logs.String()
	if strings.Count(logs, `"result":"invalid_signature"`) < 7 || strings.Count(logs, `"result":"ignored"`) < 2 {
		t.Fatal("results are not logged")
	}
}

// TestCodexWebhookMissingDeliveryID: a delivery without a webhook-id (absent
// or empty) that carries a timestamp and a signature gets 400 and is counted
// as invalid_payload. A request without webhook headers, an unknown
// integration and a usable ID with a bad signature or a stale timestamp keep
// the 401. No rejected delivery reads the session or creates a delivery or
// request.
func TestCodexWebhookMissingDeliveryID(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader(sdkmetric.WithTemporalitySelector(func(sdkmetric.InstrumentKind) metricdata.Temporality {
		return metricdata.DeltaTemporality
	}))
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	w := newCodexWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, func(o *app.Options) { o.Metrics = provider })
	w.openai.AddSession("sess_missing_id", "ccarenv_missing_id")
	body := codexfake.ActionRequired("sess_missing_id")
	now := w.env.Clock.Now().Unix()
	timestamp := strconv.FormatInt(now, 10)
	key, err := webhook.StandardWebhookKey(codexWebhookSecret)
	if err != nil {
		t.Fatal(err)
	}
	// The signature is valid for the empty ID, so only the ID check can reject it.
	signature := "v1," + codex.Sign(key, "", timestamp, body)
	unknownURL := w.env.Server.URL + "/webhooks/openai/019a0000-0000-7000-8000-000000000000"
	// post sends the headers as given: a nil entry leaves the header out.
	post := func(url string, headers map[string]*string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		for name, value := range headers {
			if value != nil {
				req.Header[http.CanonicalHeaderKey(name)] = []string{*value}
			}
		}
		resp, err := w.env.Server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	str := func(v string) *string { return &v }
	for _, tc := range []struct {
		name    string
		url     string
		headers map[string]*string
		status  int
		result  webhook.Result
	}{
		{"absent id", w.sender.URL, map[string]*string{"webhook-timestamp": str(timestamp), "webhook-signature": str(signature)}, http.StatusBadRequest, webhook.ResultInvalidPayload},
		{"empty id", w.sender.URL, map[string]*string{"webhook-id": str(""), "webhook-timestamp": str(timestamp), "webhook-signature": str(signature)}, http.StatusBadRequest, webhook.ResultInvalidPayload},
		{"unknown integration without id", unknownURL, map[string]*string{"webhook-timestamp": str(timestamp), "webhook-signature": str(signature)}, http.StatusUnauthorized, webhook.ResultInvalidSignature},
		{"no webhook headers", w.sender.URL, nil, http.StatusUnauthorized, webhook.ResultInvalidSignature},
		{"id and timestamp without signature", w.sender.URL, map[string]*string{"webhook-id": str("wh_nosig"), "webhook-timestamp": str(timestamp)}, http.StatusUnauthorized, webhook.ResultInvalidSignature},
		{"absent id and signature", w.sender.URL, map[string]*string{"webhook-timestamp": str(timestamp)}, http.StatusUnauthorized, webhook.ResultInvalidSignature},
		{"usable id with bad signature", w.sender.URL, map[string]*string{"webhook-id": str("wh_badsig"), "webhook-timestamp": str(timestamp),
			"webhook-signature": str("v1,AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")}, http.StatusUnauthorized, webhook.ResultInvalidSignature},
		{"usable id with stale timestamp", w.sender.URL, map[string]*string{"webhook-id": str("wh_stale"), "webhook-timestamp": str(strconv.FormatInt(now-301, 10)),
			"webhook-signature": str("v1," + codex.Sign(key, "wh_stale", strconv.FormatInt(now-301, 10), body))}, http.StatusUnauthorized, webhook.ResultInvalidSignature},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := post(tc.url, tc.headers)
			var rm metricdata.ResourceMetrics
			if err := reader.Collect(t.Context(), &rm); err != nil {
				t.Fatal(err)
			}
			counts := map[string]int64{}
			for _, scope := range rm.ScopeMetrics {
				for _, m := range scope.Metrics {
					if m.Name != "sandrun_webhook_deliveries" {
						continue
					}
					for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
						sender, _ := point.Attributes.Value("sender")
						result, _ := point.Attributes.Value("result")
						if sender.AsString() == webhook.SenderOpenAI.Label() {
							counts[result.AsString()] += point.Value
						}
					}
				}
			}
			if status != tc.status || !maps.Equal(counts, map[string]int64{string(tc.result): 1}) {
				t.Fatalf("HTTP %d, OpenAI delivery counters %v; want HTTP %d, result %s", status, counts, tc.status, tc.result)
			}
			if n := len(w.requests(t)); n != 0 || w.openai.Reads() != 0 {
				t.Fatalf("%d requests and %d session reads after a rejected delivery", n, w.openai.Reads())
			}
			var deliveries int
			if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM webhook_deliveries WHERE sender = $1", int16(webhook.SenderOpenAI)).Scan(&deliveries); err != nil {
				t.Fatal(err)
			}
			if deliveries != 0 {
				t.Fatalf("%d delivery rows after a rejected delivery", deliveries)
			}
			var logged string
			for line := range strings.Lines(w.env.Logs.String()) {
				if strings.Contains(line, `"msg":"openai_webhook_delivery"`) {
					logged = line
				}
			}
			if !strings.Contains(logged, `"result":"`+string(tc.result)+`"`) || !strings.Contains(logged, `"status":`+strconv.Itoa(tc.status)) {
				t.Fatalf("last delivery log: %s", logged)
			}
		})
	}
}

func TestCodexAgentIntegrationWebhookCredential(t *testing.T) {
	t.Parallel()
	w := newCodexWebhookWorld(t)
	admin := w.env.User(w.org.Admin).Integration
	const literal = "fixture-literal-webhook-key"
	assertInvalid := func(err error) {
		t.Helper()
		const message = "invalid openai_codex_credentials.webhook_secret: whsec_ must be followed by a non-empty standard base64 value"
		var connectErr *connect.Error
		if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeInvalidArgument || connectErr.Message() != message {
			t.Fatalf("want invalid_argument for webhook_secret, got %v", err)
		}
	}
	create := func(secret string) error {
		_, err := admin.CreateAgentIntegration(t.Context(), connect.NewRequest(&sandrunv1.CreateAgentIntegrationRequest{
			OrganizationId: w.org.ID,
			Vendor:         sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX,
			Name:           "literal-codex",
			Settings:       &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodex{OpenaiCodex: &sandrunv1.OpenAiCodexSettings{}},
			Credentials: &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodexCredentials{OpenaiCodexCredentials: &sandrunv1.OpenAiCodexCredentials{
				EnvironmentKey: codexEnvKey, WebhookSecret: secret, ApiKey: codexAPIKey,
			}},
		}))
		return err
	}
	rotate := func(credentials *sandrunv1.OpenAiCodexCredentials) error {
		_, err := admin.UpdateAgentIntegration(t.Context(), connect.NewRequest(&sandrunv1.UpdateAgentIntegrationRequest{
			OrganizationId:     w.org.ID,
			AgentIntegrationId: w.integrationID,
			UpdateMask:         &fieldmaskpb.FieldMask{Paths: []string{"openai_codex_credentials"}},
			Credentials:        &sandrunv1.UpdateAgentIntegrationRequest_OpenaiCodexCredentials{OpenaiCodexCredentials: credentials},
		}))
		return err
	}
	for _, invalid := range []string{"whsec_", "whsec_invalid-encoding", "whsec_YQ", "whsec_YR=="} {
		assertInvalid(create(invalid))
		assertInvalid(rotate(&sandrunv1.OpenAiCodexCredentials{WebhookSecret: invalid, ApiKey: "rejected-api-key"}))
	}
	if got := countAudit(t, w.env, w.org.ID, sandrunv1.AuditAction_AUDIT_ACTION_AGENT_INTEGRATION_CREATED); got != 1 {
		t.Fatalf("create audit count = %d, want 1", got)
	}
	if got := countAudit(t, w.env, w.org.ID, sandrunv1.AuditAction_AUDIT_ACTION_AGENT_INTEGRATION_CREDENTIALS_REPLACED); got != 0 {
		t.Fatalf("rotation audit count = %d, want 0", got)
	}
	// The stub accepts only the original API key and returns 404 for this session.
	body := codexfake.ActionRequired("sess_missing")
	w.expectDelivery(t, "wh_after_rejected_rotation", body, http.StatusOK, webhook.ResultIgnored)
	if err := create(literal); err != nil {
		t.Fatalf("create with a literal secret: %v", err)
	}
	if err := rotate(&sandrunv1.OpenAiCodexCredentials{WebhookSecret: literal}); err != nil {
		t.Fatalf("rotate to a literal secret: %v", err)
	}
	if err := rotate(&sandrunv1.OpenAiCodexCredentials{EnvironmentKey: codexEnvKey}); err != nil {
		t.Fatalf("rotate with webhook secret omitted: %v", err)
	}
	w.sender.Secret = literal
	w.expectDelivery(t, "wh_after_literal_rotation", body, http.StatusOK, webhook.ResultIgnored)
	if err := rotate(&sandrunv1.OpenAiCodexCredentials{WebhookSecret: codexWebhookSecret}); err != nil {
		t.Fatalf("rotate to a prefixed secret: %v", err)
	}
	w.sender.Secret = codexWebhookSecret
	w.expectDelivery(t, "wh_after_prefixed_rotation", body, http.StatusOK, webhook.ResultIgnored)
	if got := w.openai.Reads(); got != 3 {
		t.Fatalf("Codex session reads = %d, want 3", got)
	}
}

func TestCodexWebhookCredentialLookup(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader(sdkmetric.WithTemporalitySelector(func(sdkmetric.InstrumentKind) metricdata.Temporality {
		return metricdata.DeltaTemporality
	}))
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := provider.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	w := newCodexWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX, func(o *app.Options) { o.Metrics = provider })
	w.openai.AddSession("sess_credential", "ccarenv_credential")
	body := codexfake.ActionRequired("sess_credential")
	credential := int16(sandrunv1.AgentCredential_AGENT_CREDENTIAL_WEBHOOK_SECRET)
	const updateKey = `UPDATE agent_integration_credentials SET key_id = $3
		WHERE agent_integration_id = $1 AND credential = $2`
	for _, tc := range []struct {
		name, deliveryID, signature string
		query                       string
		args                        []any
		status                      int
		result                      webhook.Result
	}{
		{
			name: "decryption failure", deliveryID: "wh_retry",
			query: updateKey, args: []any{"unavailable-test-key"},
			status: http.StatusInternalServerError, result: webhook.ResultFailed,
		},
		{
			name: "bad signature", deliveryID: "wh_bad", signature: "v1,AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
			query: updateKey, args: []any{w.env.SecretKey.ID},
			status: http.StatusUnauthorized, result: webhook.ResultInvalidSignature,
		},
		{
			name: "valid redelivery", deliveryID: "wh_retry",
			status: http.StatusOK, result: webhook.ResultProcessed,
		},
		{
			name: "missing credential", deliveryID: "wh_missing",
			query:  "DELETE FROM agent_integration_credentials WHERE agent_integration_id = $1 AND credential = $2",
			status: http.StatusUnauthorized, result: webhook.ResultInvalidSignature,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if tc.query != "" {
				tag, err := w.env.DB.Pool.Exec(ctx, tc.query, append([]any{w.integrationID, credential}, tc.args...)...)
				if err != nil || tag.RowsAffected() != 1 {
					t.Fatalf("set credential state: rows=%d error=%v", tag.RowsAffected(), err)
				}
			}
			status := w.sender.Send(t, codexfake.Delivery{ID: tc.deliveryID, Body: body, Signature: tc.signature})
			seen, err := webhook.Seen(ctx, w.env.DB.Pool, webhook.SenderOpenAI, tc.deliveryID)
			if err != nil {
				t.Fatal(err)
			}
			var rm metricdata.ResourceMetrics
			if err := reader.Collect(ctx, &rm); err != nil {
				t.Fatal(err)
			}
			counts := map[string]int64{}
			for _, scope := range rm.ScopeMetrics {
				for _, m := range scope.Metrics {
					if m.Name != "sandrun_webhook_deliveries" {
						continue
					}
					for _, point := range m.Data.(metricdata.Sum[int64]).DataPoints {
						sender, _ := point.Attributes.Value("sender")
						result, _ := point.Attributes.Value("result")
						if sender.AsString() == webhook.SenderOpenAI.Label() {
							counts[result.AsString()] = point.Value
						}
					}
				}
			}
			wantCounts := map[string]int64{string(tc.result): 1}
			t.Logf("HTTP %d, delivery recorded=%t, OpenAI delivery counters=%v", status, seen, counts)
			if status != tc.status || seen != (tc.status == http.StatusOK) || !maps.Equal(counts, wantCounts) {
				t.Fatalf("want HTTP %d, delivery recorded=%t, OpenAI delivery counters=%v", tc.status, tc.status == http.StatusOK, wantCounts)
			}
		})
	}
	w.requestBySource(t, "sess_credential:ccarenv_credential")
}

// TestCodexLookupFailureRedelivers: a failed session read answers 500 and
// records nothing, so OpenAI's retry of the same delivery ID creates the
// request; a deleted session is ignored.
func TestCodexLookupFailureRedelivers(t *testing.T) {
	t.Parallel()
	w := newCodexWebhookWorld(t)
	w.openai.AddSession("sess_retry", "ccarenv_retry")
	const deliveryID = "wh_retry"
	body := codexfake.ActionRequired("sess_retry")
	w.openai.Fail(http.StatusInternalServerError)
	w.expectDelivery(t, deliveryID, body, http.StatusInternalServerError, webhook.ResultFailed)
	w.openai.Fail(0)

	w.openai.Respond("sess_retry", http.StatusOK, `{
		"status":"requires_action",
		"required_actions":[{"type":"environment_connection","environment_id":"ccarenv_retry"}],
		"environment":{"type":"self_hosted","id":"ccarenv_retry","remote_url":"https://api.openai.test/v1/agents/api"}
	}`)
	w.expectDelivery(t, deliveryID, body, http.StatusInternalServerError, webhook.ResultFailed)
	w.openai.Respond("sess_retry", 0, "")
	w.openai.Update("sess_retry", func(s *codexfake.Session) { s.ID = "sess_other" })
	w.expectDelivery(t, deliveryID, body, http.StatusInternalServerError, webhook.ResultFailed)
	w.assertNoRequestsOrClaims(t)
	var runners int
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT count(*) FROM runners WHERE organization_id = $1", w.org.ID).Scan(&runners); err != nil {
		t.Fatal(err)
	}
	if runners != 0 || strings.Contains(w.env.Logs.String(), "sess_other") {
		t.Fatalf("runner count %d or unexpected response ID in log", runners)
	}
	t.Log("failed connection deliveries saved no requests, claims or runners")

	w.openai.Update("sess_retry", func(s *codexfake.Session) { s.ID = "sess_retry" })
	w.expectDelivery(t, deliveryID, body, http.StatusOK, webhook.ResultProcessed)
	w.requestBySource(t, "sess_retry:ccarenv_retry")
	reads := w.openai.Reads()
	w.expectDelivery(t, deliveryID, body, http.StatusOK, webhook.ResultDuplicate)
	if w.openai.Reads() != reads {
		t.Fatal("duplicate connection delivery performed a session lookup")
	}
	w.expectDelivery(t, "wh_gone", codexfake.ActionRequired("sess_gone"), http.StatusOK, webhook.ResultIgnored)
	if requests := w.requests(t); len(requests) != 1 {
		t.Fatalf("%d requests, want one", len(requests))
	}
	t.Log("corrected connection delivery created one request; duplicate skipped lookup")
}

// TestCodexSessionFailedReleasesCompute: agent.session.failed for a
// session that is still failed ends its request and deletes its runner;
// a queued request ends with CANCELED.
func TestCodexSessionFailedReleasesCompute(t *testing.T) {
	t.Parallel()
	w := newCodexWebhookWorld(t)
	w.openai.AddSession("sess_f", "ccarenv_f")
	if code := w.deliver(t, "wh_f1", codexfake.ActionRequired("sess_f")); code != http.StatusOK {
		t.Fatal(code)
	}
	req := w.requestBySource(t, "sess_f:ccarenv_f")
	var runnerID string
	eventually(t, "runner waits for work", func() bool {
		r := w.request(t, req.GetRequestId())
		runnerID = r.GetRunnerId()
		return runnerID != "" && w.runner(t, runnerID).GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	// A failed event for a session that recovered changes nothing.
	if code := w.deliver(t, "wh_f2", codexfake.Event("agent.session.failed", "sess_f")); code != http.StatusOK {
		t.Fatal(code)
	}
	if r := w.request(t, req.GetRequestId()); r.GetState() != sandrunv1.RequestState_REQUEST_STATE_STARTING {
		t.Fatalf("request %v after a stale failed event", r.GetState())
	}
	w.openai.Update("sess_f", func(s *codexfake.Session) { s.Status, s.NeedsConnection = "failed", false })
	const deliveryID = "wh_f3"
	body := codexfake.Event("agent.session.failed", "sess_f")
	beforeReq, beforeRunner := w.request(t, req.GetRequestId()), w.runner(t, runnerID)
	w.openai.Respond("sess_f", http.StatusOK, `{"status":"failed"}`)
	w.expectDelivery(t, deliveryID, body, http.StatusInternalServerError, webhook.ResultFailed)
	w.openai.Respond("sess_f", 0, "")
	w.openai.Update("sess_f", func(s *codexfake.Session) { s.ID = "sess_other" })
	w.expectDelivery(t, deliveryID, body, http.StatusInternalServerError, webhook.ResultFailed)
	if !proto.Equal(w.request(t, req.GetRequestId()), beforeReq) || !proto.Equal(w.runner(t, runnerID), beforeRunner) {
		t.Fatal("failed lookups changed the open request or runner")
	}
	t.Log("failed session lookups left the open request and runner unchanged")

	w.openai.Update("sess_f", func(s *codexfake.Session) { s.ID = "sess_f" })
	w.expectDelivery(t, deliveryID, body, http.StatusOK, webhook.ResultProcessed)
	r := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_FAILED)
	if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE {
		t.Fatalf("end reason %v", r.GetEndReason())
	}
	w.waitRunner(t, runnerID, sandrunv1.RunnerState_RUNNER_STATE_DELETED)
	reads := w.openai.Reads()
	w.expectDelivery(t, deliveryID, body, http.StatusOK, webhook.ResultDuplicate)
	if w.openai.Reads() != reads {
		t.Fatal("duplicate failure delivery performed a session lookup")
	}
	t.Log("corrected failure delivery ended the request and deleted the runner; duplicate skipped lookup")

	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateError = connect.NewWireError(connect.CodeUnavailable, errors.New("full"))
	})
	w.openai.AddSession("sess_q", "ccarenv_q")
	if code := w.deliver(t, "wh_q1", codexfake.ActionRequired("sess_q")); code != http.StatusOK {
		t.Fatal(code)
	}
	queued := w.requestBySource(t, "sess_q:ccarenv_q")
	w.openai.Update("sess_q", func(s *codexfake.Session) { s.Status, s.NeedsConnection = "failed", false })
	if code := w.deliver(t, "wh_q2", codexfake.Event("agent.session.failed", "sess_q")); code != http.StatusOK {
		t.Fatal(code)
	}
	canceled := w.waitRequest(t, queued.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_CANCELED)
	if canceled.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_CANCELED_BY_SOURCE || canceled.GetRunnerId() != "" {
		t.Fatalf("canceled queued request: %v", canceled)
	}
	t.Log("queued request without a runner ended as CANCELED with CANCELED_BY_SOURCE")
}

// TestCodexMaxTTLEndsSession: the executor does not exit by itself, so a
// max_ttl end of the sandbox ends the request with SESSION_TTL_EXPIRED.
func TestCodexMaxTTLEndsSession(t *testing.T) {
	t.Parallel()
	w := newCodexWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	w.openai.AddSession("sess_ttl", "ccarenv_ttl")
	if code := w.deliver(t, "wh_ttl", codexfake.ActionRequired("sess_ttl")); code != http.StatusOK {
		t.Fatal(code)
	}
	req := w.requestBySource(t, "sess_ttl:ccarenv_ttl")
	var runner *sandrunv1.Runner
	eventually(t, "runner waits for work", func() bool {
		r := w.request(t, req.GetRequestId())
		if r.GetRunnerId() == "" {
			return false
		}
		runner = w.runner(t, r.GetRunnerId())
		return runner.GetState() == sandrunv1.RunnerState_RUNNER_STATE_WAITING_FOR_WORK
	})
	w.fake.EndSandbox(w.osOrg, runner.GetOwnsandSandboxId(), ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED, ownsandv1.SandboxState_SANDBOX_STATE_DELETED)
	r := w.waitRequest(t, req.GetRequestId(), sandrunv1.RequestState_REQUEST_STATE_ENDED)
	if r.GetEndReason() != sandrunv1.RequestEndReason_REQUEST_END_REASON_SESSION_TTL_EXPIRED {
		t.Fatalf("end reason %v", r.GetEndReason())
	}
	if rr := w.waitRunner(t, runner.GetRunnerId(), sandrunv1.RunnerState_RUNNER_STATE_DELETED); rr.GetEndReason() != sandrunv1.RunnerEndReason_RUNNER_END_REASON_SANDBOX_ENDED {
		t.Fatalf("runner end %v", rr.GetEndReason())
	}
}

// TestCodexProfileGuestOS: without the test rule, the interim rule
// rejects every OPENAI_CODEX profile; the queue wait stays at most 5
// minutes.
func TestCodexProfileGuestOS(t *testing.T) {
	t.Parallel()
	w := newAgentWorld(t, layers.Options{})
	id := w.createIntegration(t, &sandrunv1.CreateAgentIntegrationRequest{
		Vendor: sandrunv1.AgentVendor_AGENT_VENDOR_OPENAI_CODEX, Name: "codex",
		Settings: &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodex{OpenaiCodex: &sandrunv1.OpenAiCodexSettings{}},
		Credentials: &sandrunv1.CreateAgentIntegrationRequest_OpenaiCodexCredentials{OpenaiCodexCredentials: &sandrunv1.OpenAiCodexCredentials{
			EnvironmentKey: codexEnvKey, WebhookSecret: codexWebhookSecret, ApiKey: codexAPIKey}},
	})
	_, err := w.env.User(w.org.Admin).Profile.CreateRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
		OrganizationId: w.org.ID, Profile: agentProfileProto("codex", id, sandrunv1.GuestOs_GUEST_OS_LINUX, 5*time.Minute)}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), "no guest OS is verified") {
		t.Fatalf("interim rule: %v", err)
	}
	cw := newCodexWorld(t, sandrunv1.GuestOs_GUEST_OS_LINUX)
	_, err = cw.env.User(cw.org.Admin).Profile.CreateRunnerProfile(context.Background(), connect.NewRequest(&sandrunv1.CreateRunnerProfileRequest{
		OrganizationId: cw.org.ID, Profile: agentProfileProto("codex-long", cw.integrationID, sandrunv1.GuestOs_GUEST_OS_LINUX, 6*time.Minute)}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("a queue wait over 5 minutes: %v", err)
	}
}
