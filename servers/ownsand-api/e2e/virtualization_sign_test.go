// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestSignOnceSignsOnceForConcurrentCalls(t *testing.T) {
	t.Parallel()
	const callers = 16
	var s signOnce
	var calls atomic.Int32
	signer := func(binary, entitlements string) ([]byte, error) {
		calls.Add(1)
		if binary != "agent" || entitlements != "ent.plist" {
			t.Errorf("signer args = %q, %q", binary, entitlements)
		}
		return []byte("signed"), nil
	}
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() {
			if out, err := s.sign(signer, "agent", "ent.plist"); err != nil || string(out) != "signed" {
				t.Errorf("sign = %q, %v", out, err)
			}
		})
	}
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("signer calls = %d, want 1", got)
	}
}

func TestSignOnceReportsFailureToEveryCaller(t *testing.T) {
	t.Parallel()
	var s signOnce
	var calls int
	boom := errors.New("exit status 1")
	signer := func(string, string) ([]byte, error) {
		calls++
		return []byte("codesign: no entitlements"), boom
	}
	for i := range 3 {
		out, err := s.sign(signer, "agent", "ent.plist")
		if !errors.Is(err, boom) || !strings.Contains(string(out), "no entitlements") {
			t.Fatalf("call %d: sign = %q, %v; want the recorded failure and output", i, out, err)
		}
	}
	if calls != 1 {
		t.Fatalf("signer calls = %d, want 1", calls)
	}
}
