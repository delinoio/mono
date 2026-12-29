// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

func TestRequestPreparationCancellationLeavesOneCompiler(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		slot := make(chan struct{}, 1)
		entered := make(chan struct{})
		release := make(chan struct{})
		resume := sync.OnceFunc(func() { close(release) })
		defer resume()
		observed := make(chan string, 1)
		policies := []Policy{{Rules: []Rule{{ID: "fixture", Pattern: "first", Action: Mask}}}}
		finished := make(chan error, 1)
		go func() {
			_, err := prepareRequest(ctx, policies, slot, func(ctx context.Context, snapshot []Policy, _ bool) (*inspector, error) {
				close(entered)
				<-release
				observed <- snapshot[0].Rules[0].Pattern
				return nil, ctx.Err()
			})
			finished <- err
		}()
		<-entered
		cancel()
		if err := <-finished; !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled preparation returned %v", err)
		}
		policies[0].Rules[0].Pattern = "second"
		if len(slot) != cap(slot) {
			t.Fatal("compiler released its slot while the running step was active")
		}
		waiting, stop := context.WithCancel(t.Context())
		defer stop()
		go func() {
			_, err := prepareRequest(waiting, policies, slot, func(context.Context, []Policy, bool) (*inspector, error) {
				t.Error("started a second compiler")
				return nil, ErrInvalid
			})
			finished <- err
		}()
		synctest.Wait()
		stop()
		if err := <-finished; !errors.Is(err, context.Canceled) {
			t.Errorf("waiting preparation returned %v", err)
		}
		resume()
		if got := <-observed; got != "first" {
			t.Errorf("compiler snapshot changed to %q", got)
		}
		synctest.Wait()
		if len(slot) != 0 {
			t.Error("compiler kept its slot after the running step stopped")
		}
	})
}

func TestPreparedRequestKeepsSnapshotAndChecksAudioBeforeBody(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	policy := Policy{Rules: []Rule{{ID: "mask", Pattern: "first", Action: Mask}}}
	prepared, err := PrepareRequest(ctx, policy)
	if err != nil {
		t.Fatal(err)
	}
	policy.Rules[0].Pattern = "second"
	out, events, err := prepared.Inspect(ctx, []byte(`{"content":"first and second"}`), false)
	if err != nil || string(out) != `{"content":"[REDACTED] and second"}` || !slices.Equal(events, []Event{{Rule: "mask", Outcome: "masked"}}) {
		t.Fatalf("prepared snapshot returned %q, events %v, error %v", out, events, err)
	}
	prepared, err = PrepareRequest(ctx, policy)
	if err != nil {
		t.Fatal(err)
	}
	out, events, err = prepared.Inspect(ctx, []byte(`{`), true)
	if !errors.Is(err, ErrBlocked) || out != nil || !slices.Equal(events, []Event{{Rule: "content.audio_output", Outcome: "blocked"}}) {
		t.Fatalf("audio inspection returned %q, events %v, error %v", out, events, err)
	}
}
