// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/cpclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/identity"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// stalledEnrollSetup returns a store and a client whose first Enroll call
// the fake accepts and never answers.
func stalledEnrollSetup(t *testing.T, timeout time.Duration) (*testcp.Server, *store.Store, *cpclient.Client) {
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
	client.AuthTimeout = timeout
	cp.StallNextEnroll()
	return cp, st, client
}

// requirePendingKey checks that the identity file holds a key and no device
// ID, and returns the public key.
func requirePendingKey(t *testing.T, st *store.Store) []byte {
	t.Helper()
	pending, err := st.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if pending.DeviceID != "" || pending.PrivateKeySeed == nil {
		t.Fatalf("pending identity: %+v", pending)
	}
	key, err := identity.FromSeed(pending.PrivateKeySeed)
	if err != nil {
		t.Fatal(err)
	}
	return key.PublicKey()
}

// TestEnrollTimesOut checks that a control plane that accepts the Enroll
// call and never answers ends it with the enrollment deadline, keeps the
// pending key on disk, and that a retry sends the same public key.
func TestEnrollTimesOut(t *testing.T) {
	const timeout = 300 * time.Millisecond
	cp, st, client := stalledEnrollSetup(t, timeout)

	began := time.Now()
	_, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger())
	if !errors.Is(err, ErrEnrollTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("enroll error = %v, want ErrEnrollTimeout and DeadlineExceeded", err)
	}
	if took := time.Since(began); took < timeout || took > 10*timeout {
		t.Fatalf("enroll took %s, want about %s", took, timeout)
	}
	pubKey := requirePendingKey(t, st)

	id, err := Enroll(context.Background(), st, client, testcp.Token, "host", quietLogger())
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if id.DeviceID == "" {
		t.Fatalf("retry identity: %+v", id)
	}
	keys := cp.EnrollPublicKeys()
	if len(keys) != 2 || !bytes.Equal(keys[0], pubKey) || !bytes.Equal(keys[1], pubKey) {
		t.Fatalf("public keys sent: %x, want twice %x", keys, pubKey)
	}
}

// TestEnrollCallerCancellationEndsRequest checks that a cancelled caller
// context ends the call long before the enrollment deadline, with the
// caller's error and not the timeout error, and keeps the pending key.
func TestEnrollCallerCancellationEndsRequest(t *testing.T) {
	const waitLimit = 10 * time.Second
	cp, st, client := newEnrollFixture(t)
	client.AuthTimeout = time.Hour
	hold := cp.HoldNextEnroll()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	wait := time.NewTimer(waitLimit)
	defer wait.Stop()
	result := enrollAsync(t, ctx, st, client)
	select {
	case <-hold.Arrived():
	case r := <-result:
		t.Fatalf("enrollment returned before reaching the control plane: error = %v", r.err)
	case <-wait.C:
		t.Fatal("timed out waiting for enrollment to reach the control plane")
	}

	cancel()
	var err error
	select {
	case r := <-result:
		err = r.err
	case <-wait.C:
		t.Fatal("timed out waiting for enrollment to return after caller cancellation")
	}
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrEnrollTimeout) {
		t.Fatalf("enroll error = %v, want a cancellation", err)
	}
	pubKey := requirePendingKey(t, st)

	retryCtx, cancelRetry := context.WithTimeout(t.Context(), waitLimit)
	defer cancelRetry()
	if _, err := Enroll(retryCtx, st, client, testcp.Token, "host", quietLogger()); err != nil {
		t.Fatalf("retry: %v", err)
	}
	keys := cp.EnrollPublicKeys()
	if len(keys) != 2 || !bytes.Equal(keys[0], pubKey) || !bytes.Equal(keys[1], pubKey) {
		t.Fatalf("public keys sent: %x, want twice %x", keys, pubKey)
	}
}

