// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/guard"
	"github.com/delinoio/mono/oss-servers/gateway/ledger"
	"github.com/delinoio/mono/oss-servers/gateway/native"
)

const guardedChat = `{"model":"coding","messages":[{"role":"user","content":"private-test-input"}]}`

func TestAdmissionGuardWorkLimitsConcurrency(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var pool admissionGuardWork
		ctx := t.Context()
		if err := pool.run(ctx, nil, func() {}); err != nil {
			t.Fatal(err)
		}
		release := make(chan struct{})
		finished := make(chan error, cap(pool.running))
		defer func() {
			close(release)
			for range cap(pool.running) {
				if err := <-finished; err != nil {
					t.Error(err)
				}
			}
		}()
		for range cap(pool.running) {
			go func() {
				finished <- pool.run(ctx, nil, func() { <-release })
			}()
		}
		synctest.Wait()

		waiting, cancel := context.WithCancel(ctx)
		defer cancel()
		results := make(chan error, cap(pool.running))
		for range cap(pool.running) {
			go func() {
				results <- pool.run(waiting, nil, func() { t.Error("waiting request started an inspection") })
			}()
		}
		synctest.Wait()
		if got, want := len(pool.admitted), cap(pool.admitted); got != want {
			t.Fatalf("requests admitted to the pool = %d, want %d", got, want)
		}
		if err := pool.run(ctx, nil, func() { t.Error("overload started an inspection") }); !errors.Is(err, ledger.ErrCapacity) {
			t.Fatalf("overload returned %v, want capacity error", err)
		}
		cancel()
		for range cap(pool.running) {
			if err := <-results; !errors.Is(err, context.Canceled) {
				t.Errorf("waiting request returned %v, want cancellation", err)
			}
		}
		if got, want := len(pool.admitted), cap(pool.running); got != want {
			t.Errorf("requests admitted after cancellation = %d, want %d", got, want)
		}
	})
}

func TestAdmissionGuardStopsAtDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := gateway{inspectRequest: func(ctx context.Context, _ native.Request, _ *guard.PreparedRequest) ([]byte, []guard.Event, error) {
			<-ctx.Done()
			return nil, nil, ctx.Err()
		}}
		op := call{deadline: time.Now().Add(time.Second)}
		if err := g.inspectAdmission(t.Context(), &op, nil); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("inspection returned %v, want deadline exceeded", err)
		}
		if len(g.guardWork.running) != 0 || len(g.guardWork.admitted) != 0 {
			t.Error("inspection kept its slot after cancellation")
		}
	})
}

func TestAdmissionGuardDiscardsCancelledInspection(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g := gateway{inspectRequest: func(context.Context, native.Request, *guard.PreparedRequest) ([]byte, []guard.Event, error) {
		cancel()
		return nil, nil, context.Canceled
	}}
	op := call{original: native.Request{Body: []byte(guardedChat)}, deadline: time.Now().Add(time.Minute)}
	policies := []guard.Policy{{DenyNames: []string{"fixture"}}}
	if err := g.inspectAdmission(ctx, &op, policies); !errors.Is(err, context.Canceled) {
		t.Fatalf("inspection returned %v, want cancellation", err)
	}
	if op.inspection != nil || len(g.guardWork.running) != 0 || len(g.guardWork.admitted) != 0 {
		t.Fatal("cancelled inspection kept a result or slot")
	}
}

func TestAdmissionGuardPreparationDoesNotHoldInspectionSlot(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var pool admissionGuardWork
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		entered := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- pool.run(ctx, func() error {
				close(entered)
				<-ctx.Done()
				return ctx.Err()
			}, func() { t.Error("cancelled preparation ran an inspection") })
		}()
		<-entered
		if len(pool.admitted) != 1 || len(pool.running) != 0 {
			t.Error("preparation did not wait outside the inspection slots")
		}
		if err := pool.run(t.Context(), nil, func() {}); err != nil {
			t.Fatal(err)
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled preparation returned %v", err)
		}
		if len(pool.admitted) != 0 || len(pool.running) != 0 {
			t.Error("cancelled preparation kept a place in the pool")
		}
	})
}

type cancelDuringInspection struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (ctx *cancelDuringInspection) Err() error {
	ctx.remaining--
	if ctx.remaining == 0 {
		ctx.cancel()
	}
	return ctx.Context.Err()
}

func TestAdmissionGuardReleasesSlotAfterNestedJSONCancellation(t *testing.T) {
	t.Parallel()
	arguments := ` { "message" : "` + strings.Repeat("a", 128<<10) + `\u0062" } `
	body, err := json.Marshal(map[string]string{"arguments": arguments})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g := gateway{inspectRequest: func(ctx context.Context, q native.Request, prepared *guard.PreparedRequest) ([]byte, []guard.Event, error) {
		return prepared.Inspect(&cancelDuringInspection{Context: ctx, cancel: cancel, remaining: 100}, q.Body, q.AudioOutput)
	}}
	policies := []guard.Policy{{Rules: []guard.Rule{{ID: "block", Pattern: `^private$`, Action: guard.Block}}}}
	op := call{original: native.Request{Body: body}, deadline: time.Now().Add(time.Minute)}
	if err := g.inspectAdmission(ctx, &op, policies); !errors.Is(err, context.Canceled) {
		t.Fatalf("nested inspection returned %v, want cancellation", err)
	}
	if len(g.guardWork.running) != 0 || len(g.guardWork.admitted) != 0 {
		t.Fatal("nested inspection kept its slot after cancellation")
	}
	g.inspectRequest = nil
	next := call{original: native.Request{Body: []byte(guardedChat)}, deadline: time.Now().Add(time.Minute)}
	if err := g.inspectAdmission(t.Context(), &next, policies); err != nil || next.inspection == nil || next.inspection.err != nil {
		t.Fatalf("next inspection could not use the released slot: %v", err)
	}
}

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
	p.g.inspectRequest = func(ctx context.Context, q native.Request, prepared *guard.PreparedRequest) ([]byte, []guard.Event, error) {
		body, events, err := prepared.Inspect(ctx, q.Body, q.AudioOutput)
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
	p.g.inspectRequest = func(ctx context.Context, q native.Request, prepared *guard.PreparedRequest) ([]byte, []guard.Event, error) {
		inspections++
		return prepared.Inspect(ctx, q.Body, q.AudioOutput)
	}
	w, attempts := p.send(t, "/v1/chat/completions", guardedChat)
	if w.Code != http.StatusOK || !slices.Equal(attempts, []string{"first", "second"}) || inspections != 1 {
		t.Fatalf("status %d, provider attempts %v, inspections %d", w.Code, attempts, inspections)
	}
	if len(p.bodies) != len(attempts) {
		t.Fatalf("recorded %d bodies for %d attempts", len(p.bodies), len(attempts))
	}
	for i, raw := range p.bodies {
		var body struct {
			Messages []struct{ Content string }
		}
		if err := json.Unmarshal(raw, &body); err != nil || len(body.Messages) != 1 || body.Messages[0].Content != "[REDACTED]" {
			t.Errorf("provider attempt %s did not receive the masked message: %s", attempts[i], raw)
		}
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
