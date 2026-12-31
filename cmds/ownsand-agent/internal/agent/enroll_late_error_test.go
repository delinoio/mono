// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/testcp"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

// lateErrorAgent wraps the AgentService client and answers Enroll with err
// after before returns, like an error response that the client already held
// when the call's context ended. before sees the call's context.
type lateErrorAgent struct {
	ownsandv1connect.AgentServiceClient
	before func(ctx context.Context)
	err    error
}

func (a lateErrorAgent) Enroll(ctx context.Context, _ *connect.Request[ownsandv1.EnrollRequest]) (*connect.Response[ownsandv1.EnrollResponse], error) {
	a.before(ctx)
	return nil, a.err
}

func unavailableError() error {
	return connect.NewError(connect.CodeUnavailable, errors.New("control plane unavailable"))
}

// requireRPCError checks that the RPC error stays identifiable.
func requireRPCError(t *testing.T, err, rpcErr error) {
	t.Helper()
	if !errors.Is(err, rpcErr) || connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("enroll error = %v, want it to keep the RPC error", err)
	}
}

// TestEnrollLateErrorAfterCancellation checks that an RPC error that returns
// after the caller cancelled ends with the caller's cancellation, keeps the
// pending key, and that a retry enrolls with it.
func TestEnrollLateErrorAfterCancellation(t *testing.T) {
	t.Parallel()
	cp, st, client := newEnrollFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	rpcErr := unavailableError()
	client.Agent = lateErrorAgent{client.Agent, func(context.Context) { cancel() }, rpcErr}

	_, err := Enroll(ctx, st, client, testcp.Token, "host", quietLogger())
	if !errors.Is(err, context.Canceled) || errors.Is(err, ErrEnrollTimeout) {
		t.Fatalf("enroll error = %v, want a cancellation", err)
	}
	requireRPCError(t, err, rpcErr)
	pubKey := requireNothingPersisted(t, st)
	requireRetryEnrolls(t, cp, st, client, pubKey)
}

// TestEnrollLateErrorAfterCallerDeadline checks the same for a caller
// deadline that is shorter than the enrollment deadline. The deadline passes
// only after the call reached the fake, which then answers.
func TestEnrollLateErrorAfterCallerDeadline(t *testing.T) {
	t.Parallel()
	cp, st, client := newEnrollFixture(t)
	client.AuthTimeout = time.Hour
	ctx := newControlledDeadlineContext(t, time.Now().Add(30*time.Minute))
	entered := make(chan struct{})
	var enteredOnce sync.Once
	rpcErr := unavailableError()
	client.Agent = lateErrorAgent{client.Agent, func(ctx context.Context) {
		enteredOnce.Do(func() { close(entered) })
		<-ctx.Done()
	}, rpcErr}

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
	requireRPCError(t, r.err, rpcErr)
	pubKey := requireNothingPersisted(t, st)
	requireRetryEnrolls(t, cp, st, client, pubKey)
}

// sleepToDeadline returns at exactly the call context's deadline in a
// synctest bubble, whether or not the deadline timer published the context's
// error first.
func sleepToDeadline(t *testing.T) func(context.Context) {
	return func(ctx context.Context) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Error("the Enroll call has no deadline")
			return
		}
		time.Sleep(time.Until(deadline))
	}
}

// TestEnrollLateErrorAtCallerDeadline checks that an RPC error that returns
// at exactly the caller's deadline ends with that deadline.
func TestEnrollLateErrorAtCallerDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		st, client := enrollAtDeadlineFixture(t, time.Hour)
		rpcErr := unavailableError()
		client.Agent = lateErrorAgent{client.Agent, sleepToDeadline(t), rpcErr}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()

		_, err := Enroll(ctx, st, client, testcp.Token, "host", quietLogger())
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrEnrollTimeout) {
			t.Fatalf("enroll error = %v, want the caller's deadline", err)
		}
		requireRPCError(t, err, rpcErr)
		pubKey := requireNothingPersisted(t, st)
		requireOnTimeRetryReusesKey(t, st, client, pubKey)
	})
}

// TestEnrollLateErrorAfterEnrollmentDeadline checks that an RPC error that
// returns after the enrollment deadline, with an active caller, is still the
// enrollment timeout.
func TestEnrollLateErrorAfterEnrollmentDeadline(t *testing.T) {
	t.Parallel()
	cp, st, client := newEnrollFixture(t)
	client.AuthTimeout = 100 * time.Millisecond
	client.Agent = lateErrorAgent{client.Agent, func(ctx context.Context) { <-ctx.Done() }, unavailableError()}

	_, err := Enroll(t.Context(), st, client, testcp.Token, "host", quietLogger())
	if !errors.Is(err, ErrEnrollTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("enroll error = %v, want ErrEnrollTimeout and DeadlineExceeded", err)
	}
	pubKey := requireNothingPersisted(t, st)
	requireRetryEnrolls(t, cp, st, client, pubKey)
}

// TestEnrollErrorWithActiveContext is the control: an RPC error while the
// caller is active gets no context error.
func TestEnrollErrorWithActiveContext(t *testing.T) {
	t.Parallel()
	cp, st, client := newEnrollFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
	defer cancel()
	rpcErr := unavailableError()
	client.Agent = lateErrorAgent{client.Agent, func(context.Context) {}, rpcErr}

	_, err := Enroll(ctx, st, client, testcp.Token, "host", quietLogger())
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrEnrollTimeout) {
		t.Fatalf("enroll error = %v, want only the RPC error", err)
	}
	requireRPCError(t, err, rpcErr)
	pubKey := requireNothingPersisted(t, st)
	requireRetryEnrolls(t, cp, st, client, pubKey)
}
