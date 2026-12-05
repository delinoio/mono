// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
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

// TestEnrollEarlierCallerDeadlineWins checks that a caller deadline that is
// shorter than the enrollment deadline ends the call as the caller's
// deadline, not as the enrollment timeout.
func TestEnrollEarlierCallerDeadlineWins(t *testing.T) {
	_, st, client := stalledEnrollSetup(t, time.Hour)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	began := time.Now()
	_, err := Enroll(ctx, st, client, testcp.Token, "host", quietLogger())
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrEnrollTimeout) {
		t.Fatalf("enroll error = %v, want the caller's deadline", err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Fatalf("enroll took %s", took)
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
// deadline that is shorter than the enrollment deadline.
func TestEnrollRejectsReplyAfterCallerDeadline(t *testing.T) {
	cp, st, client := newEnrollFixture(t)
	client.AuthTimeout = time.Hour
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	t.Cleanup(cancel)
	client.Agent = lateReplyAgent{client.Agent, func(ctx context.Context) { <-ctx.Done() }}

	_, err := Enroll(ctx, st, client, testcp.Token, "host", quietLogger())
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrEnrollTimeout) {
		t.Fatalf("enroll error = %v, want the caller's deadline", err)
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