// controlledDeadlineContext is a caller context whose deadline passes when
// the test calls expire, not when a timer fires. It reports a deadline that
// is earlier than the enrollment deadline, so Enroll treats it as a caller
// deadline, and it ends with context.DeadlineExceeded like a timed-out
// context. A timer that starts before Enroll cannot show that the call
// reached the control plane before the deadline: a slow setup could pass the
// deadline first.
type controlledDeadlineContext struct {
	// Context is the test's context. Only its values and its end are used:
	// Done and Err are the controlled context's own, because a context that
	// returned the embedded Done channel would let derived contexts find the
	// embedded cancel context and copy its Canceled error instead of this
	// context's DeadlineExceeded.
	context.Context
	deadline time.Time
	done     chan struct{}
	doneOnce sync.Once
	expired  atomic.Bool
}

func newControlledDeadlineContext(t *testing.T, deadline time.Time) *controlledDeadlineContext {
	t.Helper()
	c := &controlledDeadlineContext{Context: t.Context(), deadline: deadline, done: make(chan struct{})}
	stop := context.AfterFunc(c.Context, c.closeDone)
	t.Cleanup(func() { stop() })
	return c
}

func (c *controlledDeadlineContext) closeDone() { c.doneOnce.Do(func() { close(c.done) }) }

func (c *controlledDeadlineContext) Deadline() (time.Time, bool) { return c.deadline, true }

func (c *controlledDeadlineContext) Done() <-chan struct{} { return c.done }

// Err reports DeadlineExceeded once expire ran. expire sets the flag before
// it closes Done, so a reader that saw Done closed sees the flag.
func (c *controlledDeadlineContext) Err() error {
	if c.expired.Load() {
		return context.DeadlineExceeded
	}
	return c.Context.Err()
}

// expire makes the context's deadline pass now.
func (c *controlledDeadlineContext) expire() {
	c.expired.Store(true)
	c.closeDone()
}

// awaitEnrollResult waits for the result of an enrollAsync call, and fails
// the test with what when the call does not return in time.
func awaitEnrollResult(t *testing.T, result <-chan enrollResult, what string) enrollResult {
	t.Helper()
	select {
	case r := <-result:
		return r
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return enrollResult{}
	}
}

// TestEnrollEarlierCallerDeadlineWins checks that a caller deadline that is
// shorter than the enrollment deadline ends the call as the caller's
// deadline, not as the enrollment timeout. The deadline passes only after the
// call reached the control plane.
func TestEnrollEarlierCallerDeadlineWins(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	client.AuthTimeout = time.Hour
	hold := cp.HoldNextEnroll()
	ctx := newControlledDeadlineContext(t, time.Now().Add(30*time.Minute))

	result := enrollAsync(t, ctx, st, client)
	if err := waitForEnrollArrival(hold, result); err != nil {
		t.Fatalf("wait for enrollment: %v", err)
	}
	expired := time.Now()
	ctx.expire()
	r := awaitEnrollResult(t, result, "enrollment to return after the caller deadline")
	if !errors.Is(r.err, context.DeadlineExceeded) || errors.Is(r.err, ErrEnrollTimeout) {
		t.Fatalf("enroll error = %v, want the caller's deadline", r.err)
	}
	if took := time.Since(expired); took > 10*time.Second {
		t.Fatalf("enroll took %s to return after the deadline", took)
	}
	requirePendingKey(t, st)
}

