// SPDX-License-Identifier: FSL-1.1-ALv2

package logtojwt

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
func waitForJWKSStart(started <-chan context.Context, done <-chan error, deadline time.Duration) error {
	timer := time.NewTimer(deadline)
	defer timer.Stop()
	select {
	case <-started:
		return nil
	case err := <-done:
		return fmt.Errorf("validation returned before the JWKS request started (err=%w)", wrapNil(err))
	case <-timer.C:
		return errors.New("JWKS handler never received a request before the test deadline")
	}
}

// wrapNil lets %w carry a nil validation result without a nil-wrap panic.
func wrapNil(err error) error {
	if err == nil {
		return errors.New("<nil>")
	}
	return err
}

func TestWaitForJWKSStartReportsEarlyCompletion(t *testing.T) {
	started := make(chan context.Context, 1)
	done := make(chan error, 1)
	done <- errUnknownKeyID
	err := waitForJWKSStart(started, done, jwksStartTimeout)
	if err == nil || !errors.Is(err, errUnknownKeyID) || !strings.Contains(err.Error(), "before the JWKS request started") {
		t.Fatalf("early completion diagnostic = %v", err)
	}
}

func TestWaitForJWKSStartReportsMissingSignal(t *testing.T) {
	started := make(chan context.Context, 1)
	done := make(chan error, 1)
	err := waitForJWKSStart(started, done, 0)
	if err == nil || !strings.Contains(err.Error(), "never received a request") {
		t.Fatalf("missing signal diagnostic = %v", err)
	}
}

func TestWaitForJWKSStartReturnsOnSignal(t *testing.T) {
	started := make(chan context.Context, 1)
	started <- t.Context()
	if err := waitForJWKSStart(started, make(chan error, 1), jwksStartTimeout); err != nil {
		t.Fatalf("signaled start returned %v", err)
	}
}

func TestValidatorRejectsInvalidTypeBeforeFetch(t *testing.T) {
	t.Parallel()
	key := newEdKey(t, "key")
	f := newCacheFixture(t, key.Public())
	gate := f.park(t, key.Public())
	v := NewValidator(f.config)
	raw := signToken(t, jose.EdDSA, key, "JWT", testClaims(f.now))
	err := waitForJWKSStart(gate.started, validateAsync(v, t.Context(), raw), jwksStartTimeout)
	assertReason(t, err, RejectTokenType, nil)
	assertRequests(t, f, 0)
}
