// SPDX-License-Identifier: FSL-1.1-ALv2

package codexfake_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/delinoio/mono/servers/sandrun-api/internal/agent/codex/codexfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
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
	// StandardWebhookKey uses a secret without the whsec_ prefix as raw key
	// bytes, so only a whsec_ secret with a bad base64 value fails signing.
	const badSecret = "whsec_not base64"
	_, keyErr := webhook.StandardWebhookKey(badSecret)
	if keyErr == nil {
		t.Fatalf("StandardWebhookKey(%q) accepted the secret", badSecret)
	}
	sender := &codexfake.Sender{
		URL: "http://sandrun.invalid/", Secret: badSecret,
		Client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			t.Error("SendErr sent a request that it could not sign")
			return nil, errors.New("unexpected request")
		})},
	}
	status, err := sender.SendErr(t.Context(), codexfake.Delivery{ID: "wh_sign", Body: []byte("{}")})
	// StandardWebhookKey returns a new error value per call, so compare the
	// text of the wrapped error.
	if wrapped := errors.Unwrap(err); wrapped == nil || wrapped.Error() != keyErr.Error() || status != 0 {
		t.Fatalf("SendErr = %d, %v, want 0 and an error that wraps %v", status, err, keyErr)
	}
}

// decodedEvent mirrors the event body fields the tests check.
type decodedEvent struct {
	ID        string `json:"id"`
	Object    string `json:"object"`
	CreatedAt int64  `json:"created_at"`
	Type      string `json:"type"`
	Data      struct {
		ID             string `json:"id"`
		RequiredAction *struct {
			Type string `json:"type"`
		} `json:"required_action"`
	} `json:"data"`
}

func TestEventBodiesAreValidJSON(t *testing.T) {
	t.Parallel()
	ids := []string{"sess_1", "a\"b", `a\b`, "a\vb\x00c\nd", "evt \u2028 é"}
	for _, id := range ids {
		var ar decodedEvent
		if err := json.Unmarshal(codexfake.ActionRequired(id), &ar); err != nil {
			t.Fatalf("ActionRequired(%q) is not valid JSON: %v", id, err)
		}
		if ar.ID != "evt_"+id || ar.Data.ID != id || ar.Object != "event" ||
			ar.CreatedAt != 1750287018 || ar.Type != "agent.session.action_required" ||
			ar.Data.RequiredAction == nil || ar.Data.RequiredAction.Type != "environment_connection" {
			t.Fatalf("ActionRequired(%q) decoded to %+v", id, ar)
		}

		var ev decodedEvent
		if err := json.Unmarshal(codexfake.Event(id, id), &ev); err != nil {
			t.Fatalf("Event(%q) is not valid JSON: %v", id, err)
		}
		if ev.ID != "evt_x" || ev.Type != id || ev.Data.ID != id || ev.Object != "event" ||
			ev.CreatedAt != 1750287018 || ev.Data.RequiredAction != nil {
			t.Fatalf("Event(%q) decoded to %+v", id, ev)
		}
	}
}
