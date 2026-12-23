// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
)

// openSecond opens another Store on the directory of st, as a second enroll
// command does, and a client for cp.
func openSecond(t *testing.T, st *store.Store, cp *testcp.Server) (*store.Store, *cpclient.Client) {
	t.Helper()
	other, err := store.Open(st.Dir())
	if err != nil {
		t.Fatal(err)
	}
	client, err := cpclient.New(cp.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	return other, client
}

type enrollResult struct {
	id  *store.Identity
	err error
}

// enrollAsync runs Enroll in the background and returns its result channel.
func enrollAsync(t *testing.T, ctx context.Context, st *store.Store, client *cpclient.Client) <-chan enrollResult {
	t.Helper()
	out := make(chan enrollResult, 1)
	go func() {
		id, err := Enroll(ctx, st, client, testcp.Token, "host", quietLogger())
		out <- enrollResult{id, err}
	}()
	return out
}

func waitForEnrollArrival(hold *testcp.EnrollHold, result <-chan enrollResult) error {
	select {
	case <-hold.Arrived():
		return nil
	case r := <-result:
		if r.err != nil {
			return fmt.Errorf("enrollment returned before the held RPC was observed: %w", r.err)
		}
		return errors.New("enrollment succeeded before the held RPC was observed")
	case <-time.After(10 * time.Second):
		return errors.New("timed out waiting for enrollment to reach the control plane")
	}
}

func observeEnrollmentLockBusy(ctx context.Context) (context.Context, <-chan struct{}) {
	busy := make(chan struct{})
	return store.WithEnrollmentLockBusyObserver(ctx, func() { close(busy) }), busy
}

func waitForEnrollmentLockBusy[T any](t *testing.T, busy <-chan struct{}, contender <-chan T) {
	t.Helper()
	select {
	case <-busy:
	case result := <-contender:
		t.Fatalf("contender returned before observing a busy enrollment lock: %+v", result)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the contender to observe a busy enrollment lock")
	}
}

// expiringContext ends with context.DeadlineExceeded when expire is called, so
// a test chooses the moment at which a lock wait runs out of time instead of
// racing a wall-clock timeout against the scheduler.
type expiringContext struct {
	context.Context
	expired chan struct{}
	once    sync.Once
}

func newExpiringContext(parent context.Context) *expiringContext {
	return &expiringContext{Context: parent, expired: make(chan struct{})}
}

func (c *expiringContext) expire() { c.once.Do(func() { close(c.expired) }) }

func (c *expiringContext) Done() <-chan struct{} { return c.expired }

func (c *expiringContext) Err() error {
	select {
	case <-c.expired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func newEnrollFixture(t *testing.T) (*testcp.Server, *store.Store, *cpclient.Client) {
	t.Helper()
	cp := testcp.New(t)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	client, err := cpclient.New(cp.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	return cp, st, client
}

func TestEnrollArrivalReportsEarlyError(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	ctx := t.Context()
	if _, err := Enroll(ctx, st, client, testcp.Token, "host", quietLogger()); err != nil {
		t.Fatalf("enroll fixture: %v", err)
	}
	hold := cp.HoldNextEnroll()
	result := enrollAsync(t, ctx, st, client)
	if err := waitForEnrollArrival(hold, result); !errors.Is(err, ErrAlreadyEnrolled) {
		t.Fatalf("wait for enrollment: got %v, want ErrAlreadyEnrolled", err)
	}
	if calls := len(cp.EnrollPublicKeys()); calls != 1 {
		t.Fatalf("the repeated attempt reached the control plane: got %d calls, want 1", calls)
	}
}

func TestEnrollWithExpiredLockContextDoesNotPrepareIdentity(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	id, err := Enroll(ctx, st, client, testcp.Token, "host", quietLogger())
	if id != nil || !errors.Is(err, store.ErrEnrollmentBusy) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired enrollment = (%v, %v), want ErrEnrollmentBusy and DeadlineExceeded", id, err)
	}
	if _, err := os.Stat(st.Path(store.IdentityFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired enrollment changed the identity file: %v", err)
	}
	if calls := len(cp.EnrollPublicKeys()); calls != 0 {
		t.Fatalf("expired enrollment sent %d RPCs, want 0", calls)
	}
}

// TestEnrollWaitingAttemptKeepsCompletedIdentity starts a second enrollment
// on one state directory while the first is in its Enroll call. The second
// waits for the lock, then finds the completed identity, ends with
// ErrAlreadyEnrolled and leaves the identity of the first unchanged. The
// control plane sees one Enroll call, with the key of the first.
func TestEnrollWaitingAttemptKeepsCompletedIdentity(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	hold := cp.HoldNextEnroll()
	first := enrollAsync(t, t.Context(), st, client)
	if err := waitForEnrollArrival(hold, first); err != nil {
		t.Fatal(err)
	}
	pubKey := requirePendingKey(t, st)

	st2, client2 := openSecond(t, st, cp)
	ctx, busy := observeEnrollmentLockBusy(t.Context())
	second := enrollAsync(t, ctx, st2, client2)
	waitForEnrollmentLockBusy(t, busy, second)
	if got := requirePendingKey(t, st); !bytes.Equal(got, pubKey) {
		t.Fatal("the pending key changed while the first enrollment runs")
	}

	hold.Release()
	r1 := <-first
	if r1.err != nil || r1.id.DeviceID == "" {
		t.Fatalf("first enrollment: %+v", r1)
	}
	r2 := <-second
	if !errors.Is(r2.err, ErrAlreadyEnrolled) {
		t.Fatalf("second enrollment error = %v, want ErrAlreadyEnrolled", r2.err)
	}
	stored, err := st.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if stored.DeviceID != r1.id.DeviceID || !bytes.Equal(stored.PrivateKeySeed, r1.id.PrivateKeySeed) {
		t.Fatalf("stored identity %+v differs from the completed %+v", stored, r1.id)
	}
	if keys := cp.EnrollPublicKeys(); len(keys) != 1 || !bytes.Equal(keys[0], pubKey) {
		t.Fatalf("public keys sent: %x, want once %x", keys, pubKey)
	}
}

// TestEnrollWaitingAttemptReusesPendingKey checks that a second command
// that waits while the first fails after it wrote the pending key uses that
// same key, so both attempts of one enrollment send one public key.
func TestEnrollWaitingAttemptReusesPendingKey(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	cp.ConsumeEnrollToken()
	cp.DropNextEnrollResponse()
	hold := cp.HoldNextEnroll()
	first := enrollAsync(t, t.Context(), st, client)
	if err := waitForEnrollArrival(hold, first); err != nil {
		t.Fatal(err)
	}
	pubKey := requirePendingKey(t, st)

	st2, client2 := openSecond(t, st, cp)
	ctx, busy := observeEnrollmentLockBusy(t.Context())
	second := enrollAsync(t, ctx, st2, client2)
	waitForEnrollmentLockBusy(t, busy, second)
	hold.Release()

	// The first attempt commits and loses its reply.
	if r := <-first; r.err == nil {
		t.Fatalf("first enrollment succeeded; want the lost reply: %+v", r.id)
	}
	// The waiting attempt reuses the pending key and recovers the device.
	r2 := <-second
	if r2.err != nil || r2.id.DeviceID == "" {
		t.Fatalf("second enrollment: %+v", r2)
	}
	keys := cp.EnrollPublicKeys()
	if len(keys) != 2 || !bytes.Equal(keys[0], pubKey) || !bytes.Equal(keys[1], pubKey) {
		t.Fatalf("public keys sent: %x, want twice %x", keys, pubKey)
	}
}

// TestEnrollRetryAfterLostResponseRecoversDevice checks, against a control
// plane that consumes the token on the first call, that a retry with the
// same token after a committed enrollment with a lost response sends the
// preserved key and records the committed device.
func TestEnrollRetryAfterLostResponseRecoversDevice(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	cp.ConsumeEnrollToken()
	cp.DropNextEnrollResponse()

	if _, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger()); err == nil {
		t.Fatal("enrollment succeeded; want the lost reply")
	}
	pubKey := requirePendingKey(t, st)
	committed := cp.ConsumedEnrollDeviceID()
	if committed == "" {
		t.Fatal("the control plane committed no device on the first call")
	}

	id, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger())
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	keys := cp.EnrollPublicKeys()
	if len(keys) != 2 || !bytes.Equal(keys[0], pubKey) || !bytes.Equal(keys[1], pubKey) {
		t.Fatalf("public keys sent: %x, want twice %x", keys, pubKey)
	}
	stored, err := st.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if err := checkRecoveredDevice(committed, id.DeviceID, stored.DeviceID); err != nil {
		t.Fatal(err)
	}
	// A later attempt cannot replace the identity that has a device ID.
	if _, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger()); !errors.Is(err, ErrAlreadyEnrolled) {
		t.Fatalf("later enrollment error = %v, want ErrAlreadyEnrolled", err)
	}
	if len(cp.EnrollPublicKeys()) != 2 {
		t.Fatal("a later enrollment reached the control plane")
	}
}

// checkRecoveredDevice returns an error unless the device ID that the retry
// returned and the one it saved both equal the device that the control plane
// committed on the first call.
func checkRecoveredDevice(committed, returned, stored string) error {
	if committed == "" {
		return errors.New("no committed device ID to compare with")
	}
	if returned != committed {
		return fmt.Errorf("returned device ID %q, want the committed %q", returned, committed)
	}
	if stored != committed {
		return fmt.Errorf("stored device ID %q, want the committed %q", stored, committed)
	}
	return nil
}

// TestCheckRecoveredDeviceRejectsOtherDevice is the negative control of the
// recovery assertions: a retry that returns or stores another device ID,
// even a consistent one, must fail them.
func TestCheckRecoveredDeviceRejectsOtherDevice(t *testing.T) {
	cases := []struct {
		name                       string
		committed, returned, saved string
		wantErr                    bool
	}{
		{"same device", "dev-1", "dev-1", "dev-1", false},
		{"other device returned and stored", "dev-1", "dev-2", "dev-2", true},
		{"other device returned", "dev-1", "dev-2", "dev-1", true},
		{"other device stored", "dev-1", "dev-1", "dev-2", true},
		{"empty ids", "dev-1", "", "", true},
		{"no committed device", "", "dev-2", "dev-2", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkRecoveredDevice(c.committed, c.returned, c.saved)
			if (err != nil) != c.wantErr {
				t.Fatalf("checkRecoveredDevice error = %v, want error: %v", err, c.wantErr)
			}
		})
	}
}

