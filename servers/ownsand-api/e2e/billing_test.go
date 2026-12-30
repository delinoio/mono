// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	ownsand "github.com/delinoio/mono/go/ownsand"
	"github.com/delinoio/mono/go/ownsand/relaybinding"
	"github.com/delinoio/mono/go/uuidv7"
	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// billingReason returns the billing reason of err and checks the error
// shape: resource_exhausted and an ErrorDetail whose message links to
// https://accounts.delino.io.
func billingReason(t *testing.T, err error) ownsandv1.BillingReason {
	t.Helper()
	var ce *connect.Error
	if !errors.As(err, &ce) || ce.Code() != connect.CodeResourceExhausted {
		t.Fatalf("want a billing error, got %v", err)
	}
	for _, d := range ce.Details() {
		v, derr := d.Value()
		if derr != nil {
			continue
		}
		if detail, ok := v.(*ownsandv1.ErrorDetail); ok {
			if !strings.Contains(detail.GetMessage(), "https://accounts.delino.io") || detail.GetRetryAfter() != nil {
				t.Fatalf("billing detail = %v", detail)
			}
			return detail.GetBillingReason()
		}
	}
	t.Fatalf("billing error without an ErrorDetail: %v", err)
	return 0
}

// missingLogMessages scans the log lines once, under one lock, and returns
// the messages in msgs that the process name did not log as a JSON record, in
// the order of msgs. The scan observes the lines at the moment it holds the
// lock, which can be long after it started, so it checks ctx under the lock:
// when ctx has ended, or when the deadline of ctx has passed, it returns
// ok == false and no result, because the scan then describes the state after
// the end of the wait and not the state at it. The deadline is compared with
// the clock on its own, because the timer that cancels ctx can fire after the
// deadline, and ctx.Err() is still nil in that gap.
func (l *logSink) missingLogMessages(ctx context.Context, name string, msgs []string) (missing []string, ok bool) {
	prefix := name + ": "
	l.mu.Lock()
	defer l.mu.Unlock()
	if ctx.Err() != nil {
		return nil, false
	}
	if deadline, hasDeadline := ctx.Deadline(); hasDeadline && !time.Now().Before(deadline) {
		return nil, false
	}
	logged := make(map[string]bool, len(msgs))
	for _, line := range l.lines {
		text, found := strings.CutPrefix(line, prefix)
		if !found {
			continue
		}
		var event struct {
			Msg string `json:"msg"`
		}
		if json.Unmarshal([]byte(text), &event) == nil {
			logged[event.Msg] = true
		}
	}
	for _, msg := range msgs {
		if !logged[msg] {
			missing = append(missing, msg)
		}
	}
	return missing, true
}

const (
	// logWaitBudget bounds how long requireLogMessages waits for the log
	// records of a child process. The scanner goroutine of the logSink stores
	// a record some time after the process wrote it, so a test that checks
	// right after its functional checks must wait for the record.
	logWaitBudget = 10 * time.Second
	// logWaitInterval is the polling interval of waitForLogMessages.
	logWaitInterval = 25 * time.Millisecond
)

// waitForLogMessages polls until the process name logged a JSON record for
// every message in msgs, for at most budget or until ctx ends. It returns the
// messages that are still missing, in the order of msgs; the result is empty
// when all of them arrived.
//
// Only a scan that observed the log lines before the wait ended can end the
// wait with success. A scan that gets the log lock after the budget or ctx
// ended is discarded, and so is a record that arrived with the end: the
// result then lists the messages that the last timely scan found missing, or
// all of msgs when no scan was timely.
func (l *logSink) waitForLogMessages(ctx context.Context, name string, budget time.Duration, msgs ...string) []string {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	ticker := time.NewTicker(logWaitInterval)
	defer ticker.Stop()
	missing := slices.Clone(msgs)
	for {
		scanned, ok := l.missingLogMessages(ctx, name, msgs)
		if !ok {
			return missing
		}
		if len(scanned) == 0 {
			return nil
		}
		missing = scanned
		select {
		case <-ctx.Done():
			return missing
		case <-ticker.C:
		}
	}
}

// requireLogMessages fails the test when the process name did not log every
// message in msgs within logWaitBudget of the test context ctx. The failure
// names the missing messages.
func (l *logSink) requireLogMessages(ctx context.Context, t *testing.T, name string, msgs ...string) {
	t.Helper()
	if missing := l.waitForLogMessages(ctx, name, logWaitBudget, msgs...); len(missing) > 0 {
		t.Fatalf("the %s process did not log %q within %s", name, missing, logWaitBudget)
	}
}

