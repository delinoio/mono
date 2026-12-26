// SPDX-License-Identifier: FSL-1.1-ALv2

package polar

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// delayedTransport answers after a delay, or fails when the request ends first.
type delayedTransport struct {
	delay  time.Duration
	status int
	body   string
}

func (d delayedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	timer := time.NewTimer(d.delay)
	defer timer.Stop()
	select {
	case <-req.Context().Done():
		return nil, req.Context().Err()
	case <-timer.C:
	}
	return &http.Response{
		StatusCode: d.status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(d.body)),
		Request:    req,
	}, nil
}

// The clients that New builds keep their timeouts here; only the transport is
// a fake. The clock of the synctest bubble makes the delays take no real time.
func TestDefaultClientTimeouts(t *testing.T) {
	t.Parallel()
	charge := func(ctx context.Context, c *Client) error {
		_, err := c.FinalizeOrder(ctx, "order_1")
		return err
	}
	read := func(ctx context.Context, c *Client) error {
		_, err := c.GetOrder(ctx, "order_1")
		return err
	}
	const paid = `{"id":"order_1","status":"paid"}`
	tests := []struct {
		name        string
		call        func(context.Context, *Client) error
		answer      delayedTransport
		want        Outcome
		wantCode    string
		wantElapsed time.Duration
		wantTimeout bool
	}{
		{name: "prompt charge", call: charge, answer: delayedTransport{0, http.StatusOK, paid}, want: OutcomeOK},
		{name: "slow charge", call: charge, answer: delayedTransport{17 * time.Second, http.StatusOK, paid},
			want: OutcomeOK, wantElapsed: 17 * time.Second},
		{name: "slow decline", call: charge,
			answer: delayedTransport{17 * time.Second, http.StatusPaymentRequired, `{"error":"PaymentFailed"}`},
			want:   OutcomeRejected, wantCode: CodePaymentFailed, wantElapsed: 17 * time.Second},
		{name: "charge without an answer in time", call: charge, answer: delayedTransport{21 * time.Second, http.StatusOK, paid},
			want: OutcomeUnknown, wantElapsed: ChargeTimeout, wantTimeout: true},
		{name: "other request without an answer in time", call: read, answer: delayedTransport{17 * time.Second, http.StatusOK, paid},
			want: OutcomeUnknown, wantElapsed: requestTimeout, wantTimeout: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				client := New(Config{BaseURL: "http://polar.invalid", AccessToken: "key"})
				client.http.Transport = tc.answer
				client.chargeHTTP.Transport = tc.answer
				start := time.Now()
				err := tc.call(context.Background(), client)
				if elapsed := time.Since(start); elapsed != tc.wantElapsed {
					t.Errorf("the call took %v, want %v", elapsed, tc.wantElapsed)
				}
				if got := Classify(err); got != tc.want {
					t.Errorf("Classify() = %v, want %v (%v)", got, tc.want, err)
				}
				if got := ErrorCode(err); got != tc.wantCode {
					t.Errorf("ErrorCode() = %q, want %q", got, tc.wantCode)
				}
				if got := errors.Is(err, context.DeadlineExceeded); got != tc.wantTimeout {
					t.Errorf("deadline exceeded = %v, want %v (%v)", got, tc.wantTimeout, err)
				}
			})
		})
	}
}

// A client that the caller supplies keeps its own timeout for every request.
func TestSuppliedClientKeepsItsTimeout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		client := New(Config{BaseURL: "http://polar.invalid", AccessToken: "key", Client: &http.Client{
			Timeout:   5 * time.Second,
			Transport: delayedTransport{6 * time.Second, http.StatusOK, `{"id":"order_1","status":"paid"}`},
		}})
		start := time.Now()
		if _, err := client.FinalizeOrder(context.Background(), "order_1"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("FinalizeOrder() = %v, want a timeout", err)
		}
		if elapsed := time.Since(start); elapsed != 5*time.Second {
			t.Errorf("the call took %v, want the 5-second timeout of the supplied client", elapsed)
		}
	})
}