// TestEnrollDeadlineClassification checks, without timers racing, which
// deadline an error from the Enroll call is attributed to. The server can
// answer deadline_exceeded before the client's own timers fire, so the
// caller's context can still be live when the error arrives.
func TestEnrollDeadlineClassification(t *testing.T) {
	serverDeadline := connect.NewError(connect.CodeDeadlineExceeded, errors.New("deadline exceeded"))
	other := connect.NewError(connect.CodeUnavailable, errors.New("down"))

	t.Run("earlier caller deadline with a live context and server code", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		rctx, rcancel := context.WithTimeout(ctx, time.Hour)
		defer rcancel()
		if enrollDeadlineEnded(ctx, rctx, serverDeadline) {
			t.Fatal("a server deadline_exceeded under an earlier caller deadline counted as the enrollment timeout")
		}
	})
	t.Run("equal deadlines belong to the caller", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(time.Minute))
		defer cancel()
		deadline, _ := ctx.Deadline()
		rctx, rcancel := context.WithDeadline(ctx, deadline)
		defer rcancel()
		if enrollDeadlineEnded(ctx, rctx, serverDeadline) {
			t.Fatal("equal deadlines counted as the enrollment timeout")
		}
	})
	t.Run("expired caller context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		rctx, rcancel := context.WithTimeout(ctx, time.Hour)
		defer rcancel()
		cancel()
		if enrollDeadlineEnded(ctx, rctx, context.Canceled) {
			t.Fatal("a cancelled caller context counted as the enrollment timeout")
		}
	})
	t.Run("no caller deadline and server code", func(t *testing.T) {
		rctx, rcancel := context.WithTimeout(context.Background(), time.Hour)
		defer rcancel()
		if !enrollDeadlineEnded(context.Background(), rctx, serverDeadline) {
			t.Fatal("the enrollment deadline answered by the server did not count as the enrollment timeout")
		}
	})
	t.Run("earlier enrollment deadline with a later caller deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		rctx, rcancel := context.WithTimeout(ctx, time.Minute)
		defer rcancel()
		if !enrollDeadlineEnded(ctx, rctx, serverDeadline) {
			t.Fatal("the earlier enrollment deadline did not count as the enrollment timeout")
		}
	})
	t.Run("other errors", func(t *testing.T) {
		rctx, rcancel := context.WithTimeout(context.Background(), time.Hour)
		defer rcancel()
		if enrollDeadlineEnded(context.Background(), rctx, other) {
			t.Fatal("an unrelated error counted as the enrollment timeout")
		}
	})
}

// lateReplyAgent wraps the AgentService client and answers Enroll with a
// nominal success after before returns, like a reply that was already in
// flight when the call's context ended. before sees the call's context.
type lateReplyAgent struct {
	ownsandv1connect.AgentServiceClient
	before func(ctx context.Context)
}

func (a lateReplyAgent) Enroll(ctx context.Context, _ *connect.Request[ownsandv1.EnrollRequest]) (*connect.Response[ownsandv1.EnrollResponse], error) {
	a.before(ctx)
	return connect.NewResponse(&ownsandv1.EnrollResponse{DeviceId: "late-device", OrganizationId: "late-org"}), nil
}

// requireNothingPersisted checks that a rejected late reply left the pending
// key, no device ID, no API origin and no removal record.
func requireNothingPersisted(t *testing.T, st *store.Store) []byte {
	t.Helper()
	pubKey := requirePendingKey(t, st)
	state, err := st.LoadAgent()
	if errors.Is(err, store.ErrNotFound) {
		state, err = &store.AgentState{}, nil
	}
	if err != nil {
		t.Fatal(err)
	}
	if state.APIURL != "" || state.Removal != (store.RemovalRecord{}) {
		t.Fatalf("agent state persisted by a rejected reply: %+v", state)
	}
	return pubKey
}

// requireRetryEnrolls checks that a retry with the real control plane
// completes with the pending key.
func requireRetryEnrolls(t *testing.T, cp *testcp.Server, st *store.Store, client *cpclient.Client, pubKey []byte) {
	t.Helper()
	client.Agent = ownsandv1connect.NewAgentServiceClient(client.HTTP, client.APIURL)
	id, err := Enroll(t.Context(), st, client, testcp.Token, "host", quietLogger())
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if id.DeviceID == "" {
		t.Fatalf("retry identity: %+v", id)
	}
	keys := cp.EnrollPublicKeys()
	if len(keys) != 1 || !bytes.Equal(keys[0], pubKey) {
		t.Fatalf("public keys sent: %x, want once %x", keys, pubKey)
	}
}

