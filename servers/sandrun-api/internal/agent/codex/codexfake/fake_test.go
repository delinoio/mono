// SPDX-License-Identifier: FSL-1.1-ALv2

package codexfake_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex/codexfake"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const testSecret = "whsec_dGVzdC1zZWNyZXQ="

func TestSenderErrReturnsTransportError(t *testing.T) {
	t.Parallel()
	errTransport := errors.New("distinctive transport failure")
	sender := &codexfake.Sender{
		URL: "http://sandrun.invalid/webhooks/openai/x", Secret: testSecret,
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errTransport })},
	}
	// A worker goroutine calls SendErr; it must return the error without
	// failing the test from that goroutine.
	type result struct {
		status int
		err    error
	}
	done := make(chan result, 1)
	go func() {
		status, err := sender.SendErr(t.Context(), codexfake.Delivery{ID: "wh_stub", Body: []byte("{}")})
		done <- result{status, err}
	}()
	r := <-done
	if !errors.Is(r.err, errTransport) || r.status != 0 {
		t.Fatalf("SendErr = %d, %v, want 0 and the transport error", r.status, r.err)
	}
}

func TestSenderErrReturnsHTTPStatus(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(server.Close)
	sender := &codexfake.Sender{URL: server.URL, Secret: testSecret, Client: server.Client()}
	status, err := sender.SendErr(t.Context(), codexfake.Delivery{ID: "wh_status", Body: []byte("{}")})
	if err != nil || status != http.StatusTeapot {
		t.Fatalf("SendErr = %d, %v, want %d", status, err, http.StatusTeapot)
	}
	if got := sender.Send(t, codexfake.Delivery{ID: "wh_send", Body: []byte("{}")}); got != http.StatusTeapot {
		t.Fatalf("Send = %d, want %d", got, http.StatusTeapot)
	}
}

func TestSenderErrHonorsContext(t *testing.T) {
	t.Parallel()
	sender := &codexfake.Sender{URL: "http://127.0.0.1:1/", Secret: testSecret}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := sender.SendErr(ctx, codexfake.Delivery{ID: "wh_ctx", Body: []byte("{}")}); !errors.Is(err, context.Canceled) {
		t.Fatalf("SendErr error = %v, want context.Canceled", err)
	}
}

func TestSenderErrReportsSigningError(t *testing.T) {
	t.Parallel()
	sender := &codexfake.Sender{URL: "http://sandrun.invalid/", Secret: "not a valid key"}
	if status, err := sender.SendErr(t.Context(), codexfake.Delivery{ID: "wh_sign", Body: []byte("{}")}); err == nil || status != 0 {
		t.Fatalf("SendErr = %d, %v, want a signing error", status, err)
	}
}