// TestEnrollGivesUpWhileAnotherEnrollmentRuns checks that an attempt whose
// context ends while it waits for the lock fails with ErrEnrollmentBusy and
// writes nothing, so it cannot touch the pending key of the running one.
func TestEnrollGivesUpWhileAnotherEnrollmentRuns(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	hold := cp.HoldNextEnroll()
	first := enrollAsync(t, context.Background(), st, client)
	if err := waitForEnrollArrival(hold, first); err != nil {
		t.Fatal(err)
	}
	pubKey := requirePendingKey(t, st)

	st2, client2 := openSecond(t, st, cp)
	expiring := newExpiringContext(t.Context())
	ctx, busy := observeEnrollmentLockBusy(expiring)
	second := enrollAsync(t, ctx, st2, client2)
	// The contender must fail a real lock attempt before its time runs out; an
	// early return from an already ended context fails the test here.
	waitForEnrollmentLockBusy(t, busy, second)
	expiring.expire()
	var r enrollResult
	select {
	case r = <-second:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the second enrollment to give up")
	}
	if r.id != nil || !errors.Is(r.err, store.ErrEnrollmentBusy) || !errors.Is(r.err, context.DeadlineExceeded) {
		t.Fatalf("second enrollment = (%v, %v), want ErrEnrollmentBusy and DeadlineExceeded", r.id, r.err)
	}
	if got := requirePendingKey(t, st); !bytes.Equal(got, pubKey) {
		t.Fatal("the pending key changed")
	}
	if len(cp.EnrollPublicKeys()) != 1 {
		t.Fatal("the second enrollment reached the control plane")
	}
	hold.Release()
	if r := <-first; r.err != nil {
		t.Fatalf("first enrollment: %v", r.err)
	}
}