func waitForBillingState(parent context.Context, want ownsandv1.SandboxState, read func(context.Context) (*ownsandv1.Sandbox, error)) error {
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()

	var lastState ownsandv1.SandboxState
	var lastReadErr error
	err := pollPhase(ctx, 200*time.Millisecond, func(ctx context.Context) (bool, error) {
		info, err := read(ctx)
		if err != nil {
			lastReadErr = err
			return false, nil
		}
		lastState = info.GetState()
		return lastState == want, nil
	})
	if err != nil {
		return fmt.Errorf("sandbox did not reach %v (last state %v, last read error %v): %w", want, lastState, lastReadErr, err)
	}
	return nil
}

// TestBillingBlockSuspendRecover runs the billing phases against the real
// control plane and agent with a fake Delino Accounts: a block rejects
// resource creation, a suspension pauses the running sandbox and rejects the
// data path, the recovery resumes it, and an unlink blocks with
// ACCOUNT_REQUIRED. An unlink after a paying relink suspends immediately.
func TestBillingBlockSuspendRecover(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	ctx := s.ctx(5 * time.Minute)
	sb, err := s.apiKeyClient(ownsand.TransportRelay).CreateSandbox(ctx, createParams())
	if err != nil {
		t.Fatalf("CreateSandbox: %v", err)
	}
	defer sb.Close()
	if info, err := sb.WaitStable(ctx); err != nil || info.GetState() != ownsandv1.SandboxState_SANDBOX_STATE_RUNNING {
		t.Fatalf("WaitStable = (%v, %v)", info.GetState(), err)
	}
	billingSvc := s.billingClient()
	status := func() *ownsandv1.OrganizationBilling {
		t.Helper()
		resp, err := billingSvc.GetBillingStatus(ctx, connect.NewRequest(&ownsandv1.GetBillingStatusRequest{OrganizationId: s.orgID}))
		if err != nil {
			t.Fatalf("GetBillingStatus: %v", err)
		}
		return resp.Msg.GetBilling()
	}
	// Raw clients: the SDK treats billing errors in a later layer.
	auth := connect.WithInterceptors(bearerToken(func() string { return s.apiKey }))
	devices := ownsandv1connect.NewDeviceServiceClient(http.DefaultClient, s.apiURL, connect.WithInterceptors(bearerToken(s.userToken)))
	sandboxes := ownsandv1connect.NewSandboxServiceClient(http.DefaultClient, s.apiURL, auth)
	dataPath := ownsandv1connect.NewDataPathServiceClient(http.DefaultClient, s.apiURL, auth)
	createToken := func() error {
		_, err := devices.CreateEnrollmentToken(ctx, connect.NewRequest(&ownsandv1.CreateEnrollmentTokenRequest{OrganizationId: s.orgID, Ttl: durationpb.New(time.Hour)}))
		return err
	}
	authorizeExec := func() error {
		execID, _ := uuidv7.NewString()
		authID, _ := uuidv7.NewString()
		salt, _ := relaybinding.NewSalt()
		req := &ownsandv1.ExecRequest{OrganizationId: s.orgID, SandboxId: sb.ID(), ExecId: execID, Command: []string{"/bin/true"}, BindingSalt: salt}
		_, err := dataPath.AuthorizeRelay(ctx, connect.NewRequest(&ownsandv1.AuthorizeRelayRequest{OrganizationId: s.orgID, SandboxId: sb.ID(),
			OperationKind: ownsandv1.RelayOperationKind_RELAY_OPERATION_KIND_EXEC, OperationId: execID, RequestDigest: relaybinding.ExecDigest(req), AuthorizationId: authID}))
		return err
	}
	waitState := func(want ownsandv1.SandboxState) {
		t.Helper()
		if err := waitForBillingState(ctx, want, sb.Get); err != nil {
			t.Fatal(err)
		}
	}

	// BLOCKED: the billing account has no credit. A repeated link applies
	// the status at once instead of waiting for the 1-minute poll.
	s.accounts.SetAccountStatus(s.billingAccountID, accountsv1.BillingStatus_BILLING_STATUS_BLOCKED, time.Now())
	if b := s.linkBilling(ctx); b.GetPhase() != ownsandv1.BillingPhase_BILLING_PHASE_BLOCKED || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_BLOCKED {
		t.Fatalf("blocked status = %v", b)
	}
	if got := billingReason(t, createToken()); got != ownsandv1.BillingReason_BILLING_REASON_BLOCKED {
		t.Fatalf("CreateEnrollmentToken reason = %v", got)
	}
	_, err = sandboxes.CreateSandbox(ctx, connect.NewRequest(&ownsandv1.CreateSandboxRequest{OrganizationId: s.orgID, IdempotencyKey: s.orgID,
		Source: &ownsandv1.SandboxSource{Source: &ownsandv1.SandboxSource_BaseImage{BaseImage: ownsandv1.BaseImage_BASE_IMAGE_LINUX}}}))
	if got := billingReason(t, err); got != ownsandv1.BillingReason_BILLING_REASON_BLOCKED {
		t.Fatalf("CreateSandbox reason = %v", got)
	}
	// Exec stays allowed while blocked.
	if out, _, res := execCollect(ctx, t, sb, "/bin/echo", "blocked"); out != "blocked\n" || exitCode(res) != 0 {
		t.Fatalf("exec while blocked = (%q, %+v)", out, res)
	}

	// SUSPENDED: the suspension worker pauses the running sandbox, and the
	// data path is rejected.
	s.accounts.SetAccountStatus(s.billingAccountID, accountsv1.BillingStatus_BILLING_STATUS_SUSPENDED, time.Now().Add(-72*time.Hour))
	if b := s.linkBilling(ctx); b.GetPhase() != ownsandv1.BillingPhase_BILLING_PHASE_SUSPENDED {
		t.Fatalf("suspended status = %v", b)
	}
	waitState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if got := billingReason(t, authorizeExec()); got != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("AuthorizeRelay reason = %v", got)
	}
	_, err = sandboxes.ResumeSandbox(ctx, connect.NewRequest(&ownsandv1.ResumeSandboxRequest{OrganizationId: s.orgID, SandboxId: sb.ID()}))
	if got := billingReason(t, err); got != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("ResumeSandbox reason = %v", got)
	}

	// Recovery: the billing-paused sandbox resumes by itself.
	s.accounts.SetAccountStatus(s.billingAccountID, accountsv1.BillingStatus_BILLING_STATUS_ALLOWED, time.Time{})
	if b := s.linkBilling(ctx); b.GetPhase() != ownsandv1.BillingPhase_BILLING_PHASE_ALLOWED {
		t.Fatalf("recovered status = %v", b)
	}
	waitState(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)
	if out, _, res := execCollect(ctx, t, sb, "/bin/echo", "recovered"); out != "recovered\n" || exitCode(res) != 0 {
		t.Fatalf("exec after the recovery = (%q, %+v)", out, res)
	}
	if err := createToken(); err != nil {
		t.Fatalf("CreateEnrollmentToken after the recovery: %v", err)
	}

	unlink := func() *ownsandv1.OrganizationBilling {
		t.Helper()
		if _, err := s.accounts.Client().UnlinkOrganization(ctx, connect.NewRequest(&accountsv1.UnlinkOrganizationRequest{Service: accountsv1.ServiceId_SERVICE_ID_OWNSAND, OrganizationId: s.orgID})); err != nil {
			t.Fatalf("unlink fixture: %v", err)
		}
		return status()
	}
	// First removal gives an allowed organization 72 hours.
	if b := unlink(); b.GetPhase() != ownsandv1.BillingPhase_BILLING_PHASE_BLOCKED || b.GetReason() != ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED || b.GetLinked() ||
		b.GetSuspendTime().AsTime().Sub(b.GetBlockedSince().AsTime()) != 72*time.Hour {
		t.Fatalf("unlinked status = %v", b)
	}
	if got := billingReason(t, createToken()); got != ownsandv1.BillingReason_BILLING_REASON_ACCOUNT_REQUIRED {
		t.Fatalf("CreateEnrollmentToken reason after the unlink = %v", got)
	}
	if _, _, linked := s.accounts.Link(s.orgID); linked {
		t.Fatal("the fake Delino Accounts still has the link")
	}
	if b := s.linkBilling(ctx); b.GetPhase() != ownsandv1.BillingPhase_BILLING_PHASE_ALLOWED {
		t.Fatalf("status after paying relink = %v", b)
	}
	before := time.Now().Truncate(time.Microsecond)
	repeated := unlink()
	if repeated.GetPhase() != ownsandv1.BillingPhase_BILLING_PHASE_SUSPENDED || repeated.GetLinked() ||
		repeated.GetSuspendTime().AsTime().Before(before) || repeated.GetSuspendTime().AsTime().After(time.Now()) {
		t.Fatalf("status after repeat unlink = %v", repeated)
	}
	retried := unlink()
	if !retried.GetSuspendTime().AsTime().Equal(repeated.GetSuspendTime().AsTime()) {
		t.Fatalf("suspension deadline after retry = %v, before %v", retried.GetSuspendTime(), repeated.GetSuspendTime())
	}
	if got := billingReason(t, authorizeExec()); got != ownsandv1.BillingReason_BILLING_REASON_SUSPENDED {
		t.Fatalf("AuthorizeRelay after repeat unlink reason = %v", got)
	}
	waitState(ownsandv1.SandboxState_SANDBOX_STATE_PAUSED)
	if b := s.linkBilling(ctx); b.GetPhase() != ownsandv1.BillingPhase_BILLING_PHASE_ALLOWED {
		t.Fatalf("status after second paying relink = %v", b)
	}
	waitState(ownsandv1.SandboxState_SANDBOX_STATE_RUNNING)

	// The log scanner stores the records asynchronously, so wait for them.
	s.requireAPILogMessages(ctx, t, "billing_sandbox_paused", "billing_sandbox_resumed")
}
