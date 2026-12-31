// SPDX-License-Identifier: Apache-2.0

package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSandbox(t *testing.T) {
	t.Parallel()
	// A new request gets neither the previous globals nor a host binding.
	for _, code := range []string{
		"async () => { globalThis.leftover = true; return tools[0].name }",
		"() => [typeof leftover, typeof call, typeof dispatch, typeof fetch, typeof process, typeof require, typeof std, typeof os]",
	} {
		got, err := evaluate(t.Context(), code, []byte(`[{"name":"ok"}]`), nil)
		if err != nil || (string(got) != `"ok"` && strings.Count(string(got), `"undefined"`) != 8) {
			t.Fatalf("%s: %s, %v", code, got, err)
		}
	}
	for _, code := range []string{"() => new Promise(() => {})", "() => new ArrayBuffer(64 << 20)", "() => eval('1')", "() => call('read')", "async () => 9007199254740992", "() => 'a'.repeat(1048576)", strings.Repeat("x", maxCode+1)} {
		if _, err := evaluate(t.Context(), code, []byte("[]"), nil); err == nil {
			t.Fatalf("accepted %.64s", code)
		}
	}
	for _, code := range []string{"() => { for (;;) {} }", "async () => { await 0; while (true) {} }"} {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		_, err := evaluate(ctx, code, []byte("[]"), nil)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	}
}

func TestChainedCalls(t *testing.T) {
	t.Parallel()
	const offsets = `{"offset":9223372036854775807}`
	count := 0
	invoke := func(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
		count++
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing operation deadline")
		}
		if name == "next" && string(args) != offsets {
			t.Errorf("rounded offset %s", args)
		}
		return json.RawMessage(offsets), nil
	}
	got, err := evaluate(t.Context(), `async () => call("next", await call("start"))`, nil, invoke)
	if err != nil || string(got) != offsets || count != 2 {
		t.Fatal(string(got), err, count)
	}
	count = 0
	_, err = evaluate(t.Context(), `() => {for(let i=0;i<33;i++)call("start")}`, nil, invoke)
	if err == nil || count != 32 {
		t.Fatal(err, count)
	}
}
