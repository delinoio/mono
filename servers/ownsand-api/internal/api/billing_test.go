// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	"github.com/delinoio/mono/protos/delino/accounts/v1/accountsv1connect"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts"
	"github.com/delinoio/mono/servers/ownsand-api/internal/accounts/accountstest"
	"github.com/delinoio/mono/servers/ownsand-api/internal/app"
	"github.com/delinoio/mono/servers/ownsand-api/internal/billing"
	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const (
	billingAccountA = "01900000-0000-7000-8000-0000000000c1"
	billingAccountB = "01900000-0000-7000-8000-0000000000c2"
	billingAccountC = "01900000-0000-7000-8000-0000000000c3"
)

// manualUnlinkRetry stops the status worker from retrying pending unlinks on
// its own, even in its first iteration on a held lease. A fixture that stages
// an expired link attempt or a due unlink then decides which RPC or explicit
// RetryPendingUnlinks call sends it first.
func manualUnlinkRetry(o *app.Options) { o.ManualBillingUnlinkRetry = true }

// billingEnv starts a control plane with a fake delino-accounts on the
// test clock. Tests drive the status polls and enforcement passes.
func billingEnv(t *testing.T) (*testenv.Env, *accountstest.Server) {
	t.Helper()
	return billingEnvWith(t)
}

// billingEnvWith is billingEnv with more options, applied after the billing
// ones.
func billingEnvWith(t *testing.T, extra ...testenv.Option) (*testenv.Env, *accountstest.Server) {
	t.Helper()
	clock := testenv.NewClock()
	fake := accountstest.New(t, clock.Now)
	opts := append([]testenv.Option{testenv.WithAccounts(fake), func(o *app.Options) {
		o.WriteOwnerUnlinks = true
		o.BillingStatusTiming = &billing.StatusTiming{Poll: time.Hour, Tick: time.Hour, UnlinkBackoffMin: time.Second, UnlinkBackoffMax: 5 * time.Minute}
		o.ManualBillingEnforcement = true
		// No usage report in the background: its statuses would refresh the
		// sync time that the fail-open test lets age.
		o.BillingTiming = &billing.Timing{Flush: time.Hour, Tick: time.Hour, Report: time.Hour, BackoffMin: time.Second, BackoffMax: time.Minute}
	}}, extra...)
	return testenv.NewWithClock(t, clock, opts...), fake
}

func TestBillingFixtureClockDuringSetup(t *testing.T) {
	t.Parallel()

	var now func() time.Time
	var elapsed func() time.Duration
	env, fake := billingEnvWith(t, func(o *app.Options) {
		now, elapsed = o.Now, o.CommandElapsed
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		// Complete a poll before fixture setup can return. The fake reads
		// the clock even when its status feed is empty.
		statuses := billing.NewStatuses(billing.StatusOptions{
			DB: o.DB, Logger: o.Logger, Now: o.Now, Client: o.UsageClient,
		})
		if err := statuses.Poll(ctx); err != nil {
			t.Fatalf("poll billing statuses during fixture setup: %v", err)
		}
	})

	start := env.Clock.Now()
	env.Clock.Advance(time.Hour)
	want := start.Add(time.Hour)
	if got := now(); !got.Equal(want) {
		t.Fatalf("app wall time = %v, want %v", got, want)
	}
	if got := elapsed(); got != time.Hour {
		t.Fatalf("app elapsed time = %v, want %v", got, time.Hour)
	}
	org := linkedOrg(t, env, fake, "alice", billingAccountA)
	fake.SetAccountStatus(billingAccountA, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, start)
	// Accounts starts the block at link time when the link is newer.
	if got := fake.Status(org.ID).GetBlockedSince().AsTime(); !got.Equal(want) {
		t.Fatalf("Accounts block start = %v, want link time %v", got, want)
	}
}

// linkedOrg creates an organization whose owner links it to a new billing
// account in good standing in which the owner is the billing owner.
func linkedOrg(t *testing.T, env *testenv.Env, fake *accountstest.Server, owner, account string) *testenv.Org {
	t.Helper()
	fake.AddAccount(account, "Account of "+owner, map[string]accountsv1.BillingAccountRole{owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	org := env.NewUnlinkedOrg(owner)
	var resp *connect.Response[ownsandv1.LinkBillingAccountResponse]
	if err := billingStage(t.Context(), billingFixtureTimeout, "link billing account", func(ctx context.Context) (err error) {
		resp, err = org.OwnerClient.Billing.LinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.LinkBillingAccountRequest{OrganizationId: org.ID, BillingAccountId: account}))
		return err
	}); err != nil {
		t.Fatalf("link billing account: %v", err)
	}
	if resp.Msg.GetBilling().GetPhase() != billing.PhaseAllowed || resp.Msg.GetBillingAccountName() != "Account of "+owner {
		t.Fatalf("link response = %v", resp.Msg)
	}
	return org
}

func pollBilling(t *testing.T, env *testenv.Env) {
	t.Helper()
	pollBillingWithin(t, env, billingFixtureTimeout)
}

func pollBillingWithin(t testing.TB, env *testenv.Env, timeout time.Duration) {
	t.Helper()
	if err := billingStage(t.Context(), timeout, "poll billing statuses", env.App.Billing.Poll); err != nil {
		t.Fatalf("poll billing statuses: %v", err)
	}
}

func enforceBilling(t *testing.T, env *testenv.Env) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := env.App.Enforcer.Pass(ctx); err != nil {
		t.Fatalf("billing enforcement pass: %v", err)
	}
}

func billingStatus(t *testing.T, c *testenv.Clients, orgID string) *ownsandv1.OrganizationBilling {
	t.Helper()
	return billingStatusWithin(t, c, orgID, billingFixtureTimeout)
}

func billingStatusWithin(t testing.TB, c *testenv.Clients, orgID string, timeout time.Duration) *ownsandv1.OrganizationBilling {
	t.Helper()
	var resp *connect.Response[ownsandv1.GetBillingStatusResponse]
	if err := billingStage(t.Context(), timeout, "GetBillingStatus", func(ctx context.Context) (err error) {
		resp, err = c.Billing.GetBillingStatus(ctx, connect.NewRequest(&ownsandv1.GetBillingStatusRequest{OrganizationId: orgID}))
		return err
	}); err != nil {
		t.Fatalf("GetBillingStatus: %v", err)
	}
	return resp.Msg.GetBilling()
}

// billingReasonOf returns the billing reason of a billing error and checks
// its shape: resource_exhausted, an ErrorDetail with the code, a message
// with the accounts link and no retry delay. It returns UNSPECIFIED for any
// other error.
func billingReasonOf(t *testing.T, name string, err error) ownsandv1.BillingReason {
	t.Helper()
	d := errDetail(err)
	if d.GetBillingReason() == ownsandv1.BillingReason_BILLING_REASON_UNSPECIFIED {
		return ownsandv1.BillingReason_BILLING_REASON_UNSPECIFIED
	}
	if testenv.Code(err) != connect.CodeResourceExhausted || d.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED ||
		!strings.Contains(d.GetMessage(), "https://accounts.delino.io") || d.GetRetryAfter() != nil {
		t.Fatalf("%s: billing error shape: %v (detail %v)", name, err, d)
	}
	var ce *connect.Error
	if !errors.As(err, &ce) || !strings.Contains(ce.Message(), "https://accounts.delino.io") {
		t.Fatalf("%s: message without the accounts link: %v", name, err)
	}
	return d.GetBillingReason()
}

// drainStream returns the error of a server stream.
func drainStream[T any](s *connect.ServerStreamForClient[T], err error) error {
	if err != nil {
		return err
	}
	for s.Receive() {
	}
	return s.Err()
}

// gateFixture holds what the gated calls need.
type gateFixture struct {
	env       *testenv.Env
	org       *testenv.Org
	sandboxID string
	// pausedID is a sandbox that a caller paused; PauseSandbox on it
	// changes nothing.
	pausedID string
	// enrollToken was created while the organization was allowed.
	enrollToken string
	// grantID is an exec grant of the API key that no call used.
	grantID string
}

type gatedCall struct {
	name string
	call func(ctx context.Context) error
}

// blockedCalls are the RPCs that BLOCKED rejects.
func (g *gateFixture) blockedCalls() []gatedCall {
	c := g.org.OwnerClient
	o := g.org.ID
	missing := "01900000-0000-7000-8000-00000000dead"
	return []gatedCall{
		{"CreateSandbox", func(ctx context.Context) error {
			_, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(o)))
			return err
		}},
		{"ResumeSandbox", func(ctx context.Context) error {
			_, err := c.Sandbox.ResumeSandbox(ctx, connect.NewRequest(&ownsandv1.ResumeSandboxRequest{OrganizationId: o, SandboxId: g.sandboxID}))
			return err
		}},
		{"CreateSnapshot", func(ctx context.Context) error {
			_, err := c.Snapshot.CreateSnapshot(ctx, connect.NewRequest(&ownsandv1.CreateSnapshotRequest{OrganizationId: o, SandboxId: missing}))
			return err
		}},
		{"ExportSnapshot", func(ctx context.Context) error {
			_, err := c.Snapshot.ExportSnapshot(ctx, connect.NewRequest(&ownsandv1.ExportSnapshotRequest{OrganizationId: o, SnapshotId: missing}))
			return err
		}},
		{"CreateTemplate", func(ctx context.Context) error {
			_, err := c.Snapshot.CreateTemplate(ctx, connect.NewRequest(&ownsandv1.CreateTemplateRequest{OrganizationId: o, SnapshotId: missing, Name: "t"}))
			return err
		}},
		{"CreateEnrollmentToken", func(ctx context.Context) error {
			_, err := c.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: o, Ttl: durationpb.New(time.Hour)}))
			return err
		}},
		{"Enroll", func(ctx context.Context) error {
			pub, _, _ := ed25519.GenerateKey(rand.Reader)
			_, err := g.env.Clients("").Agent.Enroll(ctx, connect.NewRequest(&ownsandv1.EnrollRequest{
				EnrollmentToken: g.enrollToken, PublicKey: pub, Name: "late", HostOs: ownsandv1.HostOs_HOST_OS_LINUX, Arch: ownsandv1.Arch_ARCH_AMD64, AgentVersion: "1.0.0",
			}))
			return err
		}},
	}
}

// suspendedCalls are the RPCs that only SUSPENDED rejects. The relay RPCs
// use an unused grant; the gate rejects them before the grant is matched
// to the request.
func (g *gateFixture) suspendedCalls() []gatedCall {
	key := g.env.Clients(g.org.APIKey)
	relay := g.env.ClientsWith(g.org.APIKey, grantHeader(g.grantID)).Relay
	o, sb := g.org.ID, g.sandboxID
	id := func() string { v, _ := uuidv7.NewString(); return v }
	return []gatedCall{
		{"Exec", func(ctx context.Context) error {
			return drainStream(relay.Exec(ctx, connect.NewRequest(newExec(o, sb))))
		}},
		{"AttachExec", func(ctx context.Context) error {
			return drainStream(relay.AttachExec(ctx, connect.NewRequest(&ownsandv1.AttachExecRequest{OrganizationId: o, SandboxId: sb, ExecId: id()})))
		}},
		{"ReadFile", func(ctx context.Context) error {
			return drainStream(relay.ReadFile(ctx, connect.NewRequest(&ownsandv1.ReadFileRequest{OrganizationId: o, SandboxId: sb, ReadId: id(), Path: "/tmp/x"})))
		}},
		{"WriteFile", func(ctx context.Context) error {
			_, err := relay.WriteFile(ctx, connect.NewRequest(&ownsandv1.WriteFileRequest{OrganizationId: o, SandboxId: sb, WriteId: id(), Path: "/tmp/x", Data: []byte("x")}))
			return err
		}},
		{"OpenSession", func(ctx context.Context) error {
			_, err := key.DataPath.OpenSession(ctx, connect.NewRequest(&ownsandv1.OpenSessionRequest{OrganizationId: o, SandboxId: sb, SdpOffer: "v=0"}))
			return err
		}},
		{"AuthorizeRelay", func(ctx context.Context) error {
			req := newExec(o, sb)
			_, err := key.DataPath.AuthorizeRelay(ctx, connect.NewRequest(&ownsandv1.AuthorizeRelayRequest{OrganizationId: o, SandboxId: sb,
				OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, OperationId: req.GetExecId(), RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: id()}))
			return err
		}},
	}
}

