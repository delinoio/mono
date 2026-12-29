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

// cancelAfterChecks cancels at a checkpoint during work, independent
// of the machine's speed and scheduling.
type cancelAfterChecks struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *cancelAfterChecks) Err() error {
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
			g.ctx = &cancelAfterChecks{Context: ctx, cancel: cancel, remaining: 16}
			out, err := g.filter(strings.Repeat("ab", 32<<10), false)
			if !errors.Is(err, context.Canceled) || out != "" || len(g.events) != 0 {
				t.Errorf("cancelled match released %d bytes and %d events, error %v", len(out), len(g.events), err)
			}
		})
	}
}

func TestDecodeCancelsDuringLargeJSONString(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	deadline := &cancelAfterChecks{Context: ctx, cancel: cancel, remaining: 16}
	body := []byte(`{"content":"` + strings.Repeat("a", 512<<10) + `"}`)
	value, err := decodeContext(deadline, body)
	if !errors.Is(err, context.Canceled) || value != nil {
		t.Errorf("cancelled decode returned %T, error %v", value, err)
	}
}

func TestDecodeCancelsWhileUnquotingLargeJSONString(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// There are five scanned pieces. Cancel while normalizing the second.
	stop := &cancelAfterChecks{Context: ctx, cancel: cancel, remaining: 7}
	body := []byte(`"` + strings.Repeat(`\n`, 2*jsonReadSize+1) + `"`)
	d := boundedJSON{ctx: stop, body: body}
	if value, err := d.quoted(); !errors.Is(err, context.Canceled) || value != "" {
		t.Errorf("cancelled unquoting returned %d bytes, error %v", len(value), err)
	}
}
