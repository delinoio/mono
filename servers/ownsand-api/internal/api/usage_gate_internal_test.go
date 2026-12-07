// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
)

// blockingUsage is a UsageRecorder whose Add reports the call it received and
// then blocks until the test releases it. It stands for a slow usage store, so
// the test can observe the drain while the interceptor accounts the finished
// RPC.
type blockingUsage struct {
	entered chan gateUsageCall
	release chan struct{}
}

type gateUsageCall struct {
	orgID    string
	meter    ownsandv1.BillingMeter
	quantity int64
}

func (b blockingUsage) Add(orgID string, meter ownsandv1.BillingMeter, _ time.Time, q int64) {
	b.entered <- gateUsageCall{orgID: orgID, meter: meter, quantity: q}
	<-b.release
}

// TestDrainUsageWaitsForRecordingRequest checks that DrainUsage returns only
// after the metering interceptor recorded the usage of a billed unary RPC
// after its handler returned, and that an RPC that never ends makes it return
// ErrUsageDrainIncomplete when its context ends.
//
// The handler records nothing itself: the usage comes from the interceptor
// accounting step that runs after the handler, so a regression that skips that
// step or leaves the gate before it makes this test fail.
func TestDrainUsageWaitsForRecordingRequest(t *testing.T) {
	t.Parallel()
	const orgID = "0190f3a4-0000-7000-8000-000000000001"
	s := &Service{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Now: time.Now}
	usage := blockingUsage{entered: make(chan gateUsageCall, 1), release: make(chan struct{})}
	releaseUsage := sync.OnceFunc(func() { close(usage.release) })
	t.Cleanup(releaseUsage)
	s.Usage = usage
	m := &meterInterceptor{s: s}
	const procedure = ownsandv1connect.SandboxServiceListSandboxesProcedure
	const fixtureTimeout = 5 * time.Second

	release := make(chan struct{})
	releaseHandler := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseHandler)
	entered := make(chan struct{})
	finished := make(chan struct{})
	handler := m.WrapUnary(func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) {
		close(entered)
		<-release
		return nil, nil
	})
	// The authentication interceptor and the handler fill these RPC fields
	// before the metering interceptor reads them after the handler.
	info := &rpcInfo{
		principal:      auth.Principal{Kind: ownsandv1.PrincipalKind_PRINCIPAL_KIND_USER, ID: "0190f3a4-0000-7000-8000-0000000000aa"},
		organizationID: orgID,
	}
	rpcCtx := context.WithValue(context.Background(), rpcInfoKey{}, info)
	go func() {
		defer close(finished)
		_, _ = handler(rpcCtx, fakeRequest{procedure: procedure})
	}()
	select {
	case <-entered:
	case <-time.After(fixtureTimeout):
		t.Fatal("timed out waiting for the billed handler to enter")
	}

	// Not drained while the handler is running: a short context ends first.
	short, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	err := s.DrainUsage(short)
	cancel()
	if !errors.Is(err, ErrUsageDrainIncomplete) {
		t.Fatalf("DrainUsage with a running request = %v, want ErrUsageDrainIncomplete", err)
	}

	// Let the handler return. The interceptor then accounts the RPC, and the
	// recorder blocks inside Add.
	releaseHandler()
	var call gateUsageCall
	select {
	case call = <-usage.entered:
	case <-time.After(fixtureTimeout):
		t.Fatal("the metering interceptor did not record usage after the handler returned")
	}
	if call.orgID != orgID || call.meter != ownsandv1.BillingMeter_BILLING_METER_CLASS_B_RPC || call.quantity != 1 {
		t.Errorf("recorded usage = %+v, want organization %q, class B RPC meter, quantity 1", call, orgID)
	}

	// Not drained while the accounting of the finished RPC is blocked in Add.
	short, cancel = context.WithTimeout(t.Context(), 20*time.Millisecond)
	err = s.DrainUsage(short)
	cancel()
	if !errors.Is(err, ErrUsageDrainIncomplete) {
		t.Fatalf("DrainUsage while usage accounting is blocked = %v, want ErrUsageDrainIncomplete", err)
	}
	drainCtx, cancelDrain := context.WithTimeout(t.Context(), fixtureTimeout)
	defer cancelDrain()
	drained := make(chan error, 1)
	go func() { drained <- s.DrainUsage(drainCtx) }()
	select {
	case err := <-drained:
		t.Fatalf("DrainUsage returned %v before the usage accounting finished", err)
	case <-time.After(20 * time.Millisecond):
	}

	releaseUsage()
	select {
	case err := <-drained:
		if err != nil {
			t.Fatalf("DrainUsage = %v", err)
		}
	case <-time.After(fixtureTimeout):
		t.Fatal("timed out waiting for the background DrainUsage result")
	}
	select {
	case <-finished:
	case <-time.After(fixtureTimeout):
		t.Fatal("timed out waiting for the billed handler to finish")
	}
	idleCtx, cancelIdle := context.WithTimeout(t.Context(), fixtureTimeout)
	defer cancelIdle()
	if err := s.DrainUsage(idleCtx); err != nil {
		t.Errorf("DrainUsage with no request = %v", err)
	}
}

// TestDrainUsageIgnoresUnbilledRPC checks that an RPC that records no usage,
// such as the agent channel, does not hold the drain.
func TestDrainUsageIgnoresUnbilledRPC(t *testing.T) {
	t.Parallel()
	s := &Service{Logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), Now: time.Now, Usage: blockingUsage{entered: make(chan gateUsageCall, 1), release: make(chan struct{})}}
	m := &meterInterceptor{s: s}
	const fixtureTimeout = 5 * time.Second

	entered := make(chan struct{})
	release := make(chan struct{})
	releaseHandler := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseHandler)
	done := make(chan struct{})
	handler := m.WrapStreamingHandler(func(context.Context, connect.StreamingHandlerConn) error {
		close(entered)
		<-release
		return nil
	})
	go func() {
		defer close(done)
		_ = handler(context.Background(), fakeStreamConn{procedure: ownsandv1connect.AgentServiceChannelProcedure})
	}()
	select {
	case <-entered:
	case <-time.After(fixtureTimeout):
		t.Fatal("timed out waiting for the unbilled handler to enter")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := s.DrainUsage(ctx); err != nil {
		t.Errorf("DrainUsage with an unbilled stream = %v", err)
	}
	releaseHandler()
	select {
	case <-done:
	case <-time.After(fixtureTimeout):
		t.Fatal("timed out waiting for the unbilled handler to finish")
	}
}

// TestUsageGateWithoutMetering checks that a service without metering never
// blocks the drain.
func TestUsageGateWithoutMetering(t *testing.T) {
	t.Parallel()
	s := &Service{}
	leave := s.enterBilledRPC(ownsandv1connect.SandboxServiceListSandboxesProcedure)
	defer leave()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := s.DrainUsage(ctx); err != nil {
		t.Fatalf("DrainUsage without metering = %v", err)
	}
}

type fakeRequest struct {
	connect.AnyRequest
	procedure string
}

func (r fakeRequest) Spec() connect.Spec { return connect.Spec{Procedure: r.procedure} }

type fakeStreamConn struct {
	connect.StreamingHandlerConn
	procedure string
}

func (c fakeStreamConn) Spec() connect.Spec { return connect.Spec{Procedure: c.procedure} }