// openCalls are RPCs that billing never rejects, BillingService included.
func (g *gateFixture) openCalls() []gatedCall {
	c := g.org.OwnerClient
	o := g.org.ID
	return []gatedCall{
		{"GetSandbox", func(ctx context.Context) error {
			_, err := c.Sandbox.GetSandbox(ctx, connect.NewRequest(&ownsandv1.GetSandboxRequest{OrganizationId: o, SandboxId: g.sandboxID}))
			return err
		}},
		{"ListSandboxes", func(ctx context.Context) error {
			_, err := c.Sandbox.ListSandboxes(ctx, connect.NewRequest(&ownsandv1.ListSandboxesRequest{OrganizationId: o}))
			return err
		}},
		{"PauseSandbox", func(ctx context.Context) error {
			_, err := c.Sandbox.PauseSandbox(ctx, connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: o, SandboxId: g.pausedID}))
			return err
		}},
		{"ListSnapshots", func(ctx context.Context) error {
			_, err := c.Snapshot.ListSnapshots(ctx, connect.NewRequest(&ownsandv1.ListSnapshotsRequest{OrganizationId: o}))
			return err
		}},
		{"ListDevices", func(ctx context.Context) error {
			_, err := c.Device.ListDevices(ctx, connect.NewRequest(&ownsandv1.ListDevicesRequest{OrganizationId: o}))
			return err
		}},
		{"GetIceServers", func(ctx context.Context) error {
			_, err := c.DataPath.GetIceServers(ctx, connect.NewRequest(&ownsandv1.GetIceServersRequest{OrganizationId: o}))
			return err
		}},
		{"CreateApiKey", func(ctx context.Context) error {
			_, err := c.APIKey.CreateApiKey(ctx, connect.NewRequest(&ownsandv1.CreateApiKeyRequest{OrganizationId: o, Name: "while-billing-restricted"}))
			return err
		}},
		{"GetBillingStatus", func(ctx context.Context) error {
			_, err := c.Billing.GetBillingStatus(ctx, connect.NewRequest(&ownsandv1.GetBillingStatusRequest{OrganizationId: o}))
			return err
		}},
		{"GetBillingUsage", func(ctx context.Context) error {
			_, err := c.Billing.GetBillingUsage(ctx, connect.NewRequest(&ownsandv1.GetBillingUsageRequest{OrganizationId: o}))
			return err
		}},
		{"ListLinkableBillingAccounts", func(ctx context.Context) error {
			_, err := c.Billing.ListLinkableBillingAccounts(ctx, connect.NewRequest(&ownsandv1.ListLinkableBillingAccountsRequest{OrganizationId: o}))
			return err
		}},
	}
}

// expectGates checks every gated and open call in the phase: the calls in
// rejected fail with reason, every other gated call has no billing error
// (it may still fail for another reason, such as a missing ID), and every
// open call succeeds.
func (g *gateFixture) expectGates(t *testing.T, rejected map[string]bool, reason ownsandv1.BillingReason) {
	t.Helper()
	for _, c := range append(g.blockedCalls(), g.suspendedCalls()...) {
		err := runGatedCall(t, c, billingFixtureTimeout)
		got := billingReasonOf(t, c.name, err)
		if rejected[c.name] {
			if got != reason {
				t.Errorf("%s: billing reason = %v, want %v", c.name, got, reason)
			}
			continue
		}
		if got != ownsandv1.BillingReason_BILLING_REASON_UNSPECIFIED {
			t.Errorf("%s: unexpected billing reason %v", c.name, got)
		}
	}
	for _, c := range g.openCalls() {
		if err := runGatedCall(t, c, billingFixtureTimeout); err != nil {
			t.Errorf("%s failed: %v", c.name, err)
		}
	}
}

func names(calls ...[]gatedCall) map[string]bool {
	out := map[string]bool{}
	for _, cs := range calls {
		for _, c := range cs {
			out[c.name] = true
		}
	}
	return out
}

func pausedByBilling(t *testing.T, env *testenv.Env, sandboxID string) bool {
	t.Helper()
	var marked bool
	if err := billingStage(t.Context(), billingFixtureTimeout, "read the billing pause mark", func(ctx context.Context) error {
		return env.DB.Pool.QueryRow(ctx, "SELECT paused_by_billing FROM sandboxes WHERE sandbox_id = $1", sandboxID).Scan(&marked)
	}); err != nil {
		t.Fatal(err)
	}
	return marked
}

func pauseCommands(agent *testenv.FakeAgent, sandboxID string) int {
	n := 0
	for _, c := range agent.Commands() {
		if c.GetPauseSandbox().GetSandboxId() == sandboxID {
			n++
		}
	}
	return n
}

// TestBillingPhasesOfLinkedOrganization follows a linked organization from
// ALLOWED through BLOCKED and SUSPENDED back to ALLOWED: each phase rejects
// exactly its RPCs with its reason, the suspension pauses the running
// sandboxes and marks them, and the recovery resumes only those.
func TestBillingPhasesOfLinkedOrganization(t *testing.T) {
	t.Parallel()
	env, fake := billingEnv(t)
	ctx := billingContext(t)
	org := linkedOrg(t, env, fake, "alice", billingAccountA)
	_, agent := setupAgent(t, env, org, nil)
	c := org.OwnerClient
	create := func() string {
		created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
		if err != nil {
			t.Fatal(err)
		}
		id := created.Msg.GetSandbox().GetSandboxId()
		waitState(t, c, org.ID, id, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
		return id
	}
	running := create()
	userPaused := create()
	if _, err := c.Sandbox.PauseSandbox(ctx, connect.NewRequest(&ownsandv1.PauseSandboxRequest{OrganizationId: org.ID, SandboxId: userPaused})); err != nil {
		t.Fatal(err)
	}
	waitState(t, c, org.ID, userPaused, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	tok, err := c.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: org.ID, Ttl: durationpb.New(time.Hour)}))
	if err != nil {
		t.Fatal(err)
	}
	g := &gateFixture{env: env, org: org, sandboxID: running, pausedID: userPaused, enrollToken: tok.Msg.GetEnrollmentToken()}
	if b := billingStatus(t, env.User(org.Member), org.ID); b.GetPhase() != billing.PhaseAllowed || !b.GetLinked() {
		t.Fatalf("allowed status = %v", b)
	}

	// BLOCKED: the linked billing account ran out of credit.
	blockedAt := env.Clock.Now()
	fake.SetAccountStatus(billingAccountA, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, blockedAt)
	pollBilling(t, env)
	b := billingStatus(t, env.User(org.Member), org.ID)
	if b.GetPhase() != billing.PhaseBlocked || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_BLOCKED || !b.GetBlockedSince().AsTime().Equal(blockedAt) ||
		!b.GetSuspendTime().AsTime().Equal(blockedAt.Add(72*time.Hour)) {
		t.Fatalf("blocked status = %v", b)
	}
	// The suspended-only RPCs still work: a relay grant, an exec over the
	// relay and a data channel session.
	relay := agent.ConnectRelay(func(s *testenv.RelayStream, f *ownsandv1.DataFrame) {
		if f.GetExecRequest() != nil {
			serveExec(s, f)
		}
	})
	relay.WaitFrame("supported frame kinds", func(f *ownsandv1.DataFrame) bool { return f.GetSupportedFrameKinds() != nil })
	key := env.Clients(org.APIKey)
	execReq := newExec(org.ID, running)
	grant, err := authorizeExec(t, key, execReq)
	if err != nil {
		t.Fatalf("AuthorizeRelay while blocked: %v", err)
	}
	if err := drainStream(env.ClientsWith(org.APIKey, grantHeader(grant.GetGrantId())).Relay.Exec(ctx, connect.NewRequest(execReq))); err != nil {
		t.Fatalf("Exec while blocked: %v", err)
	}
	if _, err := key.DataPath.OpenSession(ctx, connect.NewRequest(&ownsandv1.OpenSessionRequest{OrganizationId: org.ID, SandboxId: running, SdpOffer: "v=0"})); err != nil {
		t.Fatalf("OpenSession while blocked: %v", err)
	}
	unused, err := authorizeExec(t, key, newExec(org.ID, running))
	if err != nil {
		t.Fatal(err)
	}
	g.grantID = unused.GetGrantId()
	g.expectGates(t, names(g.blockedCalls()), ownsandv1.BillingReason_BILLING_REASON_BLOCKED)
	enforceBilling(t, env)
	if pauseCommands(agent, running) != 0 || pausedByBilling(t, env, running) {
		t.Fatal("a blocked organization's sandbox was paused")
	}

	// SUSPENDED: 3 days of non-payment, which delino-accounts reports.
	fake.SetAccountStatus(billingAccountA, accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED, blockedAt)
	pollBilling(t, env)
	enforceBilling(t, env)
	waitState(t, c, org.ID, running, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if !pausedByBilling(t, env, running) || pausedByBilling(t, env, userPaused) {
		t.Fatalf("billing marks: running=%v userPaused=%v", pausedByBilling(t, env, running), pausedByBilling(t, env, userPaused))
	}
	if b := billingStatus(t, key, org.ID); b.GetPhase() != billing.PhaseSuspended || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("suspended status = %v", b)
	}
	g.expectGates(t, names(g.blockedCalls(), g.suspendedCalls()), ownsandv1.BillingReason_BILLING_REASON_SUSPENDED)
	// Passes are idempotent: a paused sandbox gets no second pause.
	pauses := pauseCommands(agent, running)
	enforceBilling(t, env)
	if got := pauseCommands(agent, running); got != pauses {
		t.Fatalf("pause commands after a second pass = %d, want %d", got, pauses)
	}
	// A sandbox that becomes RUNNING again while the organization stays
	// suspended (for example after its device reconnected) is paused again.
	// Queue a kick so it is pending when the agent sends the update.
	env.App.Enforcer.Kick()
	agent.SendUpdate(agent.SetSandbox(running, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING, 0))
	waitState(t, c, org.ID, running, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if got := pauseCommands(agent, running); got != pauses {
		t.Fatalf("pause commands before the explicit pass = %d, want %d", got, pauses)
	}
	enforceBilling(t, env)
	waitState(t, c, org.ID, running, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if got := pauseCommands(agent, running); got != pauses+1 {
		t.Fatalf("pause commands after the explicit pass = %d, want %d", got, pauses+1)
	}
	const pauseEvent = `"msg":"billing_sandbox_paused"`
	if countLogs(env, pauseEvent) == 0 {
		t.Fatal("billing_sandbox_paused not logged")
	}
	for line := range strings.SplitSeq(env.Logs.String(), "\n") {
		if strings.Contains(line, pauseEvent) && !strings.Contains(line, `"state":"SANDBOX_STATE_PAUSED"`) {
			t.Errorf("billing pause event must show PAUSED: %s", line)
		}
	}

	// Recovery: only the sandbox that billing paused resumes.
	fake.SetAccountStatus(billingAccountA, accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, time.Time{})
	pollBilling(t, env)
	enforceBilling(t, env)
	waitState(t, c, org.ID, running, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	// The mark is durable billing pause ownership: the resume keeps it, and a
	// stable pass sends the RUNNING sandbox no command.
	if !pausedByBilling(t, env, running) {
		t.Fatal("the recovery cleared the billing mark of the resumed sandbox")
	}
	resumes := resumeCommands(agent, running)
	enforceBilling(t, env)
	if got := resumeCommands(agent, running); got != resumes || !pausedByBilling(t, env, running) {
		t.Fatalf("a stable pass changed the marked RUNNING sandbox: resume commands %d -> %d, marked=%v", resumes, got, pausedByBilling(t, env, running))
	}
	if s := getSandbox(t, c, org.ID, userPaused); s.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("the caller-paused sandbox is %v", s.GetState())
	}
	if b := billingStatus(t, c, org.ID); b.GetPhase() != billing.PhaseAllowed || b.GetBlockedSince() != nil {
		t.Fatalf("recovered status = %v", b)
	}
	g.expectGates(t, nil, 0)
	// The device is full (two sandboxes hold its vCPUs), so the create
	// fails, but not for billing.
	_, err = c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	const capacityMessage = "no device can run the sandbox: running sandboxes hold the vCPU capacity"
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeUnavailable || ce.Message() != capacityMessage ||
		billingReasonOf(t, "CreateSandbox", err) != ownsandv1.BillingReason_BILLING_REASON_UNSPECIFIED {
		t.Fatalf("CreateSandbox after the recovery = %v, want %v: %q", err, connect.CodeUnavailable, capacityMessage)
	}
	for _, msg := range []string{`"msg":"billing_sandbox_resumed"`, `"msg":"billing_status_changed"`, `"to_phase":"suspended"`, `"to_phase":"allowed"`} {
		if !strings.Contains(env.Logs.String(), msg) {
			t.Fatalf("log %s missing", msg)
		}
	}
}

// TestBillingUnlinkedOrganization checks the local status of an
// organization without a link: blocked with ACCOUNT_REQUIRED from its
// creation, suspended 3 days later, and a link to a billing account in
// non-payment keeps the earlier block start.
func TestBillingUnlinkedOrganization(t *testing.T) {
	t.Parallel()
	env, fake := billingEnv(t)
	ctx := billingContext(t)
	created := env.Clock.Now()
	org := env.NewUnlinkedOrg("bob")
	c := org.OwnerClient
	b := billingStatus(t, env.User(org.Member), org.ID)
	if b.GetPhase() != billing.PhaseBlocked || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED || b.GetLinked() ||
		!b.GetBlockedSince().AsTime().Equal(created) || !b.GetSuspendTime().AsTime().Equal(created.Add(72*time.Hour)) {
		t.Fatalf("new organization status = %v", b)
	}
	g := &gateFixture{env: env, org: org, sandboxID: "01900000-0000-7000-8000-00000000beef"}
	for _, call := range g.blockedCalls() {
		if call.name == "Enroll" {
			continue // no enrollment token can exist
		}
		if got := billingReasonOf(t, call.name, runGatedCall(t, call, billingFixtureTimeout)); got != ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED {
			t.Errorf("%s: reason %v", call.name, got)
		}
	}
	if _, err := c.Billing.GetBillingUsage(ctx, connect.NewRequest(&ownsandv1.GetBillingUsageRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("GetBillingUsage without a link: %v", err)
	}

	env.Clock.Advance(72 * time.Hour)
	if b := billingStatus(t, c, org.ID); b.GetPhase() != billing.PhaseSuspended || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("status after 3 days = %v", b)
	}
	_, err := c.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: org.ID, Ttl: durationpb.New(time.Hour)}))
	if got := billingReasonOf(t, "CreateEnrollmentToken", err); got != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("reason after 3 days = %v", got)
	}
	if msg := errDetail(err).GetMessage(); !strings.Contains(msg, "no linked billing account") || strings.Contains(msg, "non-payment") {
		t.Fatalf("message of a suspension without a link = %q", msg)
	}
	if err := env.App.Billing.Advance(ctx); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(env.Logs.String(), `"source":"time"`) {
		t.Fatal("the time-based suspension was not logged")
	}

	// A link to a billing account that is also in non-payment keeps the
	// block start of the organization.
	fake.AddAccount(billingAccountB, "Unpaid", map[string]accountsv1.BillingAccountRole{org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN})
	fake.SetAccountStatus(billingAccountB, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, env.Clock.Now().Add(-time.Hour))
	resp, err := c.Billing.LinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.LinkBillingAccountRequest{OrganizationId: org.ID, BillingAccountId: billingAccountB}))
	if err != nil {
		t.Fatal(err)
	}
	if b := resp.Msg.GetBilling(); b.GetPhase() != billing.PhaseSuspended || !b.GetLinked() || !b.GetBlockedSince().AsTime().Equal(created) {
		t.Fatalf("link in non-payment = %v", b)
	}
	_, err = c.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: org.ID, Ttl: durationpb.New(time.Hour)}))
	if got := billingReasonOf(t, "CreateEnrollmentToken", err); got != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("reason with a link in non-payment = %v", got)
	}
	if msg := errDetail(err).GetMessage(); !strings.Contains(msg, "non-payment") || strings.Contains(msg, "no linked billing account") {
		t.Fatalf("message of a suspension with a link = %q", msg)
	}
	if _, name, _ := fake.Link(org.ID); name != "org of bob" {
		t.Fatalf("organization_name sent = %q", name)
	}
	// Unlinking keeps the block start too.
	un, err := c.Billing.UnlinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.UnlinkBillingAccountRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	if b := un.Msg.GetBilling(); b.GetPhase() != billing.PhaseSuspended || b.GetLinked() || !b.GetBlockedSince().AsTime().Equal(created) {
		t.Fatalf("unlink in non-payment = %v", b)
	}
	// A billing account in good standing recovers the organization.
	fake.AddAccount(billingAccountC, "Paid", map[string]accountsv1.BillingAccountRole{org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	resp, err = c.Billing.LinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.LinkBillingAccountRequest{OrganizationId: org.ID, BillingAccountId: billingAccountC}))
	if err != nil || resp.Msg.GetBilling().GetPhase() != billing.PhaseAllowed {
		t.Fatalf("link in good standing = %v, %v", resp, err)
	}
	if _, err := c.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: org.ID, Ttl: durationpb.New(time.Hour)})); err != nil {
		t.Fatalf("CreateEnrollmentToken after the link: %v", err)
	}
}

