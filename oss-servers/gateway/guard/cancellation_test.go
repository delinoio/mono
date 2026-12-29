// SPDX-License-Identifier: Apache-2.0

package guard

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestToolPolicySearchChecksCancellation(t *testing.T) {
	t.Parallel()
	list := slices.Repeat([]string{"web_search_preview_2025_01_01"}, 65536)
	for _, policy := range []Policy{{DenyNames: list}, {AllowTypes: list}} {
		ctx, cancel := context.WithCancel(t.Context())
		stop := &cancelAfterChecks{Context: ctx, cancel: cancel, remaining: 16}
		g := inspector{ctx: stop, policies: []Policy{policy}}
		err := g.builtinTool("computer", "computer_use", openAIToolIdentity)
		cancel()
		if !errors.Is(err, context.Canceled) || len(g.events) != 0 {
			t.Errorf("cancelled tool search returned events %v, error %v", g.events, err)
		}
	}
}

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
	g, err := compilePolicies(ctx, []Policy{{Rules: []Rule{{ID: "block", Pattern: "private", Action: Block}}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	g.ctx = ctx
	views := func(yield func(view, error) bool) {
		if yield(view{text: "public"}, nil) {
			cancel()
			yield(view{text: "private"}, nil)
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
	remaining int32
}

func (c *cancelAfterChecks) Err() error {
	if atomic.AddInt32(&c.remaining, -1) == 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestRequestContextStopsPreparingCancelledRules(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stop := &cancelAfterChecks{Context: ctx, cancel: cancel, remaining: 2}
	policy := Policy{Rules: []Rule{
		{ID: "first", Pattern: "fixture", Action: Mask},
		{ID: "next", Pattern: "[", Action: Block},
	}}
	body, events, err := RequestContext(stop, []byte(`{"content":"fixture"}`), policy)
	if !errors.Is(err, context.Canceled) || body != nil || len(events) != 0 {
		t.Fatalf("cancelled preparation returned body %q, events %v, error %v", body, events, err)
	}
}

func TestRedactCancelsDuringRegexp(t *testing.T) {
	t.Parallel()
	for _, action := range []Action{Block, Mask} {
		t.Run(string(action), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			g, err := compilePolicies(ctx, []Policy{{Rules: []Rule{{ID: "test", Pattern: `[ab]+z`, Action: action}}}}, true)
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
	d := boundedJSON[[]byte]{ctx: stop, body: body}
	if value, err := d.quoted(); !errors.Is(err, context.Canceled) || value != "" {
		t.Errorf("cancelled unquoting returned %d bytes, error %v", len(value), err)
	}
}

func TestNestedJSONInspectionChecksCancellation(t *testing.T) {
	t.Parallel()
	text := `{"message": "` + strings.Repeat(`text\/`, 32<<10) + `"}`
	for _, form := range []string{"encoded", "object"} {
		t.Run(form, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			g := inspector{ctx: &cancelAfterChecks{Context: ctx, cancel: cancel, remaining: 16}}
			var err error
			if form == "encoded" {
				_, err = g.filterJSON(text)
			} else {
				_, err = g.filterArguments(map[string]any{"message": text})
			}
			if !errors.Is(err, context.Canceled) || len(g.events) != 0 {
				t.Errorf("cancelled nested inspection returned events %v, error %v", g.events, err)
			}
		})
	}
}

func TestDocumentViewsStopAfterFirstViewCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	doc := ` { "message" : "` + strings.Repeat(`text\n`, 32<<10) + `" } `
	views := 0
	for value, err := range documentViews(ctx, doc) {
		if errors.Is(err, context.Canceled) && views == 1 {
			return
		}
		if err != nil || views != 0 || value.text != doc {
			t.Fatalf("unexpected view %d with %d bytes, error %v", views, len(value.text), err)
		}
		views++
		cancel()
	}
	t.Fatal("document views did not report cancellation")
}

func TestNestedJSONNormalizationChecksCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stop := &cancelAfterChecks{Context: ctx, cancel: cancel, remaining: 16}
	doc := `{"message":"` + strings.Repeat("a", 64<<10) + `\u0062"}`
	if value, err := literalJSON(stop, doc); !errors.Is(err, context.Canceled) || value != "" {
		t.Errorf("cancelled normalization returned %d bytes, error %v", len(value), err)
	}
}
