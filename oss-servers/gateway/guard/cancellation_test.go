// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"context"
	"errors"
	"strings"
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

// cancelDuringMatch cancels at a checkpoint after matching starts, independent
// of the machine's speed and scheduling.
type cancelDuringMatch struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *cancelDuringMatch) Err() error {
	c.remaining--
	if c.remaining == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestRedactCancelsDuringRegexp(t *testing.T) {
	t.Parallel()
	for _, action := range []Action{Block, Mask} {
		t.Run(string(action), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			g, err := compile([]Policy{{Rules: []Rule{{ID: "test", Pattern: `[ab]+z`, Action: action}}}})
			if err != nil {
				t.Fatal(err)
			}
			g.ctx = &cancelDuringMatch{Context: ctx, cancel: cancel, remaining: 16}
			out, err := g.filter(strings.Repeat("ab", 32<<10), false)
			if !errors.Is(err, context.Canceled) || out != "" || len(g.events) != 0 {
				t.Errorf("cancelled match released %d bytes and %d events, error %v", len(out), len(g.events), err)
			}
		})
	}
}