func TestBillingConditionalUnlink(t *testing.T) {
	t.Parallel()
	env, fake := billingEnv(t)
	ctx := billingContext(t)
	org := linkedOrg(t, env, fake, "owner", billingAccountA)
	status := func(client *testenv.Clients) *ownsandv1.GetBillingStatusResponse {
		t.Helper()
		resp, err := client.Billing.GetBillingStatus(ctx, connect.NewRequest(&ownsandv1.GetBillingStatusRequest{OrganizationId: org.ID}))
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg
	}
	unlink := func(expected *string) (*connect.Response[ownsandv1.UnlinkBillingAccountResponse], error) {
		return org.OwnerClient.Billing.UnlinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.UnlinkBillingAccountRequest{
			OrganizationId: org.ID, ExpectedBillingAccountId: expected,
		}))
	}

	expectedA := status(org.OwnerClient).GetBillingAccountId()
	if expectedA != billingAccountA {
		t.Fatalf("owner status account = %q, want %q", expectedA, billingAccountA)
	}
	for _, client := range []*testenv.Clients{env.User(org.Admin), env.User(org.Member), env.Clients(org.APIKey)} {
		if got := status(client); !got.GetBilling().GetLinked() || got.BillingAccountId != nil {
			t.Fatalf("non-owner status = %v", got)
		}
	}
	if _, err := unlink(nil); err != nil {
		t.Fatalf("legacy unlink: %v", err)
	}
	calls := fake.Calls(accountstest.MethodUnlinkOrganization)
	if _, err := unlink(&expectedA); testenv.Code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("conditional unlink with no local link: %v", err)
	}
	if got := fake.Calls(accountstest.MethodUnlinkOrganization); got != calls {
		t.Fatalf("unlink without a local link dispatched to Accounts: %d calls, want %d", got, calls)
	}

	fake.AddAccount(billingAccountB, "Replacement", map[string]accountsv1.BillingAccountRole{
		org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER,
	})
	if _, err := org.OwnerClient.Billing.LinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.LinkBillingAccountRequest{
		OrganizationId: org.ID, BillingAccountId: billingAccountB,
	})); err != nil {
		t.Fatal(err)
	}
	calls = fake.Calls(accountstest.MethodUnlinkOrganization)
	for _, expected := range []string{expectedA, ""} {
		if _, err := unlink(&expected); testenv.Code(err) != connect.CodeFailedPrecondition {
			t.Fatalf("conditional unlink with expected account %q: %v", expected, err)
		}
	}
	if got := fake.Calls(accountstest.MethodUnlinkOrganization); got != calls {
		t.Fatalf("stale unlink dispatched to Accounts: %d calls, want %d", got, calls)
	}
	if got, _, ok := fake.Link(org.ID); !ok || got != billingAccountB {
		t.Fatalf("Accounts link = %q, linked = %v", got, ok)
	}
	replacement := status(org.OwnerClient)
	if replacement.GetBillingAccountId() != billingAccountB || replacement.GetBilling().GetPhase() != billing.PhaseAllowed {
		t.Fatalf("replacement status = %v", replacement)
	}

	resp, err := unlink(replacement.BillingAccountId)
	if err != nil {
		t.Fatalf("conditional unlink of replacement: %v", err)
	}
	if got := resp.Msg.GetBilling(); got.GetLinked() || got.GetReason() != ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED {
		t.Fatalf("status after unlink = %v", got)
	}
	if _, _, ok := fake.Link(org.ID); ok {
		t.Fatal("Accounts still has the link after the confirmed unlink")
	}
	if got := status(org.OwnerClient); got.GetBilling().GetLinked() || got.BillingAccountId != nil {
		t.Fatalf("owner status after unlink = %v", got)
	}
}

// TestBillingFailOpen checks that a linked organization whose cached status
// is more than 1 hour old is allowed by the RPC gates, with a warning, and
// that the fail open never resumes a billing-paused sandbox.
func TestBillingFailOpen(t *testing.T) {
	t.Parallel()
	env, fake := billingEnv(t)
	ctx := billingContext(t)
	org := linkedOrg(t, env, fake, "carol", billingAccountA)
	c := org.OwnerClient
	_, _ = setupAgent(t, env, org, nil)
	created, err := c.Sandbox.CreateSandbox(ctx, connect.NewRequest(createReq(org.ID)))
	if err != nil {
		t.Fatal(err)
	}
	sandboxID := created.Msg.GetSandbox().GetSandboxId()
	waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	fake.SetAccountStatus(billingAccountA, accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED, env.Clock.Now().Add(-72*time.Hour))
	pollBilling(t, env)
	enforceBilling(t, env)
	waitState(t, c, org.ID, sandboxID, ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	tokenReq := &ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: org.ID, Ttl: durationpb.New(time.Hour)}
	if _, err := c.Device.CreateEnrollmentToken(ctx, connect.NewRequest(tokenReq)); billingReasonOf(t, "CreateEnrollmentToken", err) != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("suspended: %v", err)
	}

	// delino-accounts becomes unreachable; at 1 hour the cache is still
	// enforced, after it the gates fail open.
	fake.Fail(accountstest.MethodListBillingStatusChanges, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	env.Clock.Advance(time.Hour)
	if err := billingStage(t.Context(), billingFixtureTimeout, "poll while delino-accounts is down", env.App.Billing.Poll); err == nil {
		t.Fatal("the poll succeeded while delino-accounts is down")
	} else if errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if b := billingStatus(t, c, org.ID); b.GetPhase() != billing.PhaseSuspended {
		t.Fatalf("status at 1 hour = %v", b)
	}
	env.Clock.Advance(time.Second)
	if b := billingStatus(t, c, org.ID); b.GetPhase() != billing.PhaseAllowed || !b.GetLinked() || b.GetBlockedSince() != nil {
		t.Fatalf("fail-open status = %v", b)
	}
	for range 2 {
		if _, err := c.Device.CreateEnrollmentToken(ctx, connect.NewRequest(tokenReq)); err != nil {
			t.Fatalf("CreateEnrollmentToken while failing open: %v", err)
		}
	}
	if n := strings.Count(env.Logs.String(), `"msg":"billing_status_stale"`); n != 1 {
		t.Fatalf("billing_status_stale logged %d times, want 1 (rate-limited)", n)
	}
	// The fail open never resumes the billing-paused sandbox.
	enforceBilling(t, env)
	if !pausedByBilling(t, env, sandboxID) {
		t.Fatal("the fail open cleared the billing mark")
	}
	var state int16
	if err := env.DB.Pool.QueryRow(ctx, "SELECT agent_state FROM sandboxes WHERE sandbox_id = $1", sandboxID).Scan(&state); err != nil || ownsandv1.SandboxState(state) != ownsandv1.SandboxState_SANDBOX_STATE_PAUSED {
		t.Fatalf("sandbox state = %v, %v", ownsandv1.SandboxState(state), err)
	}

	// A successful poll confirms the status again and restores the gates.
	fake.Fail(accountstest.MethodListBillingStatusChanges, nil)
	pollBilling(t, env)
	if _, err := c.Device.CreateEnrollmentToken(ctx, connect.NewRequest(tokenReq)); billingReasonOf(t, "CreateEnrollmentToken", err) != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("after a fresh poll: %v", err)
	}
}

