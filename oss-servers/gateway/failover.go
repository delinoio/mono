// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"cmp"
	"errors"
	"math"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/native"
	"github.com/delinoio/mono/oss-servers/gateway/routing"
)

// recoveringError reports a request whose permitted routes are all waiting
// for a provider limit to end. It is still a no-route error to other callers.
type recoveringError struct{ at time.Time }

func (recoveringError) Error() string { return "every eligible route waits for a provider limit" }
func (recoveringError) Unwrap() error { return routing.ErrNoRoute }

func recovering(err error, p routing.Plan) error {
	if at := p.RetryAt(); errors.Is(err, routing.ErrNoRoute) && !at.IsZero() {
		return recoveringError{at}
	}
	return err
}

func setRetryAfter(w http.ResponseWriter, at, now time.Time) {
	w.Header().Set("Retry-After", strconv.FormatInt(int64(max(1, math.Ceil(at.Sub(now).Seconds()))), 10))
}

// exclude records a finished attempt so that no later plan of this request
// selects it again. After a refused credential, a marker without a model also
// excludes every other route with that credential.
func (op *call) exclude(c routing.Candidate, result native.Result) {
	if result.OtherCredential {
		op.tried = append(op.tried, routing.Candidate{Provider: c.Provider, Key: c.Key, Mock: c.Mock})
	}
	op.tried = append(op.tried, c)
	op.failures = append(op.failures, result)
}

func excluded(skip []routing.Candidate, c routing.Candidate) bool {
	return slices.ContainsFunc(skip, func(prior routing.Candidate) bool {
		if prior.Model == "" && c.Key != "" {
			return prior.Key == c.Key // The refused key can serve several providers.
		}
		return prior.Provider == c.Provider && prior.Key == c.Key && (prior.Model == "" || prior.Model == c.Model)
	})
}

func canFallBack(r native.Result) bool {
	return (r.Retryable || r.OtherCredential) && !r.Uncertain && !r.Committed
}

// failureRank orders the failures of one request by their use to the client.
// A limit with a known end and a temporary failure come before a problem that
// only the operator can solve.
func failureRank(r native.Result) int {
	switch {
	case r.Status == http.StatusTooManyRequests && r.Cause == native.CauseUnknown:
		return 0
	case r.Status >= 500:
		return 1
	case r.Cause == native.CauseExhausted:
		return 3
	case r.Status == http.StatusUnauthorized:
		return 5
	}
	return 4
}

// finalFailure selects the answer after every permitted route failed.
// recovery is the soonest time at which a tried or skipped route ends its
// limit. A final result that permits no fallback concerns the request itself
// or an unresolved outcome, so it stays the answer.
func finalFailure(failures []native.Result, last native.Result, skipped, recovery time.Time) (native.Result, time.Time) {
	if !canFallBack(last) {
		return last, time.Time{}
	}
	best := last
	for _, r := range failures {
		if failureRank(r) < failureRank(best) {
			best = r
		}
	}
	// Another permitted route can serve a retry when its own limit ends.
	if !skipped.IsZero() && failureRank(best) > 1 {
		best = native.Result{Status: http.StatusTooManyRequests, Code: "rate_limit", Retryable: true}
	}
	if best.Status != http.StatusTooManyRequests && best.Cause != native.CauseExhausted {
		return best, time.Time{}
	}
	return best, recovery
}

func writeFailure(w http.ResponseWriter, r *http.Request, id string, result native.Result, recovery, now time.Time) {
	retry := result.Retryable && !result.Uncertain
	if !recovery.IsZero() {
		setRetryAfter(w, recovery, now)
		retry = true
	} else if after := result.Header.Get("Retry-After"); after != "" {
		w.Header().Set("Retry-After", after)
	}
	native.Error(w, r, result.Status, cmp.Or(result.Code, "upstream_failure"), id, retry)
}