// TestEnrollRejectsReplyAfterCancellation checks that a success reply that
// arrives after the caller cancelled completes nothing and ends with the
// caller's error, and that a retry then enrolls with the pending key.
func TestEnrollRejectsReplyAfterCancellation(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	client.Agent = lateReplyAgent{client.Agent, func(context.Context) { cancel() }}

	_, err := Enroll(ctx, st, client, testcp.Token, "host", quietLogger())
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrEnrollTimeout) {
		t.Fatalf("enroll error = %v, want a cancellation", err)
	}
	pubKey := requireNothingPersisted(t, st)
	requireRetryEnrolls(t, cp, st, client, pubKey)
}

// TestEnrollRejectsReplyAfterCallerDeadline checks the same for a caller
// deadline that is shorter than the enrollment deadline. The deadline passes
// only after the call reached the fake, which then answers.
func TestEnrollRejectsReplyAfterCallerDeadline(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	client.AuthTimeout = time.Hour
	ctx := newControlledDeadlineContext(t, time.Now().Add(30*time.Minute))
	entered := make(chan struct{})
	var enteredOnce sync.Once
	client.Agent = lateReplyAgent{client.Agent, func(ctx context.Context) {
		enteredOnce.Do(func() { close(entered) })
		<-ctx.Done()
	}}

	result := enrollAsync(t, ctx, st, client)
	select {
	case <-entered:
	case r := <-result:
		t.Fatalf("enrollment returned before reaching the control plane: error = %v", r.err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for enrollment to reach the control plane")
	}
	ctx.expire()
	r := awaitEnrollResult(t, result, "enrollment to return after the caller deadline")
	if !errors.Is(r.err, context.DeadlineExceeded) || errors.Is(r.err, ErrEnrollTimeout) {
		t.Fatalf("enroll error = %v, want the caller's deadline", r.err)
	}
	pubKey := requireNothingPersisted(t, st)
	requireRetryEnrolls(t, cp, st, client, pubKey)
}

// TestEnrollRejectsReplyAfterEnrollmentDeadline checks that a success reply
// that arrives after the enrollment deadline ended the call completes
// nothing and ends with ErrEnrollTimeout.
func TestEnrollRejectsReplyAfterEnrollmentDeadline(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	client.AuthTimeout = 100 * time.Millisecond
	client.Agent = lateReplyAgent{client.Agent, func(ctx context.Context) { <-ctx.Done() }}

	_, err := Enroll(t.Context(), st, client, testcp.Token, "host", quietLogger())
	if !errors.Is(err, ErrEnrollTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("enroll error = %v, want ErrEnrollTimeout and DeadlineExceeded", err)
	}
	pubKey := requireNothingPersisted(t, st)
	requireRetryEnrolls(t, cp, st, client, pubKey)
}

// enrollAtDeadlineFixture returns a store and a client for a synctest
// bubble. The client uses no network: the fake Agent answers in place of
// it. Its Enroll call answers with a nominal success at the instant of the
// call context's deadline, which the bubble's fake clock makes exact.
func enrollAtDeadlineFixture(t *testing.T, authTimeout time.Duration) (*store.Store, *cpclient.Client) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	client, err := cpclient.New("http://127.0.0.1:1", nil)
	if err != nil {
		t.Fatal(err)
	}
	client.AuthTimeout = authTimeout
	client.Agent = lateReplyAgent{client.Agent, func(ctx context.Context) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Error("the Enroll call has no deadline")
			return
		}
		time.Sleep(time.Until(deadline))
	}}
	return st, client
}

// requireOnTimeRetryReusesKey checks that a retry whose reply is on time
// enrolls with the pending key that the rejected reply left.
func requireOnTimeRetryReusesKey(t *testing.T, st *store.Store, client *cpclient.Client, pubKey []byte) {
	t.Helper()
	client.Agent = lateReplyAgent{client.Agent, func(context.Context) {}}
	id, err := Enroll(t.Context(), st, client, testcp.Token, "host", quietLogger())
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if id.DeviceID != "late-device" {
		t.Fatalf("retry identity: %+v", id)
	}
	key, err := identity.FromSeed(id.PrivateKeySeed)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(key.PublicKey(), pubKey) {
		t.Fatalf("retry key = %x, want the pending key %x", key.PublicKey(), pubKey)
	}
}