// TestBillingOwnershipTransferAndDeletionUnlink checks that an ownership
// transfer and an organization deletion remove the billing link at once,
// and that an unlink that delino-accounts could not take is retried before
// the new owner's link.
func TestBillingOwnershipTransferAndDeletionUnlink(t *testing.T) {
	t.Parallel()
	env, fake := billingEnv(t)
	ctx := billingContext(t)
	// RetryPendingUnlinks is lease-gated and returns without work while the
	// instance still acquires the lease, so wait before staging the retry.
	env.WaitForLease()
	org := linkedOrg(t, env, fake, "dave", billingAccountA)
	fake.Fail(accountstest.MethodUnlinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	transferAt := env.Clock.Now()
	if _, err := org.OwnerClient.Organization.TransferOwnership(ctx, connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: org.ID, UserId: org.Admin})); err != nil {
		t.Fatal(err)
	}
	newOwner := env.User(org.Admin)
	b := billingStatus(t, newOwner, org.ID)
	if b.GetPhase() != billing.PhaseBlocked || b.GetLinked() || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED || !b.GetBlockedSince().AsTime().Equal(transferAt) {
		t.Fatalf("status after the transfer = %v", b)
	}
	if _, err := newOwner.Device.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: org.ID, Ttl: durationpb.New(time.Hour)})); billingReasonOf(t, "CreateEnrollmentToken", err) != ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED {
		t.Fatalf("after the transfer: %v", err)
	}
	if account, _, ok := fake.Link(org.ID); !ok || account != billingAccountA {
		t.Fatal("the fake lost the link although the unlink failed")
	}
	var pending int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM billing_pending_unlinks WHERE organization_id = $1", org.ID).Scan(&pending); err != nil || pending != 1 {
		t.Fatalf("pending unlinks = %d, %v", pending, err)
	}
	// The former owner can no longer link.
	if _, err := org.OwnerClient.Billing.LinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.LinkBillingAccountRequest{OrganizationId: org.ID, BillingAccountId: billingAccountA})); testenv.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("former owner link: %v", err)
	}
	// The new owner's link needs the pending unlink first.
	fake.AddAccount(billingAccountB, "New owner", map[string]accountsv1.BillingAccountRole{org.Admin: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	linkB := &ownsandv1.LinkBillingAccountRequest{OrganizationId: org.ID, BillingAccountId: billingAccountB}
	if _, err := newOwner.Billing.LinkBillingAccount(ctx, connect.NewRequest(linkB)); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("link with a pending unlink while delino-accounts is down: %v", err)
	}
	fake.Fail(accountstest.MethodUnlinkOrganization, nil)
	resp, err := newOwner.Billing.LinkBillingAccount(ctx, connect.NewRequest(linkB))
	if err != nil || resp.Msg.GetBilling().GetPhase() != billing.PhaseAllowed {
		t.Fatalf("new owner link = %v, %v", resp, err)
	}
	if account, _, _ := fake.Link(org.ID); account != billingAccountB {
		t.Fatalf("fake link = %q", account)
	}
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM billing_pending_unlinks").Scan(&pending); err != nil || pending != 0 {
		t.Fatalf("pending unlinks after the link = %d, %v", pending, err)
	}

	// Deletion removes the link: at once when delino-accounts answers ...
	org2 := linkedOrg(t, env, fake, "erin", billingAccountC)
	if _, err := org2.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org2.ID})); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := fake.Link(org2.ID); ok {
		t.Fatal("the deleted organization is still linked")
	}
	// ... and through the retry when it does not.
	org3 := linkedOrg(t, env, fake, "frank", "01900000-0000-7000-8000-0000000000c4")
	fake.Fail(accountstest.MethodUnlinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	if _, err := org3.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: org3.ID})); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := fake.Link(org3.ID); !ok {
		t.Fatal("the fake lost the link although the unlink failed")
	}
	fake.Fail(accountstest.MethodUnlinkOrganization, nil)
	env.Clock.Advance(time.Minute)
	if err := env.App.Billing.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := fake.Link(org3.ID); ok {
		t.Fatal("the retried unlink did not reach delino-accounts")
	}
}

// TestBillingLinkableAccountsTokenBoundToUser checks that a page token of
// ListLinkableBillingAccounts belongs to the user that listed: after the
// ownership moves to the admin, the new owner cannot resume the listing of
// the former owner, and the error is an invalid argument.
func TestBillingLinkableAccountsTokenBoundToUser(t *testing.T) {
	t.Parallel()
	env, fake := billingEnv(t)
	ctx := billingContext(t)
	org := env.NewUnlinkedOrg("ivy")
	fake.AddAccount(billingAccountA, "Owned", map[string]accountsv1.BillingAccountRole{org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER, org.Admin: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	fake.AddAccount(billingAccountB, "Administered", map[string]accountsv1.BillingAccountRole{org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN, org.Admin: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN})
	list := func(c *testenv.Clients, token string) (*ownsandv1.ListLinkableBillingAccountsResponse, error) {
		resp, err := c.Billing.ListLinkableBillingAccounts(ctx, connect.NewRequest(&ownsandv1.ListLinkableBillingAccountsRequest{OrganizationId: org.ID, PageSize: 1, PageToken: token}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}
	first, err := list(org.OwnerClient, "")
	if err != nil || first.GetNextPageToken() == "" {
		t.Fatalf("first page = %v, %v", first, err)
	}
	if _, err := org.OwnerClient.Organization.TransferOwnership(ctx, connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: org.ID, UserId: org.Admin})); err != nil {
		t.Fatal(err)
	}
	newOwner := env.User(org.Admin)
	if _, err := list(newOwner, first.GetNextPageToken()); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("token of another user: %v, want InvalidArgument", err)
	}
	// The new owner's own token resumes the listing.
	own, err := list(newOwner, "")
	if err != nil || own.GetNextPageToken() == "" {
		t.Fatalf("new owner first page = %v, %v", own, err)
	}
	if rest, err := list(newOwner, own.GetNextPageToken()); err != nil || len(rest.GetBillingAccounts()) != 1 || rest.GetBillingAccounts()[0].GetBillingAccountId() != billingAccountB {
		t.Fatalf("new owner second page = %v, %v", rest, err)
	}
}

// TestBillingLinkableAccountsLongPageToken checks that ListLinkableBillingAccounts
// passes a continuation token that is longer than 1 KiB to delino-accounts
// unchanged. delino-accounts accepts a user ID of up to 256 bytes, and its
// token carries the user ID as JSON, where each of the characters <, > and &
// takes six bytes; so the token of a permitted user can reach about 2.7 KiB.
// The control plane bounds the token it forwards (2732 characters) and
// rejects a longer one itself, before the call to delino-accounts.
func TestBillingLinkableAccountsLongPageToken(t *testing.T) {
	t.Parallel()
	env, fake := billingEnv(t)
	ctx := billingContext(t)
	org := env.NewUnlinkedOrg("lena")
	// The 256-byte user ID is the worst case of the token size. The user
	// becomes the owner, because only the owner lists billing accounts.
	longUser := strings.Repeat("<", 256)
	env.Join(org.ID, org.OwnerClient, longUser, ownsandv1.Role_ROLE_ADMIN)
	if _, err := org.OwnerClient.Organization.TransferOwnership(ctx, connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: org.ID, UserId: longUser})); err != nil {
		t.Fatal(err)
	}
	owned := map[string]accountsv1.BillingAccountRole{longUser: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER}
	fake.AddAccount(billingAccountA, "First", owned)
	fake.AddAccount(billingAccountB, "Second", owned)
	c := env.User(longUser)
	list := func(token string) (*ownsandv1.ListLinkableBillingAccountsResponse, error) {
		resp, err := c.Billing.ListLinkableBillingAccounts(ctx, connect.NewRequest(&ownsandv1.ListLinkableBillingAccountsRequest{OrganizationId: org.ID, PageSize: 1, PageToken: token}))
		if err != nil {
			return nil, err
		}
		return resp.Msg, nil
	}

	first, err := list("")
	if err != nil || len(first.GetBillingAccounts()) != 1 || first.GetBillingAccounts()[0].GetBillingAccountId() != billingAccountA {
		t.Fatalf("first page = %v, %v", first, err)
	}
	token := first.GetNextPageToken()
	if len(token) <= 1024 {
		t.Fatalf("token length = %d, the test needs a token longer than 1024 characters", len(token))
	}
	rest, err := list(token)
	if err != nil || len(rest.GetBillingAccounts()) != 1 || rest.GetBillingAccounts()[0].GetBillingAccountId() != billingAccountB || rest.GetNextPageToken() != "" {
		t.Fatalf("second page = %v, %v", rest, err)
	}
	if got := fake.LastPageToken(accountstest.MethodListManageableBillingAccounts); got != token {
		t.Fatalf("delino-accounts received a changed token: got %d characters, want the %d issued", len(got), len(token))
	}

	// Controls. A malformed token of exactly the bound still reaches
	// delino-accounts, which rejects it; one character more fails in the
	// control plane without a call. Both are invalid arguments.
	calls := fake.Calls(accountstest.MethodListManageableBillingAccounts)
	if _, err := list(strings.Repeat("A", 2732)); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("malformed token of the bound: code = %v, want InvalidArgument (%v)", testenv.Code(err), err)
	}
	if got := fake.Calls(accountstest.MethodListManageableBillingAccounts); got != calls+1 {
		t.Fatalf("calls after the token of the bound = %d, want %d: the control plane must forward it", got, calls+1)
	}
	if _, err := list(strings.Repeat("A", 2733)); testenv.Code(err) != connect.CodeInvalidArgument {
		t.Fatalf("token over the bound: code = %v, want InvalidArgument (%v)", testenv.Code(err), err)
	}
	if got := fake.Calls(accountstest.MethodListManageableBillingAccounts); got != calls+1 {
		t.Fatalf("calls after the token over the bound = %d, want %d: the control plane must reject it itself", got, calls+1)
	}
}

