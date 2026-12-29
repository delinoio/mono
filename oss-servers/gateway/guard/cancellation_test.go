// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"context"
	"errors"
	"testing"
)

func TestRequestContextRejectsCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p := Policy{Rules: []Rule{{ID: "mask", Pattern: "private", Action: Mask}}}
	body, events, err := RequestContext(ctx, []byte(`{"content":"private"}`), p)
	if !errors.Is(err, context.Canceled) || body != nil || len(events) != 0 {
		t.Errorf("cancelled inspection returned body %q, events %v, error %v", body, events, err)
	}
}

func TestRedactStopsMatchingOnCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	g, err := compile([]Policy{{Rules: []Rule{{ID: "block", Pattern: "private", Action: Block}}}})
	if err != nil {
		t.Fatal(err)
	}
	g.ctx = ctx
	views := func(yield func(view) bool) {
		if yield(view{text: "public"}) {
			cancel()
			yield(view{text: "private"})
		}
	}
	if _, _, err := g.redact("public", false, views); !errors.Is(err, context.Canceled) || len(g.events) != 0 {
		t.Errorf("cancelled matching returned events %v, error %v", g.events, err)
	}
}
