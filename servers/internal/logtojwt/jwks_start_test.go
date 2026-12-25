// SPDX-License-Identifier: FSL-1.1-ALv2

package logtojwt

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// jwksStartTimeout bounds every wait on the JWKS fixture. It is a failure
// deadline, not a pacing delay: a passing run never waits for it.
const jwksStartTimeout = 10 * time.Second

// waitForJWKSStart waits until the JWKS handler reports its first request,
// the validation finishes early, or the deadline passes. An early result or a
// missing signal is returned as a local diagnostic instead of hanging.
//
// A handler start that is already buffered wins over a completed validation:
// the select below picks randomly when both are ready, so on a completion it
// checks the start channel once more. When the start is present the helper
// accepts it and returns the consumed validation result on a replacement
// channel, so the caller still reads the original result. Callers must read
// the validation result from the returned channel, not from done.
func waitForJWKSStart(started <-chan context.Context, done <-chan error, deadline time.Duration) (<-chan error, error) {
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case <-started:
		return done, nil
	case err := <-done:
		select {
		case <-started:
			replay := make(chan error, 1)
			replay <- err
			return replay, nil
		default:
		}
		return nil, fmt.Errorf("validation returned before the JWKS request started (err=%w)", wrapNil(err))
	case <-timer.C:
		return nil, errors.New("JWKS handler never received a request before the test deadline")
	}
}

// wrapNil lets %w carry a nil validation result without a nil-wrap panic.
func wrapNil(err error) error {
	if err == nil {
		return errors.New("<nil>")
	}
	return err
}

func TestValidatorRejectsInvalidTypeBeforeFetch(t *testing.T) {
	t.Parallel()
	key := newEdKey(t, "key")
	f := newCacheFixture(t, key.Public())
	gate := f.park(t, key.Public())
	v := NewValidator(f.config)
	raw := signToken(t, jose.EdDSA, key, "JWT", testClaims(f.now))
	_, err := waitForJWKSStart(gate.started, validateAsync(v, t.Context(), raw), jwksStartTimeout)
	assertReason(t, err, RejectTokenType, nil)
	assertRequests(t, f, 0)
}