// TestBillingRPCs checks the BillingService answers and their errors.
func TestBillingRPCs(t *testing.T) {
	t.Parallel()
	env, fake := billingEnv(t)
	ctx := billingContext(t)
	org := env.NewUnlinkedOrg("gina")
	c := org.OwnerClient
	fake.AddAccount(billingAccountA, "Owned", map[string]accountsv1.BillingAccountRole{org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	fake.AddAccount(billingAccountB, "Administered", map[string]accountsv1.BillingAccountRole{org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN})
	fake.AddAccount(billingAccountC, "Viewed", map[string]accountsv1.BillingAccountRole{org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_VIEWER})

	list, err := c.Billing.ListLinkableBillingAccounts(ctx, connect.NewRequest(&ownsandv1.ListLinkableBillingAccountsRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	got := list.Msg.GetBillingAccounts()
	if len(got) != 2 || got[0].GetBillingAccountId() != billingAccountA || got[0].GetRole() != ownsandv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER ||
		got[1].GetBillingAccountId() != billingAccountB || got[1].GetRole() != ownsandv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_ADMIN || got[1].GetName() != "Administered" {
		t.Fatalf("linkable accounts = %v", got)
	}
	page, err := c.Billing.ListLinkableBillingAccounts(ctx, connect.NewRequest(&ownsandv1.ListLinkableBillingAccountsRequest{OrganizationId: org.ID, PageSize: 1}))
	if err != nil || len(page.Msg.GetBillingAccounts()) != 1 || page.Msg.GetNextPageToken() == "" {
		t.Fatalf("first page = %v, %v", page, err)
	}
	token := page.Msg.GetNextPageToken()
	if token == billingAccountA || len(page.Msg.GetBillingAccounts()) != 1 || page.Msg.GetBillingAccounts()[0].GetBillingAccountId() != billingAccountA {
		t.Fatalf("first page = %v, the token must be opaque", page.Msg)
	}
	// The returned token resumes after the last account, keeps the owner and
	// admin filter (the viewer account is skipped) and ends the listing.
	rest, err := c.Billing.ListLinkableBillingAccounts(ctx, connect.NewRequest(&ownsandv1.ListLinkableBillingAccountsRequest{OrganizationId: org.ID, PageSize: 1, PageToken: token}))
	if err != nil || len(rest.Msg.GetBillingAccounts()) != 1 || rest.Msg.GetBillingAccounts()[0].GetBillingAccountId() != billingAccountB || rest.Msg.GetNextPageToken() != "" {
		t.Fatalf("second page = %v, %v", rest, err)
	}
	// A malformed token and a raw account ID are invalid arguments of the
	// listing and reach the caller as such.
	for name, bad := range map[string]string{"malformed": "not-a-token", "raw account": billingAccountA} {
		_, err := c.Billing.ListLinkableBillingAccounts(ctx, connect.NewRequest(&ownsandv1.ListLinkableBillingAccountsRequest{OrganizationId: org.ID, PageSize: 1, PageToken: bad}))
		if testenv.Code(err) != connect.CodeInvalidArgument {
			t.Errorf("%s page token: code = %v, want InvalidArgument (%v)", name, testenv.Code(err), err)
		}
	}

	link := func(account string) error {
		_, err := c.Billing.LinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.LinkBillingAccountRequest{OrganizationId: org.ID, BillingAccountId: account}))
		return err
	}
	for _, tc := range []struct {
		account string
		want    connect.Code
	}{
		{billingAccountC, connect.CodePermissionDenied},
		{"01900000-0000-7000-8000-00000000ffff", connect.CodeNotFound},
		{"not-a-uuid", connect.CodeInvalidArgument},
	} {
		if err := link(tc.account); testenv.Code(err) != tc.want {
			t.Fatalf("link %s: %v, want %v", tc.account, err, tc.want)
		}
	}
	if err := link(billingAccountA); err != nil {
		t.Fatal(err)
	}
	if err := link(billingAccountB); testenv.Code(err) != connect.CodeAlreadyExists {
		t.Fatalf("link to another account: %v", err)
	}
	if err := link(billingAccountA); err != nil {
		t.Fatalf("repeated link: %v", err)
	}

	// Stay in the current month and let the usage window enter the reporting allowance.
	now := env.Clock.Now()
	window := billing.WindowStart(now)
	if untilReportable := window.Add(billing.WindowLength - time.Minute).Sub(now); untilReportable > 0 {
		env.Clock.Advance(untilReportable)
	}
	if _, err := fake.Client().ReportUsage(ctx, connect.NewRequest(&accountsv1.ReportUsageRequest{Reports: []*accountsv1.UsageReport{
		{Service: billing.ServiceID, OrganizationId: org.ID, Meter: accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC, WindowStart: timestamppb.New(window), Quantity: 10, AmountUsdMicros: 45},
	}})); err != nil {
		t.Fatal(err)
	}
	usage, err := env.User(org.Admin).Billing.GetBillingUsage(ctx, connect.NewRequest(&ownsandv1.GetBillingUsageRequest{OrganizationId: org.ID}))
	if err != nil {
		t.Fatal(err)
	}
	u := usage.Msg
	if u.GetBillingAccountId() != billingAccountA || u.GetBillingAccountName() != "Owned" || u.GetBalanceUsdMicros() != 10_000_000-45 {
		t.Fatalf("usage = %v", u)
	}
	wantMeters := []ownsandv1.BillingMeter{
		ownsandv1.BillingMeter_BILLING_METER_RELAY_EGRESS,
		ownsandv1.BillingMeter_BILLING_METER_R2_STORAGE,
		ownsandv1.BillingMeter_BILLING_METER_CLASS_A_RPC,
		ownsandv1.BillingMeter_BILLING_METER_CLASS_B_RPC,
	}
	meterUsages := u.GetMeterUsages()
	if len(meterUsages) != len(wantMeters) {
		t.Fatalf("meter usage count = %d, want %d", len(meterUsages), len(wantMeters))
	}
	for i, m := range wantMeters {
		mu := meterUsages[i]
		if mu.GetMeter() != m {
			t.Fatalf("meter %d = %v, want %v", i, mu.GetMeter(), m)
		}
		wantQ, wantA := int64(0), int64(0)
		if m == ownsandv1.BillingMeter_BILLING_METER_CLASS_A_RPC {
			wantQ, wantA = 10, 45
		}
		if mu.GetQuantity() != wantQ || mu.GetAmountUsdMicros() != wantA {
			t.Fatalf("meter %v usage = %v, want quantity %d and amount %d micro-USD", m, mu, wantQ, wantA)
		}
	}

	// delino-accounts is down: the RPCs that need it are unavailable, the
	// status still answers from the cache.
	down := connect.NewError(connect.CodeInternal, errors.New("boom"))
	fake.Fail(accountstest.MethodGetOrganizationBilling, down)
	fake.Fail(accountstest.MethodListManageableBillingAccounts, down)
	fake.Fail(accountstest.MethodUnlinkOrganization, down)
	if _, err := c.Billing.GetBillingUsage(ctx, connect.NewRequest(&ownsandv1.GetBillingUsageRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("usage while down: %v", err)
	}
	if _, err := c.Billing.ListLinkableBillingAccounts(ctx, connect.NewRequest(&ownsandv1.ListLinkableBillingAccountsRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("list while down: %v", err)
	}
	if _, err := c.Billing.UnlinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.UnlinkBillingAccountRequest{OrganizationId: org.ID})); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("unlink while down: %v", err)
	}
	if b := billingStatus(t, c, org.ID); b.GetPhase() != billing.PhaseAllowed || !b.GetLinked() {
		t.Fatalf("status while down = %v", b)
	}
	fake.Fail(accountstest.MethodUnlinkOrganization, nil)

	// Unlink blocks at once and is idempotent: a repeated unlink, even later,
	// keeps the original block time and suspend deadline.
	unlinkAt := env.Clock.Now()
	wantSuspend := unlinkAt.Add(72 * time.Hour)
	for i := range 2 {
		if i == 1 {
			env.Clock.Advance(time.Minute)
		}
		resp, err := c.Billing.UnlinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.UnlinkBillingAccountRequest{OrganizationId: org.ID}))
		if err != nil {
			t.Fatal(err)
		}
		if b := resp.Msg.GetBilling(); b.GetPhase() != billing.PhaseBlocked || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED || !b.GetBlockedSince().AsTime().Equal(unlinkAt) ||
			!b.GetSuspendTime().AsTime().Equal(wantSuspend) {
			t.Fatalf("unlink %d = %v, want blocked since %v and suspend time %v", i, b, unlinkAt, wantSuspend)
		}
	}
	if b := billingStatus(t, c, org.ID); b.GetPhase() != billing.PhaseBlocked || !b.GetBlockedSince().AsTime().Equal(unlinkAt) || !b.GetSuspendTime().AsTime().Equal(wantSuspend) {
		t.Fatalf("status after the repeated unlink = %v, want blocked since %v and suspend time %v", b, unlinkAt, wantSuspend)
	}
	if fake.Calls(accountstest.MethodUnlinkOrganization) != 3 { // one failed, one accepted; the repeated unlink confirms with delino-accounts again
		t.Fatalf("UnlinkOrganization calls = %d", fake.Calls(accountstest.MethodUnlinkOrganization))
	}
}

// TestBillingErrorDetailCodecs checks that a billing rejection carries the
// billing reason in the binary protobuf and in the Connect JSON encoding.
func TestBillingErrorDetailCodecs(t *testing.T) {
	t.Parallel()
	env, _ := billingEnv(t)
	org := env.NewUnlinkedOrg("hank")
	req := &ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: org.ID, Ttl: durationpb.New(time.Hour)}
	ctx := billingContext(t)
	_, binErr := org.OwnerClient.Device.CreateEnrollmentToken(ctx, connect.NewRequest(req))
	_, jsonErr := env.JSONDeviceClient(testenv.UserToken(org.Owner)).CreateEnrollmentToken(ctx, connect.NewRequest(req))
	for name, err := range map[string]error{"binary": binErr, "json": jsonErr} {
		if got := billingReasonOf(t, name, err); got != ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED {
			t.Fatalf("%s: reason = %v (err %v)", name, got, err)
		}
	}
}

// TestBillingLegacyWriterOrganization creates an organization the way the
// previous release (before billing) does, with plain inserts and no status
// row, while the new release serves requests (a rolling deployment). The
// migration's trigger gives the organization its unlinked status when the
// creation commits, so its owner can link a billing account with the normal
// gates, and a non-owner still cannot.
func TestBillingLegacyWriterOrganization(t *testing.T) {
	t.Parallel()
	env, fake := billingEnv(t)
	ctx := billingContext(t)
	const owner, admin, orgID = "legacy-owner", "legacy-admin", "018f0000-0000-7000-8000-0000000000f1"
	created := env.Clock.Now().Add(-time.Hour)
	err := env.DB.InTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO organizations (organization_id, name, create_time) VALUES ($1, 'legacy org', $2)", orgID, created); err != nil {
			return err
		}
		for user, role := range map[string]ownsandv1.Role{owner: ownsandv1.Role_ROLE_OWNER, admin: ownsandv1.Role_ROLE_ADMIN} {
			membership, err := uuidv7.NewString()
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, "INSERT INTO memberships (membership_id, organization_id, user_id, role, join_time) VALUES ($1, $2, $3, $4, $5)",
				membership, orgID, user, int16(role), created); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM organization_billing WHERE organization_id = $1", orgID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("status rows of the legacy organization = %d, %v, want 1", rows, err)
	}

	ownerClient := env.User(owner)
	b := billingStatus(t, ownerClient, orgID)
	if b.GetPhase() != billing.PhaseBlocked || b.GetLinked() || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED || !b.GetBlockedSince().AsTime().Equal(created) {
		t.Fatalf("status of the legacy organization = %v", b)
	}

	// A non-owner cannot link, and the owner can with the normal gates:
	// delino-accounts checks the billing account role.
	fake.AddAccount(billingAccountA, "Legacy account", map[string]accountsv1.BillingAccountRole{owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER, admin: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	link := &ownsandv1.LinkBillingAccountRequest{OrganizationId: orgID, BillingAccountId: billingAccountA}
	if _, err := env.User(admin).Billing.LinkBillingAccount(ctx, connect.NewRequest(link)); testenv.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("admin link of the legacy organization: %v", err)
	}
	resp, err := ownerClient.Billing.LinkBillingAccount(ctx, connect.NewRequest(link))
	if err != nil {
		t.Fatalf("owner link of the legacy organization: %v", err)
	}
	if resp.Msg.GetBilling().GetPhase() != billing.PhaseAllowed || !resp.Msg.GetBilling().GetLinked() || resp.Msg.GetBillingAccountName() != "Legacy account" {
		t.Fatalf("link response = %v", resp.Msg)
	}
	if account, _, ok := fake.Link(orgID); !ok || account != billingAccountA {
		t.Fatalf("fake link = %q, %v", account, ok)
	}
}

// linkAttemptFixture is an unlinked organization whose owner administers
// billingAccountA, on a fake delino-accounts that the test can make lose
// responses of the link call.
type linkAttemptFixture struct {
	// testCtx is the context of the test that created the fixture.
	testCtx context.Context
	env     *testenv.Env
	fake    *accountstest.Server
	org     *testenv.Org
}

func newLinkAttemptFixture(t *testing.T, owner string, opts ...testenv.Option) *linkAttemptFixture {
	t.Helper()
	env, fake := billingEnvWith(t, opts...)
	fake.AddAccount(billingAccountA, "Account of "+owner, map[string]accountsv1.BillingAccountRole{owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	return &linkAttemptFixture{testCtx: t.Context(), env: env, fake: fake, org: env.NewUnlinkedOrg(owner)}
}

func (f *linkAttemptFixture) link(c *testenv.Clients, account string) error {
	return billingStage(f.testCtx, billingFixtureTimeout, "link billing account", func(ctx context.Context) error {
		return f.linkWithContext(ctx, c, account)
	})
}

func (f *linkAttemptFixture) linkWithContext(ctx context.Context, c *testenv.Clients, account string) error {
	_, err := c.Billing.LinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.LinkBillingAccountRequest{OrganizationId: f.org.ID, BillingAccountId: account}))
	return err
}

func (f *linkAttemptFixture) unlink(c *testenv.Clients) error {
	return billingStage(f.testCtx, billingFixtureTimeout, "unlink billing account", func(ctx context.Context) error {
		_, err := c.Billing.UnlinkBillingAccount(ctx, connect.NewRequest(&ownsandv1.UnlinkBillingAccountRequest{OrganizationId: f.org.ID}))
		return err
	})
}

// loseLinkResponse makes delino-accounts commit every later link and fail
// the response, and returns the error that the owner's link call gets.
func (f *linkAttemptFixture) loseLinkResponse(t *testing.T) {
	t.Helper()
	f.fake.FailReply(accountstest.MethodLinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("response lost")))
	if err := f.link(f.org.OwnerClient, billingAccountA); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("link with a lost response: %v", err)
	}
	f.fake.FailReply(accountstest.MethodLinkOrganization, nil)
	f.wantRemoteLink(t, true)
	f.wantLocalLink(t, false)
	if a, p := f.rows(t); a != 1 || p != 1 {
		t.Fatalf("link attempt rows = %d of %d rows, want 1 of 1", a, p)
	}
}