// TestEnrollRejectsReplyAtCallerDeadline checks that a success reply that
// returns at exactly the caller's deadline completes nothing, whether or not
// the deadline timer published the context's error first. The reply ends
// with the caller's deadline, not the enrollment timeout, and a retry
// enrolls with the pending key.
func TestEnrollRejectsReplyAtCallerDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st, client := enrollAtDeadlineFixture(t, time.Hour)
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		_, err := Enroll(ctx, st, client, testcp.Token, "host", quietLogger())
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrEnrollTimeout) {
			t.Fatalf("enroll error = %v, want the caller's deadline", err)
		}
		pubKey := requireNothingPersisted(t, st)
		requireOnTimeRetryReusesKey(t, st, client, pubKey)
	})
}

// TestEnrollRejectsReplyAtEnrollmentDeadline checks the same for the
// enrollment deadline: a reply at exactly the deadline instant completes
// nothing and ends with ErrEnrollTimeout.
func TestEnrollRejectsReplyAtEnrollmentDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st, client := enrollAtDeadlineFixture(t, 30*time.Second)

		_, err := Enroll(t.Context(), st, client, testcp.Token, "host", quietLogger())
		if !errors.Is(err, ErrEnrollTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("enroll error = %v, want ErrEnrollTimeout and DeadlineExceeded", err)
		}
		pubKey := requireNothingPersisted(t, st)
		requireOnTimeRetryReusesKey(t, st, client, pubKey)
	})
}

// TestEnrollRejectsReplyAtDeadlineBeforeTimer checks, without a timer race,
// the state between the deadline and its timer: the call context has a
// deadline that is not after the clock and no error yet. The enrollment
// deadline is classified like the timer-published one.
func TestEnrollRejectsReplyAtDeadlineBeforeTimer(t *testing.T) {
	t.Run("elapsed deadline without error", func(t *testing.T) {
		ctx := newControlledDeadlineContext(t, time.Now().Add(-time.Second))
		if ctx.Err() != nil || !enrollDeadlineElapsed(ctx) {
			t.Fatalf("enrollDeadlineElapsed = %v with error %v, want true without error", enrollDeadlineElapsed(ctx), ctx.Err())
		}
	})
	t.Run("future deadline", func(t *testing.T) {
		ctx := newControlledDeadlineContext(t, time.Now().Add(time.Hour))
		if enrollDeadlineElapsed(ctx) {
			t.Fatal("enrollDeadlineElapsed = true before the deadline")
		}
	})
	t.Run("no deadline", func(t *testing.T) {
		if enrollDeadlineElapsed(t.Context()) {
			t.Fatal("enrollDeadlineElapsed = true without a deadline")
		}
	})
	t.Run("ended context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if !enrollDeadlineElapsed(ctx) {
			t.Fatal("enrollDeadlineElapsed = false after the context ended")
		}
	})
}

// TestEnrollOnTimeReplyCompletes is the control: the same fake answering in
// time completes enrollment.
func TestEnrollOnTimeReplyCompletes(t *testing.T) {
	_, st, client := newEnrollFixture(t)
	client.Agent = lateReplyAgent{client.Agent, func(context.Context) {}}

	id, err := Enroll(t.Context(), st, client, testcp.Token, "host", quietLogger())
	if err != nil {
		t.Fatal(err)
	}
	if id.DeviceID != "late-device" || id.OrganizationID != "late-org" {
		t.Fatalf("identity: %+v", id)
	}
	state, err := st.LoadAgent()
	if err != nil {
		t.Fatal(err)
	}
	if state.APIURL != client.APIURL {
		t.Fatalf("APIURL = %q, want %q", state.APIURL, client.APIURL)
	}
}

