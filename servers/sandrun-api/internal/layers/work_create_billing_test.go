// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

// waitBillingFailuresStored waits until the blocked runner has stored the given
// number of consecutive typed billing rejections. The driver stores the count
// and the next deadline in one write after the fake counted the call, so the
// count tells that the deadline of that rejection is stored.
func (w *workWorld) waitBillingFailuresStored(t *testing.T, failures int) {
	t.Helper()
	eventuallyCtx(t, fmt.Sprintf("%d stored create billing rejections", failures), func(ctx context.Context) (bool, error) {
		var stored int
		err := w.env.DB.Pool.QueryRow(ctx, "SELECT count(*) FROM runners WHERE create_billing_failures >= $1", failures).Scan(&stored)
		return stored == 1, err
	})
}

// advancePastBillingDeadline moves the test clock to the stored retry deadline
// of the blocked runner, or by billingBackoff when that is later. The caller
// has waited for the deadline of the last rejection, so the clock cannot end
// before it.
func (w *workWorld) advancePastBillingDeadline(t *testing.T) {
	t.Helper()
	var retryAfter time.Time
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT create_billing_retry_after FROM runners WHERE create_billing_retry_after IS NOT NULL").Scan(&retryAfter); err != nil {
		t.Fatal(err)
	}
	w.env.Clock.Advance(max(billingBackoff, retryAfter.Sub(w.env.Clock.Now())))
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

// rejectRunnerColumnWrite makes every write of a runner column that sets
// it fail until restore runs. The condition is the SQL predicate on NEW.
func rejectRunnerColumnWrite(t *testing.T, w *workWorld, name, column, condition string) (restore func()) {
	t.Helper()
	ctx := context.Background()
	if _, err := w.env.DB.Pool.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION %[1]s() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected %[1]s';
		END $$;
		CREATE TRIGGER %[1]s BEFORE UPDATE OF %[2]s ON runners
		FOR EACH ROW WHEN (%[3]s) EXECUTE FUNCTION %[1]s();`, name, column, condition)); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if _, err := w.env.DB.Pool.Exec(ctx, fmt.Sprintf("DROP TRIGGER %[1]s ON runners; DROP FUNCTION %[1]s();", name)); err != nil {
			t.Fatal(err)
		}
	}
}

// TestBlockedCreateAfterReplayLostIDWrite: one typed rejection is recorded,
// then a replay commits a sandbox and SandRun does not store its ID. The
// next rejection finds the committed sandbox with the read-only lookup by
// the stored key, and no second sandbox exists.
func TestBlockedCreateAfterReplayLostIDWrite(t *testing.T) {
	t.Parallel()
	w := billingWorld(t)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	blocked := billingBlocked(t)
	var calls atomic.Int32
	// The first call and every call after the replay are rejected; the
	// second call, the replay, commits its sandbox.
	w.fake.SetCreateHook(func(context.Context) error {
		if calls.Add(1) == 2 {
			return nil
		}
		return blocked
	})
	s := w.createSession(t, w.env.User(w.org.Member), profileID)
	eventually(t, "the first typed rejection", func() bool { return calls.Load() >= 1 })
	// Keep the test clock fixed until the runner row holds its retry deadline.
	w.waitBillingDeadlineStored(t)
	var runnerID string
	if err := w.env.DB.Pool.QueryRow(t.Context(), "SELECT runner_id::text FROM runners WHERE organization_id = $1", w.org.ID).Scan(&runnerID); err != nil {
		t.Fatal(err)
	}
	// Interrupt the write of the sandbox ID: the replay commits in OwnSand
	// without SandRun learning the ID.
	restore := rejectRunnerColumnWrite(t, w, "reject_sandbox_id_write", "ownsand_sandbox_id", "NEW.ownsand_sandbox_id IS NOT NULL")
	w.env.Clock.Advance(billingBackoff)
	eventually(t, "the replay that commits", func() bool { return len(w.fake.Sandboxes(w.osOrg)) == 1 })
	eventually(t, "the interrupted ID write", func() bool {
		return strings.Contains(w.env.Logs.String(), "injected reject_sandbox_id_write")
	})
	// The runner sends the next rejected call while the trigger is installed
	// and stores a longer backoff for it. Wait for that call and its stored
	// deadline, so the clock below moves past the deadline that is current
	// when the trigger is gone.
	eventually(t, "the rejected call after the replay", func() bool { return calls.Load() >= 3 })
	w.waitBillingFailuresStored(t, 2)
	// Resume with billing still blocked. Every further CreateSandbox is
	// rejected, so only the lookup by the stored key can find the sandbox.
	restore()
	w.advancePastBillingDeadline(t)
	s = w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if w.fake.Calls("GetSandboxByCreateRequest") == 0 {
		t.Fatal("the runner recovered its sandbox without the lookup by create key")
	}
	original := w.fake.Sandboxes(w.osOrg)[0]
	if got := w.runner(t, s.GetRunnerId()).GetOwnsandSandboxId(); got != original.GetSandboxId() || got == "" {
		t.Fatalf("runner sandbox = %q, want the original %q", got, original.GetSandboxId())
	}
	if n := len(w.fake.Sandboxes(w.osOrg)); n != 1 || s.GetRunnerId() != runnerID {
		t.Fatalf("sandboxes = %d, runner = %q (want %q), want 1 sandbox on the original runner", n, s.GetRunnerId(), runnerID)
	}
}

// TestBlockedCreateReplayWaitsForUncertaintyWrite: the write that records
// the uncertainty of a replay fails once. SandRun sends no replay until the
// write succeeds, so a sandbox that the replay commits cannot hide behind an
// unset flag.
func TestBlockedCreateReplayWaitsForUncertaintyWrite(t *testing.T) {
	t.Parallel()
	w := billingWorld(t)
	profileID := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.CreateAdmissionError = billingBlocked(t) })
	s := w.createSession(t, w.env.User(w.org.Member), profileID)
	eventually(t, "the first typed rejection", func() bool { return w.fake.Calls("CreateSandbox") >= 1 })
	// Keep the test clock fixed until the runner row holds its retry deadline.
	w.waitBillingDeadlineStored(t)
	restore := rejectRunnerColumnWrite(t, w, "reject_uncertain_write", "create_uncertain", "NEW.create_uncertain")
	w.clearBilling(t)
	eventually(t, "the rejected uncertainty write", func() bool {
		return strings.Contains(w.env.Logs.String(), "runner_create_uncertain_store_failed")
	})
	if calls := holdsCreateCalls(t, w, "CreateSandbox calls while the uncertainty write fails"); calls != 1 {
		t.Fatalf("CreateSandbox calls = %d, want 1 before the uncertainty is stored", calls)
	}
	restore()
	w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	if n := len(w.fake.Sandboxes(w.osOrg)); n != 1 {
		t.Fatalf("sandboxes = %d, want 1", n)
	}
}