// rows returns the number of link attempt rows and of all rows of
// billing_pending_unlinks of the organization.
func (f *linkAttemptFixture) rows(t *testing.T) (attempts, all int) {
	t.Helper()
	if err := billingStage(t.Context(), billingFixtureTimeout, "count the pending unlink rows", func(ctx context.Context) error {
		return f.env.DB.Pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE link_attempt_id IS NOT NULL), count(*)
			FROM billing_pending_unlinks WHERE organization_id = $1`, f.org.ID).Scan(&attempts, &all)
	}); err != nil {
		t.Fatal(err)
	}
	return attempts, all
}

func (f *linkAttemptFixture) wantRows(t *testing.T, attempts, all int) {
	t.Helper()
	if a, p := f.rows(t); a != attempts || p != all {
		t.Fatalf("link attempt rows = %d of %d rows, want %d of %d", a, p, attempts, all)
	}
}

func (f *linkAttemptFixture) wantRemoteLink(t *testing.T, want bool) {
	t.Helper()
	if _, _, ok := f.fake.Link(f.org.ID); ok != want {
		t.Fatalf("delino-accounts link = %v, want %v", ok, want)
	}
}

func (f *linkAttemptFixture) wantLocalLink(t *testing.T, want bool) {
	t.Helper()
	if b := billingStatus(t, f.org.OwnerClient, f.org.ID); b.GetLinked() != want {
		t.Fatalf("local link = %v, want %v (%v)", b.GetLinked(), want, b)
	}
}

// restart returns a status cache over the same database, like the one of a
// restarted instance; it has no memory of the attempt.
func (f *linkAttemptFixture) restart() *billing.Statuses {
	return billing.NewStatuses(billing.StatusOptions{DB: f.env.DB, Logger: testenv.Discard(), Now: f.env.Clock.Now, Client: f.fake.Client(),
		Timing: &billing.StatusTiming{Poll: time.Hour, Tick: time.Hour, UnlinkBackoffMin: time.Second, UnlinkBackoffMax: 5 * time.Minute}})
}

// TestBillingLinkLostResponseIsReconciled checks that a link whose response
// delino-accounts lost stays recorded across a restart, that the lease
// holder removes the unconfirmed remote link, and that a retry then links.
func TestBillingLinkLostResponseIsReconciled(t *testing.T) {
	t.Parallel()
	f := newLinkAttemptFixture(t, "ivy")
	ctx := billingContext(t)
	f.loseLinkResponse(t)

	// The restarted instance waits until the recovery deadline, even after
	// the ordinary first back-off.
	restarted := f.restart()
	if err := restarted.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, true)
	f.env.Clock.Advance(2 * time.Second)
	if err := restarted.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	f.wantRows(t, 1, 1)
	f.wantRemoteLink(t, true)
	f.env.Clock.Advance(time.Minute)
	if err := restarted.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, false)
	f.wantRows(t, 0, 0)
	f.wantLocalLink(t, false)

	// The authorized retry recovers the link.
	if err := f.link(f.org.OwnerClient, billingAccountA); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, true)
	f.wantLocalLink(t, true)
	f.wantRows(t, 0, 0)
	if b := billingStatus(t, f.org.OwnerClient, f.org.ID); b.GetPhase() != billing.PhaseAllowed {
		t.Fatalf("status after the retry = %v", b)
	}
}

// TestBillingLinkLostResponseRetryRecovers checks that an authorized retry
// of the same account recovers the link after the deadline.
func TestBillingLinkLostResponseRetryRecovers(t *testing.T) {
	t.Parallel()
	f := newLinkAttemptFixture(t, "jack")
	f.loseLinkResponse(t)
	if err := f.link(f.org.OwnerClient, billingAccountA); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("retry during recovery grace: %v, want unavailable", err)
	}
	f.wantRows(t, 1, 1)
	f.env.Clock.Advance(time.Minute)
	if err := f.link(f.org.OwnerClient, billingAccountA); err != nil {
		t.Fatalf("retry: %v", err)
	}
	f.wantRemoteLink(t, true)
	f.wantLocalLink(t, true)
	f.wantRows(t, 0, 0)
	// The unconfirmed link was removed first, then linked again.
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 1 {
		t.Fatalf("UnlinkOrganization calls = %d, want 1", n)
	}
	// Nothing is left for the lease holder to remove.
	f.env.Clock.Advance(time.Hour)
	if err := f.restart().RetryPendingUnlinks(billingContext(t)); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, true)
}

// TestBillingLinkLostResponseThenRejectedRetry checks that a retry that
// delino-accounts rejects leaves neither a local link nor the unconfirmed
// remote link of the earlier attempt.
func TestBillingLinkLostResponseThenRejectedRetry(t *testing.T) {
	t.Parallel()
	f := newLinkAttemptFixture(t, "kim")
	f.loseLinkResponse(t)
	f.env.Clock.Advance(time.Minute)
	// The owner is only a viewer of the billing account now.
	f.fake.AddAccount(billingAccountA, "Account of kim", map[string]accountsv1.BillingAccountRole{f.org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_VIEWER})
	if err := f.link(f.org.OwnerClient, billingAccountA); testenv.Code(err) != connect.CodePermissionDenied && testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("rejected retry: %v", err)
	}
	f.wantRemoteLink(t, false)
	f.wantLocalLink(t, false)
	f.wantRows(t, 0, 0)
}

// TestBillingUnlinkRemovesUnconfirmedLink checks that an explicit unlink
// removes the remote link of an attempt that has no cached account ID, and
// stays idempotent: a repeated unlink confirms with delino-accounts again,
// even though no record is left.
func TestBillingUnlinkRemovesUnconfirmedLink(t *testing.T) {
	t.Parallel()
	// Only the owner RPC may remove the expired attempt: the status worker
	// would otherwise confirm the unlink on a held lease before the RPC.
	f := newLinkAttemptFixture(t, "lena", manualUnlinkRetry)
	f.loseLinkResponse(t)
	f.env.Clock.Advance(time.Minute)
	f.wantRows(t, 1, 1)
	f.wantRemoteLink(t, true)
	before := f.fake.Calls(accountstest.MethodUnlinkOrganization)
	if err := f.unlink(f.org.OwnerClient); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, false)
	f.wantRows(t, 0, 0)
	f.wantLocalLink(t, false)
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != before+1 {
		t.Fatalf("UnlinkOrganization calls = %d, want %d", n, before+1)
	}
	// A second unlink has no record to work off, but still confirms with
	// delino-accounts.
	if err := f.unlink(f.org.OwnerClient); err != nil {
		t.Fatal(err)
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != before+2 {
		t.Fatalf("UnlinkOrganization calls after a repeated unlink = %d, want %d", n, before+2)
	}
	f.wantRows(t, 0, 0)
	// A failed unlink keeps the record as pending cleanup.
	f2 := newLinkAttemptFixture(t, "lena2", manualUnlinkRetry)
	f2.loseLinkResponse(t)
	f2.env.Clock.Advance(time.Minute)
	f2.wantRows(t, 1, 1)
	f2.wantRemoteLink(t, true)
	f2.fake.Fail(accountstest.MethodUnlinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	if err := f2.unlink(f2.org.OwnerClient); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("unlink while delino-accounts is down: %v", err)
	}
	f2.wantRows(t, 0, 1)
	f2.wantRemoteLink(t, true)
}

// TestBillingTransferAndDeletionRemoveUnconfirmedLink checks that an
// ownership transfer and an organization deletion remove the remote link of
// an attempt that has no cached account ID.
func TestBillingTransferAndDeletionRemoveUnconfirmedLink(t *testing.T) {
	t.Parallel()
	ctx := billingContext(t)
	f := newLinkAttemptFixture(t, "mona")
	f.loseLinkResponse(t)
	if _, err := f.org.OwnerClient.Organization.TransferOwnership(ctx, connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: f.org.ID, UserId: f.org.Admin})); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, true)
	f.wantRows(t, 0, 1)
	f.env.Clock.Advance(time.Minute)
	if err := f.restart().RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, false)
	f.wantRows(t, 0, 0)

	g := newLinkAttemptFixture(t, "nora")
	g.loseLinkResponse(t)
	if _, err := g.org.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: g.org.ID})); err != nil {
		t.Fatal(err)
	}
	g.wantRemoteLink(t, true)
	g.wantRows(t, 0, 1)
	g.env.Clock.Advance(time.Minute)
	if err := g.restart().RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	g.wantRemoteLink(t, false)
	g.wantRows(t, 0, 0)

	// A deletion while delino-accounts is down keeps the record, which the
	// lease holder works off later; the organization row is gone.
	h := newLinkAttemptFixture(t, "olga")
	h.loseLinkResponse(t)
	h.env.Clock.Advance(time.Minute)
	h.fake.Fail(accountstest.MethodUnlinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	if _, err := h.org.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: h.org.ID})); err != nil {
		t.Fatal(err)
	}
	h.wantRemoteLink(t, true)
	h.wantRows(t, 0, 1)
	h.fake.Fail(accountstest.MethodUnlinkOrganization, nil)
	h.env.Clock.Advance(time.Hour)
	if err := h.restart().RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	h.wantRemoteLink(t, false)
	h.wantRows(t, 0, 0)
}

// TestBillingLinkLocalCommitFailure checks that a local statement or commit
// failure leaves an accepted Accounts link available for reconciliation.
func TestBillingLinkLocalCommitFailure(t *testing.T) {
	t.Parallel()
	for _, fault := range []struct {
		stage   string
		trigger string
	}{
		{
			stage: "statement",
			trigger: `CREATE TRIGGER fail_billing_link BEFORE UPDATE ON organization_billing
				FOR EACH ROW WHEN (OLD.billing_account_id IS NULL AND NEW.billing_account_id IS NOT NULL)
				EXECUTE FUNCTION fail_billing_link()`,
		},
		{
			stage: "commit",
			trigger: `CREATE CONSTRAINT TRIGGER fail_billing_link AFTER UPDATE ON organization_billing DEFERRABLE INITIALLY DEFERRED
				FOR EACH ROW WHEN (OLD.billing_account_id IS NULL AND NEW.billing_account_id IS NOT NULL)
				EXECUTE FUNCTION fail_billing_link()`,
		},
	} {
		t.Run(fault.stage, func(t *testing.T) {
			f := newLinkAttemptFixture(t, "pia")
			ctx := billingContext(t)
			// PostgreSQL reports the command that fired the trigger. In the
			// deferred case, COMMIT can fire it only after the update succeeds.
			for _, stmt := range []string{
				`CREATE FUNCTION fail_billing_link() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					RAISE EXCEPTION 'injected billing link failure during %',
						CASE WHEN lower(current_query()) = 'commit' THEN 'commit' ELSE 'statement' END;
				END $$`,
				fault.trigger,
			} {
				if _, err := f.env.DB.Pool.Exec(ctx, stmt); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.link(f.org.OwnerClient, billingAccountA); testenv.Code(err) != connect.CodeInternal {
				t.Fatalf("link with a failing local %s: %v", fault.stage, err)
			}
			logs := f.env.Logs.String()
			if want := "injected billing link failure during " + fault.stage; !strings.Contains(logs, want) {
				t.Fatalf("link error log does not contain %q:\n%s", want, logs)
			}
			f.wantRemoteLink(t, true)
			f.wantLocalLink(t, false)
			f.wantRows(t, 1, 1)

			// Finalization failed and cleared the call deadline. The live remote
			// link is eligible for cleanup, so its status does not stop the poll.
			pollBilling(t, f.env)
			if cursor, _ := f.pollCheckpoint(t); cursor != f.fake.Status(f.org.ID).GetSequence() {
				t.Fatalf("cursor after failed link finalization = %d, want %d", cursor, f.fake.Status(f.org.ID).GetSequence())
			}
			f.wantLocalLink(t, false)

			// After a restart the lease holder removes the unconfirmed link.
			f.env.Clock.Advance(2 * time.Second)
			if err := f.restart().RetryPendingUnlinks(ctx); err != nil {
				t.Fatal(err)
			}
			f.wantRemoteLink(t, false)
			f.wantRows(t, 0, 0)

			f.wantLocalLink(t, false)

			// A retry succeeds after the trigger is removed.
			if _, err := f.env.DB.Pool.Exec(ctx, "DROP TRIGGER fail_billing_link ON organization_billing"); err != nil {
				t.Fatal(err)
			}
			if err := f.link(f.org.OwnerClient, billingAccountA); err != nil {
				t.Fatal(err)
			}
			f.wantRemoteLink(t, true)
			f.wantLocalLink(t, true)
			f.wantRows(t, 0, 0)
		})
	}
}

func TestBillingLinkGatewayRejectionKeepsAttempt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, contentType, body string
	}{
		{"plain", "text/plain", "Forbidden"},
		{"json", "application/json", `{"message":"Forbidden"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := accountstest.New(t, nil)
			var calls atomic.Int32
			mux := http.NewServeMux()
			mux.HandleFunc("POST "+accountsv1connect.UsageServiceLinkOrganizationProcedure, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(tc.body))
			})
			gateway := httptest.NewServer(mux)
			t.Cleanup(gateway.Close)
			f := newLinkAttemptFixture(t, "gateway-owner", func(o *app.Options) {
				tokens := accounts.NewTokenSource(accounts.TokenConfig{
					Endpoint: fake.TokenEndpoint, ClientID: accountstest.ClientID, ClientSecret: accountstest.ClientSecret,
				})
				o.UsageClient = accounts.NewUsageClient(gateway.Client(), gateway.URL, tokens)
			})

			wantDeadline := f.env.Clock.Now().Add(30 * time.Second).Truncate(time.Microsecond)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			err := f.linkWithContext(ctx, f.org.OwnerClient, billingAccountA)
			if testenv.Code(err) != connect.CodeUnavailable {
				t.Errorf("link through %s gateway: %v, want unavailable", tc.name, err)
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("gateway received %d link calls, want 1", got)
			}
			var attemptID string
			var deadline, nextAttempt time.Time
			err = f.env.DB.Pool.QueryRow(ctx, `SELECT link_attempt_id::text, link_call_deadline, next_attempt_time
				FROM billing_pending_unlinks WHERE organization_id = $1 AND billing_account_id = $2`,
				f.org.ID, billingAccountA).Scan(&attemptID, &deadline, &nextAttempt)
			if err != nil {
				t.Fatalf("read durable link attempt: %v", err)
			}
			if attemptID == "" || !deadline.Equal(wantDeadline) || !nextAttempt.Equal(wantDeadline) {
				t.Fatalf("link attempt %q has deadline %v and reconciliation time %v, want both times %v",
					attemptID, deadline, nextAttempt, wantDeadline)
			}
			f.wantLocalLink(t, false)
		})
	}
}

