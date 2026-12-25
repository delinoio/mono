// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/ownsand-api/internal/testenv"
)

const (
	// billingFixtureTimeout bounds each database operation and RPC of the
	// shared billing fixtures. The Env clients have no HTTP timeout, so
	// without the bound a stalled control plane or a held row lock blocks the
	// test until the package test deadline and skips its cleanup.
	billingFixtureTimeout = testenv.FixtureRPCTimeout
	// billingTestTimeout bounds the direct database and RPC calls of one
	// billing test, which share one context.
	billingTestTimeout = 2 * time.Minute
)

// billingContext returns the context of the direct calls of one billing test.
func billingContext(t testing.TB) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), billingTestTimeout)
	t.Cleanup(cancel)
	return ctx
}

// billingStage runs one billing fixture operation within timeout and the
// deadline of parent. A missed deadline is reported with the stage name; other
// errors are returned unchanged, and the wrapped error keeps its Connect code.
func billingStage(parent context.Context, timeout time.Duration, stage string, op func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	err := op(ctx)
	// A server can report the propagated deadline before the client context
	// expires.
	if err != nil && (errors.Is(ctx.Err(), context.DeadlineExceeded) || connect.CodeOf(err) == connect.CodeDeadlineExceeded) {
		return fmt.Errorf("billing fixture stage %q missed its deadline (limit %v): %w", stage, timeout, errors.Join(context.DeadlineExceeded, err))
	}
	return err
}

// runGatedCall runs one gated call within timeout and returns its error. A
// stalled call stops the test: billingReasonOf would otherwise read the
// deadline error as "no billing error" and pass.
func runGatedCall(t testing.TB, c gatedCall, timeout time.Duration) error {
	t.Helper()
	err := billingStage(t.Context(), timeout, c.name, c.call)
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("gated call: %v", err)
	}
	return err
}
