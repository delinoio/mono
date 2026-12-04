// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

// billingBlocked is the typed rejection that OwnSand sends before it looks
// up the idempotency key of a CreateSandbox call.
func billingBlocked(t *testing.T) error {
	t.Helper()
	blocked := connect.NewWireError(connect.CodeResourceExhausted, errors.New("billing blocked"))
	detail, err := connect.NewErrorDetail(&ownsandv1.ErrorDetail{
		Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, BillingReason: ownsandv1.BillingReason_BILLING_REASON_BLOCKED,
	})
	if err != nil {
		t.Fatal(err)
	}
	blocked.AddDetail(detail)
	return blocked
}

const billingBackoff = 3 * time.Second

// billingWorld uses a pass interval that is long next to the checks of the
// tests, so the first create backoff outlasts them.
func billingWorld(t *testing.T) *workWorld {
	t.Helper()
	timing := testenv.FastWorkTiming()
	timing.PassInterval = 2 * time.Second // the first backoff; billingBackoff exceeds it
	return newWorkWorldWithTiming(t, devsession.Timing{}, &timing)
}

// clearBilling lifts the rejection and moves the test clock past the backoff
// of the blocked runner, which the driver measures with that clock.
func (w *workWorld) clearBilling(t *testing.T) {
	t.Helper()
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateAdmissionError = nil })
	w.env.Clock.Advance(billingBackoff)
}

// waitBillingDeadlineStored waits until the blocked runner has a stored
// create_billing_retry_after. The driver sets that deadline from the test clock
// after the fake has counted the rejected call, so a test that moves the clock
// on the call count alone can make the deadline later than the new time.
func (w *workWorld) waitBillingDeadlineStored(t *testing.T) {
	t.Helper()
	eventuallyCtx(t, "the stored create billing deadline", func(ctx context.Context) (bool, error) {
		var stored int
		err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM runners WHERE create_billing_retry_after IS NOT NULL").Scan(&stored)
		return stored == 1, err
	})
}

// holdsCreateCalls fails if CreateSandbox is called again for a while.
func holdsCreateCalls(t *testing.T, w *workWorld, what string) int {
	t.Helper()
	calls := w.fake.Calls("CreateSandbox")
	stays(t, what, func() bool { return w.fake.Calls("CreateSandbox") == calls })
	return calls
}

// TestBlockedCreateIsNotReplayed: a typed billing rejection of the first
// create keeps the runner CREATING without a CreateSandbox call per poll.
// Once billing clears, the same key creates the sandbox. The first rejection
// is the first call of the runner, so the runner has no earlier call to look
// up and sends no GetSandboxByCreateRequest.
func TestBlockedCreateIsNotReplayed(t *testing.T) {
	t.Parallel()
	w := billingWorld(t)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	var keysMu sync.Mutex
	var keys []string
	w.fake.SetCreateRequestHook(func(_ context.Context, req *ownsandv1.CreateSandboxRequest) error {
		keysMu.Lock()
		defer keysMu.Unlock()
		keys = append(keys, req.GetIdempotencyKey())
		return nil
	})
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateAdmissionError = billingBlocked(t) })
	s := w.createSession(t, w.env.User(w.org.Member), profileID)
	eventually(t, "the blocked create", func() bool { return w.fake.Calls("CreateSandbox") >= 1 })
	// Keep the test clock fixed until the runner row holds its retry deadline.
	w.waitBillingDeadlineStored(t)
	if calls := holdsCreateCalls(t, w, "CreateSandbox calls while billing blocks them"); calls != 1 {
		t.Fatalf("CreateSandbox calls = %d, want 1", calls)
	}
	if got := w.session(t, s.GetDevSessionId()).GetState(); got != sandrunv1.RequestState_REQUEST_STATE_QUEUED {
		t.Fatalf("session state = %v, want QUEUED", got)
	}
	w.clearBilling(t)
	w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if n := len(w.fake.Sandboxes(w.osOrg)); n != 1 {
		t.Fatalf("sandboxes = %d, want 1", n)
	}
	keysMu.Lock()
	sent := append([]string(nil), keys...)
	keysMu.Unlock()
	if len(sent) != 2 || sent[0] == "" || sent[0] != sent[1] {
		t.Fatalf("create idempotency keys = %q, want the same nonempty key sent twice", sent)
	}
	if lookups := w.fake.Calls("GetSandboxByCreateRequest"); lookups != 0 {
		t.Fatalf("GetSandboxByCreateRequest calls = %d, want 0 for a first rejected create", lookups)
	}
}