// TestBillingLinkDefinitiveFailureLeavesNothing checks that a link that
// delino-accounts rejects leaves no record and sends no unlink.
func TestBillingLinkDefinitiveFailureLeavesNothing(t *testing.T) {
	t.Parallel()
	f := newLinkAttemptFixture(t, "quin")
	f.fake.AddAccount(billingAccountC, "Viewed", map[string]accountsv1.BillingAccountRole{f.org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_VIEWER})
	for _, tc := range []struct {
		account string
		want    connect.Code
	}{
		{billingAccountC, connect.CodePermissionDenied},
		{"01900000-0000-7000-8000-00000000ffff", connect.CodeNotFound},
	} {
		if err := f.link(f.org.OwnerClient, tc.account); testenv.Code(err) != tc.want {
			t.Fatalf("link %s: %v, want %v", tc.account, err, tc.want)
		}
		f.wantRows(t, 0, 0)
		f.wantLocalLink(t, false)
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 0 {
		t.Fatalf("UnlinkOrganization calls = %d, want none", n)
	}
	// The record of a rejected repeat link of the linked account does not
	// remove the working link.
	if err := f.link(f.org.OwnerClient, billingAccountA); err != nil {
		t.Fatal(err)
	}
	f.fake.AddAccount(billingAccountA, "Account of quin", map[string]accountsv1.BillingAccountRole{f.org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_VIEWER})
	if err := f.link(f.org.OwnerClient, billingAccountA); testenv.Code(err) != connect.CodePermissionDenied && testenv.Code(err) != connect.CodeNotFound {
		t.Fatalf("rejected repeat link: %v", err)
	}
	f.wantRemoteLink(t, true)
	f.wantLocalLink(t, true)
	f.wantRows(t, 0, 0)
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 0 {
		t.Fatalf("UnlinkOrganization calls = %d, want none", n)
	}
}

// TestBillingLinkStaleCompletionDoesNothing checks that the completion of an
// old link attempt cannot record a link after a newer authorized operation
// took the attempt over, and that no unlink overtakes the running call.
func TestBillingLinkStaleCompletionDoesNothing(t *testing.T) {
	t.Parallel()
	f := newLinkAttemptFixture(t, "rosa")
	ctx := billingContext(t)
	// RetryPendingUnlinks is lease-gated and returns without work while the
	// instance still acquires the lease, so wait before staging the retry.
	f.env.WaitForLease()
	gate := f.fake.Hold(accountstest.MethodLinkOrganization)
	t.Cleanup(gate.Release)
	done := make(chan error, 1)
	go func() { done <- f.link(f.org.OwnerClient, billingAccountA) }()
	gate.WaitForEntry(t, done)
	f.wantRows(t, 1, 1)

	// While the call runs, other link operations wait for it.
	if err := f.link(f.org.OwnerClient, billingAccountA); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("second link while the first runs: %v", err)
	}
	if err := f.unlink(f.org.OwnerClient); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("unlink while the link runs: %v", err)
	}
	f.wantRows(t, 1, 1)

	// An ownership transfer is not refused: it takes the attempt over, and
	// its unlink waits for the running call.
	if _, err := f.org.OwnerClient.Organization.TransferOwnership(ctx, connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: f.org.ID, UserId: f.org.Admin})); err != nil {
		t.Fatal(err)
	}
	f.wantRows(t, 0, 1)
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 0 {
		t.Fatalf("an unlink overtook the running link call: %d calls", n)
	}

	// The old call lands and its completion records nothing.
	gate.Release()
	if err := gate.WaitForResult(t, done); testenv.Code(err) != connect.CodeAborted {
		t.Fatalf("stale completion: %v, want aborted", err)
	}
	f.wantLocalLink(t, false)
	f.wantRemoteLink(t, true)
	if err := f.env.App.Billing.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, true) // not due before the call deadline

	// After the deadline, the pending unlink removes the link that the old
	// call created.
	f.env.Clock.Advance(time.Minute)
	if err := f.env.App.Billing.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, false)
	f.wantRows(t, 0, 0)
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 1 {
		t.Fatalf("UnlinkOrganization calls = %d, want 1", n)
	}

	// The new owner links afterwards.
	newOwner := f.env.User(f.org.Admin)
	f.fake.AddAccount(billingAccountB, "New owner", map[string]accountsv1.BillingAccountRole{f.org.Admin: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	if err := f.link(newOwner, billingAccountB); err != nil {
		t.Fatal(err)
	}
	if account, _, ok := f.fake.Link(f.org.ID); !ok || account != billingAccountB {
		t.Fatalf("remote link after the new owner's link = %q, %v", account, ok)
	}
}

// TestBillingTakeoverGuardBlocksOwnerRequests checks that the guard of a
// taken-over link attempt holds for the synchronous paths too: while the
// call of the old attempt can still be running, an unlink or a replacement
// link of the new owner sends no UnlinkOrganization and keeps the pending
// cleanup row; once the guard expires, the next request removes the old
// remote link and the new owner links.
func TestBillingTakeoverGuardBlocksOwnerRequests(t *testing.T) {
	t.Parallel()
	f := newLinkAttemptFixture(t, "tess")
	ctx := billingContext(t)
	gate := f.fake.Hold(accountstest.MethodLinkOrganization)
	t.Cleanup(gate.Release)
	done := make(chan error, 1)
	go func() { done <- f.link(f.org.OwnerClient, billingAccountA) }()
	gate.WaitForEntry(t, done)
	if _, err := f.org.OwnerClient.Organization.TransferOwnership(ctx, connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: f.org.ID, UserId: f.org.Admin})); err != nil {
		t.Fatal(err)
	}
	f.wantRows(t, 0, 1)
	var guard *time.Time
	if err := f.env.DB.Pool.QueryRow(ctx, "SELECT unlink_not_before FROM billing_pending_unlinks WHERE organization_id = $1", f.org.ID).Scan(&guard); err != nil {
		t.Fatal(err)
	}
	if guard == nil || !guard.After(f.env.Clock.Now()) {
		t.Fatalf("unlink_not_before = %v, want a time after now", guard)
	}

	newOwner := f.env.User(f.org.Admin)
	f.fake.AddAccount(billingAccountB, "New owner", map[string]accountsv1.BillingAccountRole{f.org.Admin: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	for i := 0; i < 2; i++ {
		if err := f.unlink(newOwner); testenv.Code(err) != connect.CodeUnavailable {
			t.Fatalf("unlink in the grace period: %v, want unavailable", err)
		}
		if err := f.link(newOwner, billingAccountB); testenv.Code(err) != connect.CodeUnavailable {
			t.Fatalf("replacement link in the grace period: %v, want unavailable", err)
		}
		f.env.Clock.Advance(10 * time.Second) // still inside the 30-second guard of a running call
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 0 {
		t.Fatalf("UnlinkOrganization calls in the grace period = %d, want 0", n)
	}
	f.wantRows(t, 0, 1)

	// The old call lands; its completion cannot record the link.
	gate.Release()
	if err := gate.WaitForResult(t, done); testenv.Code(err) != connect.CodeAborted {
		t.Fatalf("old completion: %v, want aborted", err)
	}
	f.wantLocalLink(t, false)
	f.wantRemoteLink(t, true)
	if err := f.unlink(newOwner); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("unlink before the guard expired: %v, want unavailable", err)
	}
	f.wantRows(t, 0, 1)

	// After the guard expired, the new owner's link sends the old unlink and links.
	f.env.Clock.Advance(time.Minute)
	if err := f.link(newOwner, billingAccountB); err != nil {
		t.Fatal(err)
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 1 {
		t.Fatalf("UnlinkOrganization calls after the guard expired = %d, want 1", n)
	}
	if account, _, ok := f.fake.Link(f.org.ID); !ok || account != billingAccountB {
		t.Fatalf("remote link = %q, %v, want the new owner's account", account, ok)
	}
	f.wantRows(t, 0, 0)
}

// holdPendingUnlinkOfNewOwner leaves a due pending unlink of a lost link
// attempt of the organization and returns the gate that holds its
// UnlinkOrganization call and a channel for the result of the new owner's
// link of billingAccountB, which has to send that unlink first inside its
// first transaction. The fixture has to be built with manualUnlinkRetry: the
// status worker would otherwise take the due row, or reach the gate, before
// the link does, and the gate would report the worker's arrival as the link's.
func (f *linkAttemptFixture) holdPendingUnlinkOfNewOwner(t *testing.T) (*accountstest.Gate, <-chan error) {
	t.Helper()
	f.loseLinkResponse(t)
	f.env.Clock.Advance(time.Minute)
	f.fake.Fail(accountstest.MethodUnlinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	if err := billingStage(t.Context(), billingFixtureTimeout, "transfer the ownership", func(ctx context.Context) error {
		_, err := f.org.OwnerClient.Organization.TransferOwnership(ctx, connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: f.org.ID, UserId: f.org.Admin}))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.fake.Fail(accountstest.MethodUnlinkOrganization, nil)
	f.wantRemoteLink(t, true)
	f.wantRows(t, 0, 1)
	f.env.Clock.Advance(time.Hour)
	f.fake.AddAccount(billingAccountB, "New owner", map[string]accountsv1.BillingAccountRole{f.org.Admin: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	gate := f.fake.Hold(accountstest.MethodUnlinkOrganization)
	t.Cleanup(gate.Release)
	done := make(chan error, 1)
	go func() { done <- f.link(f.env.User(f.org.Admin), billingAccountB) }()
	gate.WaitForEntry(t, done)
	// The held call is the link's own cleanup of the original pending row.
	f.wantRows(t, 0, 1)
	return gate, done
}

// TestBillingLinkExpiredBeforeDispatchStartsNoCall checks that a link whose
// first transaction took longer than the call window starts no
// LinkOrganization call: the persisted call deadline no longer protects a
// call that starts now from the cleanup worker. The attempt row is removed
// because no call was made, and a prompt retry links.
func TestBillingLinkExpiredBeforeDispatchStartsNoCall(t *testing.T) {
	t.Parallel()
	f, advanceAfterInsert, _ := newLinkAttemptFixtureAdvancingAfterInsert(t, "uma")
	gate, done := f.holdPendingUnlinkOfNewOwner(t)
	linkCalls := f.fake.Calls(accountstest.MethodLinkOrganization)
	// The attempt is recorded after the pending unlink, but the rest of the
	// first transaction takes a minute: the recorded deadline is then older
	// than the call window when the call would start.
	advanceAfterInsert(time.Minute)
	gate.Release()
	if err := gate.WaitForResult(t, done); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("link after a delayed first transaction: %v, want unavailable", err)
	}
	if n := f.fake.Calls(accountstest.MethodLinkOrganization); n != linkCalls {
		t.Fatalf("LinkOrganization calls = %d, want %d: a call started from an expired attempt", n, linkCalls)
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != 2 {
		t.Fatalf("UnlinkOrganization calls = %d, want 2 (the failed one and the one that the link sent first)", n)
	}
	f.wantRows(t, 0, 0)
	f.wantRemoteLink(t, false)
	f.wantLocalLink(t, false)

	// A prompt link of the same request completes normally.
	if err := f.link(f.env.User(f.org.Admin), billingAccountB); err != nil {
		t.Fatal(err)
	}
	if account, _, ok := f.fake.Link(f.org.ID); !ok || account != billingAccountB {
		t.Fatalf("remote link = %q, %v, want the new owner's account", account, ok)
	}
	f.wantRows(t, 0, 0)
}

// TestBillingLinkBoundsCallToRemainingWindow holds the Accounts link before
// it takes effect. The OwnSand call times out within the remaining dispatch
// window, and cleanup waits for the persisted deadline to protect the late link.
func TestBillingLinkBoundsCallToRemainingWindow(t *testing.T) {
	t.Parallel()
	f, advanceAfterInsert, recorder := newLinkAttemptFixtureAdvancingAfterInsert(t, "vera")
	ctx := billingContext(t)
	gate, done := f.holdPendingUnlinkOfNewOwner(t)
	// The attempt deadline starts when the pending unlink has finished, so
	// the clock does not move before the attempt row is written.
	start := f.env.Clock.Now()
	// Only one second of the 15-second dispatch window remains when the
	// attempt row has been written.
	advanceAfterInsert(billing.LinkCallTimeout - time.Second)
	linkGate := f.fake.Hold(accountstest.MethodLinkOrganization)
	t.Cleanup(linkGate.Release)
	// Forget the call of the lost earlier attempt; only the new one counts.
	recorder.reset()
	gate.Release()
	// Wait for completion so the entry check also covers a delayed observer.
	// The gate buffers the entry notification even if the caller times out.
	result := linkGate.WaitForResult(t, done)
	select {
	case <-linkGate.Entered:
	default:
		t.Fatalf("worker completed before LinkOrganization entered the gate (result: %v)", result)
	}
	if testenv.Code(result) != connect.CodeUnavailable {
		t.Fatalf("link with a stalled call: %v, want unavailable", result)
	}
	// The watchdog above only bounds the wait. The call itself must carry the
	// remaining window as its timeout, not the full call timeout.
	record := recorder.snapshot()
	if record.calls != 1 {
		t.Fatalf("recorded Accounts link calls = %d, want 1", record.calls)
	}
	if budget := record.firstBudget; budget <= 0 || budget > time.Second {
		t.Errorf("Accounts call budget = %v, want (0, %v]: the remaining dispatch window", budget, time.Second)
	}

	// Move past the ordinary first retry delay while Accounts still holds
	// the link. A restarted worker and the new owner must both leave the
	// recovery row in place and send no unlink.
	restarted := f.restart()
	unlinkCalls := f.fake.Calls(accountstest.MethodUnlinkOrganization)
	f.env.Clock.Advance(2 * time.Second)
	if err := restarted.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.unlink(f.env.User(f.org.Admin)); testenv.Code(err) != connect.CodeUnavailable {
		t.Errorf("owner unlink during recovery grace: %v, want unavailable", err)
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != unlinkCalls {
		t.Errorf("UnlinkOrganization calls during recovery grace = %d, want %d", n, unlinkCalls)
	}
	f.wantRows(t, 1, 1)
	f.wantRemoteLink(t, false)

	linkGate.Release()
	testenv.Eventually(t, "late Accounts link", func() bool {
		account, _, ok := f.fake.Link(f.org.ID)
		return ok && account == billingAccountB
	})
	// Even a visible remote link remains protected until the deadline.
	cutoff := start.Add(billing.LinkCallTimeout + 15*time.Second).Truncate(time.Microsecond)
	f.env.Clock.Advance(cutoff.Sub(f.env.Clock.Now()) - time.Microsecond)
	if err := restarted.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, true)
	f.wantRows(t, 1, 1)

	f.env.Clock.Advance(time.Microsecond)
	if err := restarted.RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, false)
	f.wantRows(t, 0, 0)
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != unlinkCalls+1 {
		t.Fatalf("UnlinkOrganization calls after recovery grace = %d, want %d", n, unlinkCalls+1)
	}
}

// linkUpstreamOnly links the organization to billingAccountA on
// delino-accounts without any local trace: no cached link and no record, as a
// link that an earlier release lost.
func (f *linkAttemptFixture) linkUpstreamOnly(t *testing.T) {
	t.Helper()
	if err := billingStage(t.Context(), billingFixtureTimeout, "link on delino-accounts only", func(ctx context.Context) error {
		_, err := f.fake.Client().LinkOrganization(ctx, connect.NewRequest(&accountsv1.LinkOrganizationRequest{
			Service: billing.ServiceID, OrganizationId: f.org.ID, BillingAccountId: billingAccountA, UserId: f.org.Owner, OrganizationName: "untraced"}))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, true)
	f.wantLocalLink(t, false)
	f.wantRows(t, 0, 0)
}

// TestBillingUnlinkRemovesUntracedLink checks that an owner's unlink removes
// a link that delino-accounts holds although OwnSand has neither a cached
// link nor a record, fails while delino-accounts cannot confirm, is
// repeatable, lets the owner link another billing account afterwards, and
// that a caller without the owner role triggers no upstream unlink.
func TestBillingUnlinkRemovesUntracedLink(t *testing.T) {
	t.Parallel()
	f := newLinkAttemptFixture(t, "ruth")
	f.fake.AddAccount(billingAccountB, "Second of ruth", map[string]accountsv1.BillingAccountRole{f.org.Owner: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	f.linkUpstreamOnly(t)
	calls := f.fake.Calls(accountstest.MethodUnlinkOrganization)

	// A caller without the owner role sends nothing upstream.
	if err := f.unlink(f.env.User(f.org.Admin)); testenv.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("unlink by an admin: %v", err)
	}
	if err := f.unlink(f.env.User(f.org.Member)); testenv.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("unlink by a member: %v", err)
	}
	if n := f.fake.Calls(accountstest.MethodUnlinkOrganization); n != calls {
		t.Fatalf("UnlinkOrganization calls after unauthorized unlinks = %d, want %d", n, calls)
	}
	f.wantRemoteLink(t, true)

	// While delino-accounts cannot confirm, the RPC fails and nothing stays
	// recorded locally.
	f.fake.Fail(accountstest.MethodUnlinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	if err := f.unlink(f.org.OwnerClient); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("unlink while delino-accounts is down: %v", err)
	}
	f.wantRemoteLink(t, true)
	f.wantRows(t, 0, 0)
	f.fake.Fail(accountstest.MethodUnlinkOrganization, nil)

	// The unlink removes the untraced link, and repeating it succeeds.
	for range 2 {
		if err := f.unlink(f.org.OwnerClient); err != nil {
			t.Fatal(err)
		}
		f.wantRemoteLink(t, false)
		f.wantRows(t, 0, 0)
	}
	if err := f.link(f.org.OwnerClient, billingAccountB); err != nil {
		t.Fatalf("link another billing account after the unlink: %v", err)
	}
	f.wantRemoteLink(t, true)
	f.wantLocalLink(t, true)
}

// TestBillingTransferAndDeletionRemoveUntracedLink checks that an ownership
// transfer and an organization deletion record a durable pending unlink by
// organization ID when the former billing account is unknown, that the
// pending unlink survives a failure and a restart and drains before the new
// owner's link, and that a retry that runs after the new owner linked
// removes nothing of the new link.
func TestBillingTransferAndDeletionRemoveUntracedLink(t *testing.T) {
	t.Parallel()
	ctx := billingContext(t)
	// Transfer: the unlink works at once.
	f := newLinkAttemptFixture(t, "sara")
	f.linkUpstreamOnly(t)
	if _, err := f.org.OwnerClient.Organization.TransferOwnership(ctx, connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: f.org.ID, UserId: f.org.Admin})); err != nil {
		t.Fatal(err)
	}
	f.wantRemoteLink(t, false)
	f.wantRows(t, 0, 0)

	// Transfer while delino-accounts is down: the row has no billing account,
	// survives a restart and blocks the new owner's link until it is sent.
	g := newLinkAttemptFixture(t, "tara")
	g.fake.AddAccount(billingAccountB, "New owner", map[string]accountsv1.BillingAccountRole{g.org.Admin: accountsv1.BillingAccountRole_BILLING_ACCOUNT_ROLE_OWNER})
	g.linkUpstreamOnly(t)
	g.fake.Fail(accountstest.MethodUnlinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	if _, err := g.org.OwnerClient.Organization.TransferOwnership(ctx, connect.NewRequest(&ownsandv1.TransferOwnershipRequest{OrganizationId: g.org.ID, UserId: g.org.Admin})); err != nil {
		t.Fatal(err)
	}
	g.wantRemoteLink(t, true)
	g.wantRows(t, 0, 1)
	var account *string
	if err := g.env.DB.Pool.QueryRow(ctx, "SELECT billing_account_id::text FROM billing_pending_unlinks WHERE organization_id = $1", g.org.ID).Scan(&account); err != nil || account != nil {
		t.Fatalf("billing_account_id of the pending unlink = %v, %v; want NULL", account, err)
	}
	newOwner := g.env.User(g.org.Admin)
	linkB := connect.NewRequest(&ownsandv1.LinkBillingAccountRequest{OrganizationId: g.org.ID, BillingAccountId: billingAccountB})
	if _, err := newOwner.Billing.LinkBillingAccount(ctx, linkB); testenv.Code(err) != connect.CodeUnavailable {
		t.Fatalf("link with a pending unlink while delino-accounts is down: %v", err)
	}
	g.fake.Fail(accountstest.MethodUnlinkOrganization, nil)
	g.env.Clock.Advance(time.Hour)
	if err := g.restart().RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	g.wantRemoteLink(t, false)
	g.wantRows(t, 0, 0)
	if _, err := newOwner.Billing.LinkBillingAccount(ctx, linkB); err != nil {
		t.Fatalf("new owner link: %v", err)
	}
	// A retry pass after the new link has no row left and removes nothing.
	g.env.Clock.Advance(time.Hour)
	if err := g.restart().RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	if account, _, ok := g.fake.Link(g.org.ID); !ok || account != billingAccountB {
		t.Fatalf("the new owner's link after a retry pass = %q, %v", account, ok)
	}

	// Deletion while delino-accounts is down: the row outlives the
	// organization and the lease holder removes the untraced link.
	h := newLinkAttemptFixture(t, "ursa")
	h.linkUpstreamOnly(t)
	h.fake.Fail(accountstest.MethodUnlinkOrganization, connect.NewError(connect.CodeUnavailable, errors.New("down")))
	if _, err := h.org.OwnerClient.Organization.DeleteOrganization(ctx, connect.NewRequest(&ownsandv1.DeleteOrganizationRequest{OrganizationId: h.org.ID})); err != nil {
		t.Fatal(err)
	}
	h.wantRemoteLink(t, true)
	h.wantRows(t, 0, 1)
	h.fake.Fail(accountstest.MethodUnlinkOrganization, nil)
	h.env.Clock.Advance(time.Hour)
	if err := h.restart().RetryPendingUnlinks(ctx); err != nil {
		t.Fatal(err)
	}
	h.wantRemoteLink(t, false)
	h.wantRows(t, 0, 0)
}
