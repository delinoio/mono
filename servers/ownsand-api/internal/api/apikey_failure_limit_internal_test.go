// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/servers/internal/ratelimit"
	"github.com/delinoio/mono/servers/ownsand-api/internal/auth"
)

// TestAPIKeyFailurePerClientDenial checks a failed validation that passes the
// first per-client check but loses the last token to a concurrent failure of
// the same client before it takes its own.
func TestAPIKeyFailurePerClientDenial(t *testing.T) {
	t.Parallel()
	const client = "203.0.113.7"
	now := time.Unix(1_800_000_000, 0)
	perClient := ratelimit.New(0.001, 1, func() time.Time { return now })
	// The per-prefix limiter runs between the two per-client calls, so its
	// clock stands in for the concurrent failure.
	perPrefix := ratelimit.New(1, 10, func() time.Time {
		perClient.Allow(client, 1)
		return now
	})
	a := &Authenticator{Service: &Service{Limits: Limits{PerClient: perClient, PerPrefix: perPrefix}}}
	// A malformed key fails without a database lookup.
	token := auth.SecretAPIKey.Prefix() + strings.Repeat("x", 8)

	_, err := a.Authenticate(t.Context(), "Bearer "+token, client)

	if code := connect.CodeOf(err); code != connect.CodeResourceExhausted {
		t.Fatalf("code = %v, want %v (error %v)", code, connect.CodeResourceExhausted, err)
	}
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		t.Fatalf("error %v is not a Connect error", err)
	}
	var retry time.Duration
	for _, detail := range connectErr.Details() {
		value, err := detail.Value()
		if err != nil {
			t.Fatal(err)
		}
		if d, ok := value.(*ownsandv1.ErrorDetail); ok {
			retry = d.GetRetryAfter().AsDuration()
		}
	}
	if retry <= 0 {
		t.Fatalf("ErrorDetail.retry_after = %v, want more than zero", retry)
	}
}