// TestBlockedCreateFindsCommittedSandbox: an earlier call committed its
// sandbox but lost the response. A later billing rejection finds the
// sandbox with the read-only lookup and creates no second one.
func TestBlockedCreateFindsCommittedSandbox(t *testing.T) {
	t.Parallel()
	w := billingWorld(t)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateResponseError = connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded)
	})
	s := w.createSession(t, w.env.User(w.org.Member), profileID)
	eventually(t, "a sandbox with a lost response", func() bool { return len(w.fake.Sandboxes(w.osOrg)) == 1 })
	original := w.fake.Sandboxes(w.osOrg)[0]
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.CreateResponseError = nil
		o.CreateAdmissionError = billingBlocked(t)
	})
	s = w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if got := w.runner(t, s.GetRunnerId()).GetOwnsandSandboxId(); got != original.GetSandboxId() {
		t.Fatalf("runner sandbox = %q, want the original %q", got, original.GetSandboxId())
	}
	if n := len(w.fake.Sandboxes(w.osOrg)); n != 1 {
		t.Fatalf("sandboxes = %d, want 1", n)
	}
}

// TestBlockedCreateAfterLostCall: an earlier call ended without an answer
// and created nothing. The later billing rejection finds no sandbox, so the
// runner waits without replaying, and creates it once billing clears.
func TestBlockedCreateAfterLostCall(t *testing.T) {
	t.Parallel()
	w := billingWorld(t)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	var lost atomic.Int32
	w.fake.SetCreateHook(func(context.Context) error {
		lost.Add(1)
		return connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded)
	})
	s := w.createSession(t, w.env.User(w.org.Member), profileID)
	eventually(t, "a lost create call", func() bool { return lost.Load() >= 1 })
	// Install the billing rejection before clearing the hook: the fake runs the
	// hook, then the admission check, so clearing the hook first would let an
	// asynchronous replay create a sandbox without ever looking one up.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateAdmissionError = billingBlocked(t) })
	w.fake.SetCreateHook(nil)
	eventually(t, "the blocked replay", func() bool { return w.fake.Calls("GetSandboxByCreateRequest") >= 1 })
	calls := holdsCreateCalls(t, w, "CreateSandbox calls while billing blocks them")
	lookups := w.fake.Calls("GetSandboxByCreateRequest")
	if calls == 0 || lookups == 0 || len(w.fake.Sandboxes(w.osOrg)) != 0 {
		t.Fatalf("calls = %d, lookups = %d, sandboxes = %v", calls, lookups, w.fake.Sandboxes(w.osOrg))
	}
	w.clearBilling(t)
	w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if n := len(w.fake.Sandboxes(w.osOrg)); n != 1 {
		t.Fatalf("sandboxes = %d, want 1", n)
	}
}

// TestBlockedCreateTeardownIsNotReplayed: deleting a runner whose create
// billing rejected does not send CreateSandbox before the backoff ends.
func TestBlockedCreateTeardownIsNotReplayed(t *testing.T) {
	t.Parallel()
	w := billingWorld(t)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateAdmissionError = billingBlocked(t) })
	member := w.env.User(w.org.Member)
	s := w.createSession(t, member, profileID)
	eventually(t, "the blocked create", func() bool { return w.fake.Calls("CreateSandbox") >= 1 })
	if _, err := member.DevSession.DeleteDevSession(t.Context(), connect.NewRequest(&sandrunv1.DeleteDevSessionRequest{
		OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(),
	})); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the teardown lookup", func() bool { return w.fake.Calls("GetSandboxByCreateRequest") >= 1 })
	if calls := holdsCreateCalls(t, w, "CreateSandbox calls during teardown"); calls != 1 {
		t.Fatalf("CreateSandbox calls = %d, want 1", calls)
	}
}
