// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"errors"
	"fmt"
	"time"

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