// TestEnrollRejectsReplyWithoutOrganizationID checks that a success reply
// that has a device ID and no organization ID completes nothing, ends with a
// readable error, keeps the pending key, and that a retry with a complete
// reply enrolls with the same key and stores both IDs.
func TestEnrollRejectsReplyWithoutOrganizationID(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	cp.ConsumeEnrollToken()
	cp.OmitNextEnrollOrganizationID()

	id, err := Enroll(t.Context(), st, client, testcp.Token, "host", quietLogger())
	if err == nil || !strings.Contains(err.Error(), "missing organization ID") || id != nil {
		t.Fatalf("enroll = %+v, %v; want a missing organization ID error", id, err)
	}
	pending, err := st.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if pending.DeviceID != "" || pending.OrganizationID != "" || pending.PrivateKeySeed == nil {
		t.Fatalf("incomplete reply changed the pending identity: %+v", pending)
	}
	pubKey := requireNothingPersisted(t, st)

	id, err = Enroll(t.Context(), st, client, testcp.Token, "host", quietLogger())
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if id.DeviceID == "" || id.OrganizationID != testcp.OrganizationID {
		t.Fatalf("retry identity: %+v", id)
	}
	stored, err := st.LoadIdentity()
	if err != nil {
		t.Fatal(err)
	}
	if stored.DeviceID != id.DeviceID || stored.OrganizationID != testcp.OrganizationID || !bytes.Equal(stored.PrivateKeySeed, pending.PrivateKeySeed) {
		t.Fatalf("stored identity after retry: %+v", stored)
	}
	keys := cp.EnrollPublicKeys()
	if len(keys) != 2 || !bytes.Equal(keys[0], pubKey) || !bytes.Equal(keys[1], pubKey) {
		t.Fatalf("public keys sent: %x, want twice %x", keys, pubKey)
	}
	state, err := st.LoadAgent()
	if err != nil {
		t.Fatal(err)
	}
	if state.APIURL != client.APIURL {
		t.Fatalf("APIURL = %q, want %q", state.APIURL, client.APIURL)
	}
}

// TestEnrollRejectsUnreadableAgentStateBeforeRPC checks that an existing
// agent.json that cannot be read ends enrollment with an error that names the
// file, before the key write and before any Enroll call.
func TestEnrollRejectsUnreadableAgentStateBeforeRPC(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write func(t *testing.T, path string)
	}{
		{"invalid JSON", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"top-level null", func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("null"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"directory", func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp, st, client := newEnrollFixture(t)
			tc.write(t, st.Path(store.AgentFile))

			_, err := Enroll(t.Context(), st, client, testcp.Token, "host", quietLogger())
			if err == nil || !strings.Contains(err.Error(), store.AgentFile) {
				t.Fatalf("enroll error = %v, want an error naming %s", err, store.AgentFile)
			}
			if keys := cp.EnrollPublicKeys(); len(keys) != 0 {
				t.Fatalf("Enroll calls = %d, want 0", len(keys))
			}
			if _, err := st.LoadIdentity(); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("identity after failed enroll: %v, want ErrNotFound", err)
			}
		})
	}
}

// TestEnrollAllowsAbsentOrEmptyAgentState is the control: no agent.json and an
// empty object both enroll.
func TestEnrollAllowsAbsentOrEmptyAgentState(t *testing.T) {
	for _, content := range []string{"", "{}"} {
		t.Run("content="+content, func(t *testing.T) {
			cp, st, client := newEnrollFixture(t)
			if content != "" {
				if err := os.WriteFile(st.Path(store.AgentFile), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			id, err := Enroll(t.Context(), st, client, testcp.Token, "host", quietLogger())
			if err != nil {
				t.Fatal(err)
			}
			if id.DeviceID == "" || len(cp.EnrollPublicKeys()) != 1 {
				t.Fatalf("identity %+v, calls %d", id, len(cp.EnrollPublicKeys()))
			}
			state, err := st.LoadAgent()
			if err != nil || state.APIURL != client.APIURL {
				t.Fatalf("agent state %+v, err %v", state, err)
			}
		})
	}
}
