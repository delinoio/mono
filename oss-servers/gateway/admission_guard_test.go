// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/guard"
	"github.com/delinoio/mono/oss-servers/gateway/native"
)

const guardedChat = `{"model":"coding","messages":[{"role":"user","content":"private-test-input"}]}`

func TestAdmissionGuardRechecksPolicyOutsideWriteLock(t *testing.T) {
	t.Parallel()
	p := newAccountPool(t, "first")
	p.configure(t, "policy.set", policy{Guard: guard.Policy{Rules: []guard.Rule{
		{ID: "mask", Pattern: "private-test-input", Action: guard.Mask},
	}}})

	entered, release := make(chan struct{}), make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	defer resume()
	inspections := 0
	p.g.inspectRequest = func(q native.Request, policies []guard.Policy) ([]byte, []guard.Event, error) {
		body, events, err := guardRequest(q, policies)
		inspections++
		if inspections == 1 {
			close(entered)
			<-release
		}
		return body, events, err
	}

	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(guardedChat))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+p.token)
	r.Header.Set("Idempotency-Key", "guard-recheck")
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.g.handler(http.NotFoundHandler()).ServeHTTP(w, r)
	}()
	t.Cleanup(func() { <-done })
	select {
	case <-entered:
	case <-done:
		t.Fatalf("request ended before inspection with status %d", w.Code)
	case <-time.After(5 * time.Second):
		t.Fatal("request did not reach inspection")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := p.g.db.Update(ctx, func(s *state) error {
		if len(s.Requests) != 0 || len(s.Ledger.Active) != 0 || len(s.Privacy.Claims) != 0 {
			t.Error("inspection left an admission trace, reservation or idempotency claim")
		}
		_, err := p.g.configure(s, p.person.Actor, p.person.Workspace, "policy.set", []byte(`{"Guard":{"Rules":[{"ID":"block","Pattern":"private-test-input","Action":"block"}]}}`), time.Now())
		return err
	}); err != nil {
		t.Fatalf("state update during paused inspection: %v", err)
	}
	resume()
	<-done
	if w.Code != http.StatusForbidden || len(p.attempts) != 0 || inspections != 2 {
		t.Fatalf("status %d, provider attempts %v, inspections %d", w.Code, p.attempts, inspections)
	}
	if err := p.g.db.View(t.Context(), func(s *state) error {
		tr := s.Requests[w.Header().Get("X-Request-ID")]
		want := []guard.Event{{Rule: "block", Outcome: "blocked"}}
		if tr == nil || tr.Status != "denied" || !slices.Equal(tr.Events, want) || len(s.Ledger.Active) != 0 || len(s.Privacy.Claims) != 0 {
			t.Errorf("expected only the new rule's denial and no reservation: %+v", tr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAdmissionGuardReusesMaskOnFallback(t *testing.T) {
	t.Parallel()
	p := newAccountPool(t, "first", "second")
	p.answer("first", answer{status: http.StatusInternalServerError})
	p.configure(t, "policy.set", policy{Guard: guard.Policy{Rules: []guard.Rule{
		{ID: "mask", Pattern: "private-test-input", Action: guard.Mask},
	}}})
	inspections := 0
	p.g.inspectRequest = func(q native.Request, policies []guard.Policy) ([]byte, []guard.Event, error) {
		inspections++
		return guardRequest(q, policies)
	}
	w, attempts := p.send(t, "/v1/chat/completions", guardedChat)
	if w.Code != http.StatusOK || !slices.Equal(attempts, []string{"first", "second"}) || inspections != 1 {
		t.Fatalf("status %d, provider attempts %v, inspections %d", w.Code, attempts, inspections)
	}
	if err := p.g.db.View(t.Context(), func(s *state) error {
		tr := s.Requests[w.Header().Get("X-Request-ID")]
		if tr == nil || !slices.Equal(tr.Events, []guard.Event{{Rule: "mask", Outcome: "masked"}}) {
			t.Errorf("expected one mask event: %+v", tr)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
