// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

var (
	errGrantWaitEarlyReturn = errors.New("AuthorizeRelay returned before a relay grant")
	errGrantWaitTimeout     = errors.New("no relay grant arrived before the deadline")
)

// awaitRelayGrant waits for the grant that the fake agent received. A result
// of the AuthorizeRelay call before a grant is a failure, and the RPC result
// (an error or a nil error) is wrapped so that it appears in the diagnostic.
// The deadline channel bounds the wait so that a stalled RPC or a missing
// grant fails the test instead of blocking until the go test timeout.
//
// A select picks at random among ready cases, so the order of arrival cannot
// decide the outcome there. The RPC result is therefore read without blocking
// before the wait and again after the grant arrives: a result that is already
// present when the grant is observed fails the wait even when both events are
// available at the same time.
func awaitRelayGrant(grants <-chan *ownsandv1.RelayGrant, rpcResult <-chan error, deadline <-chan time.Time) (*ownsandv1.RelayGrant, error) {
	if err, ok := pendingRelayResult(rpcResult); ok {
		return nil, err
	}
	select {
	case g := <-grants:
		if err, ok := pendingRelayResult(rpcResult); ok {
			return nil, err
		}
		return g, nil
	case err := <-rpcResult:
		return nil, earlyRelayResult(err)
	case <-deadline:
		return nil, errGrantWaitTimeout
	}
}

// pendingRelayResult reports the early-return failure for an RPC result that
// is already available, without blocking.
func pendingRelayResult(rpcResult <-chan error) (error, bool) {
	select {
	case err := <-rpcResult:
		return earlyRelayResult(err), true
	default:
		return nil, false
	}
}

func earlyRelayResult(err error) error {
	if err == nil {
		return fmt.Errorf("%w: the call succeeded", errGrantWaitEarlyReturn)
	}
	return fmt.Errorf("%w: %w", errGrantWaitEarlyReturn, err)
}

func TestAwaitRelayGrant(t *testing.T) {
	t.Parallel()
	closed := make(chan time.Time)
	close(closed)
	never := make(chan time.Time)

	t.Run("grant", func(t *testing.T) {
		grants := make(chan *ownsandv1.RelayGrant, 1)
		want := &ownsandv1.RelayGrant{GrantId: "g"}
		grants <- want
		got, err := awaitRelayGrant(grants, make(chan error), never)
		if err != nil || got != want {
			t.Fatalf("grant not returned: %v %v", got, err != nil)
		}
	})
	t.Run("early error", func(t *testing.T) {
		rpc := make(chan error, 1)
		cause := connect.NewError(connect.CodeInvalidArgument, errors.New("request_digest is required"))
		rpc <- cause
		_, err := awaitRelayGrant(make(chan *ownsandv1.RelayGrant), rpc, never)
		if !errors.Is(err, errGrantWaitEarlyReturn) || !errors.Is(err, cause) {
			t.Fatal("an early RPC error is not reported with its cause")
		}
	})
	t.Run("early success", func(t *testing.T) {
		rpc := make(chan error, 1)
		rpc <- nil
		_, err := awaitRelayGrant(make(chan *ownsandv1.RelayGrant), rpc, never)
		if !errors.Is(err, errGrantWaitEarlyReturn) {
			t.Fatal("an early RPC success is not reported")
		}
	})
	t.Run("early result with the grant also available", func(t *testing.T) {
		// Both events are buffered when the helper runs. The result arrived
		// first, so the wait must fail on every pass, not only when the
		// select happens to choose the RPC case.
		for range 200 {
			grants := make(chan *ownsandv1.RelayGrant, 1)
			rpc := make(chan error, 1)
			cause := connect.NewError(connect.CodeUnavailable, errors.New("channel closed"))
			rpc <- cause
			grants <- &ownsandv1.RelayGrant{GrantId: "g"}
			got, err := awaitRelayGrant(grants, rpc, never)
			if got != nil || !errors.Is(err, errGrantWaitEarlyReturn) || !errors.Is(err, cause) {
				t.Fatalf("a result that preceded the grant was accepted: %v %v", got, err)
			}
		}
		for range 200 {
			grants := make(chan *ownsandv1.RelayGrant, 1)
			rpc := make(chan error, 1)
			rpc <- nil
			grants <- &ownsandv1.RelayGrant{GrantId: "g"}
			got, err := awaitRelayGrant(grants, rpc, never)
			if got != nil || !errors.Is(err, errGrantWaitEarlyReturn) {
				t.Fatalf("an early success that preceded the grant was accepted: %v %v", got, err)
			}
		}
	})
	t.Run("deadline", func(t *testing.T) {
		_, err := awaitRelayGrant(make(chan *ownsandv1.RelayGrant), make(chan error), closed)
		if !errors.Is(err, errGrantWaitTimeout) {
			t.Fatal("a missing grant does not fail at the deadline")
		}
	})
}