// TestEnrollStateDirectoriesAreIndependent checks that an enrollment that
// holds the lock of one state directory does not delay an enrollment in
// another, and that the identity file stays private.
func TestEnrollStateDirectoriesAreIndependent(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	hold := cp.HoldNextEnroll()
	first := enrollAsync(t, context.Background(), st, client)
	if err := waitForEnrollArrival(hold, first); err != nil {
		t.Fatal(err)
	}

	otherStore, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	id, err := Enroll(ctx, otherStore, client, testcp.Token, "host", quietLogger())
	if err != nil || id.DeviceID == "" {
		t.Fatalf("enrollment in another directory: %v", err)
	}
	info, err := os.Stat(otherStore.Path(store.IdentityFile))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("identity mode = %v, want 0600", info.Mode().Perm())
	}
	hold.Release()
	if r := <-first; r.err != nil {
		t.Fatalf("first enrollment: %v", r.err)
	}
}

func TestResetWaitsForEnrollment(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	hold := cp.HoldNextEnroll()
	enrollment := enrollAsync(t, t.Context(), st, client)
	if err := waitForEnrollArrival(hold, enrollment); err != nil {
		t.Fatal(err)
	}
	key := requirePendingKey(t, st)

	resetCtx, busy := observeEnrollmentLockBusy(ctx)
	reset := make(chan error, 1)
	go func() { reset <- store.ResetDirContext(resetCtx, st.Dir()) }()
	waitForEnrollmentLockBusy(t, busy, reset)
	if got := requirePendingKey(t, st); !bytes.Equal(got, key) {
		t.Fatal("reset changed the pending key")
	}
	if err := store.ResetDir(t.TempDir()); err != nil {
		t.Fatalf("reset in a different directory: %v", err)
	}

	hold.Release()
	if r := <-enrollment; r.err != nil || r.id.DeviceID == "" {
		t.Fatalf("enrollment failed: %v", r.err)
	}
	select {
	case err := <-reset:
		if err != nil {
			t.Fatalf("reset after enrollment: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	requireEmptyStateDir(t, st)
}
