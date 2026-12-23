// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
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

// signResult is the result of one signOnce.sign call that runs in a goroutine.
type signResult struct {
	out []byte
	err error
}

// startSign calls s.sign in a goroutine and returns a channel with its result.
func startSign(s *signOnce, signer agentSigner) <-chan signResult {
	done := make(chan signResult, 1)
	go func() {
		out, err := s.sign(signer, "agent", "ent.plist")
		done <- signResult{out, err}
	}()
	return done
}

// waitSignResult fails the test when a signing call does not end within
// stalledBuildSlack.
func waitSignResult(t *testing.T, done <-chan signResult) signResult {
	t.Helper()
	select {
	case res := <-done:
		return res
	case <-time.After(stalledBuildSlack):
		t.Fatalf("the signing did not end within %s", stalledBuildSlack)
		return signResult{}
	}
}

// TestCodesignEndsStalledSigner holds the signing command itself and the
// output pipe of a descendant. Both must end at the deadline, keep the output,
// and give the two waiting callers the result of one signing attempt.
func TestCodesignEndsStalledSigner(t *testing.T) {
	t.Parallel()
	for _, mode := range []helperMode{helperBlock, helperSpawn} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			// The deadline fires only after the helper reports that its output
			// is in the pipes; see TestRunBuildCommandKillsStalledCommand.
			addr, ready := holdListener(t)
			bin, args := helperArgs()
			env := stalledBuildEnv(mode, envHelperOutputHoldAddr+"="+addr)
			ctx := newFiredDeadline()
			var calls atomic.Int32
			signer := func(string, string) ([]byte, error) {
				calls.Add(1)
				return runSignerContext(ctx, stalledBuildBudget, env, bin, args...)
			}
			var s signOnce
			first := startSign(&s, signer)
			select {
			case conn := <-ready:
				t.Cleanup(func() { conn.Close() })
			case res := <-first:
				t.Fatalf("the signer ended before it wrote its output: %v\n%s", res.err, res.out)
			case <-time.After(stalledBuildSlack):
				t.Fatalf("the signer did not report its output within %s", stalledBuildSlack)
			}
			second := startSign(&s, signer)
			close(ctx.fired)
			results := []signResult{waitSignResult(t, first), waitSignResult(t, second)}
			for i, res := range results {
				if !errors.Is(res.err, context.DeadlineExceeded) || !strings.Contains(res.err.Error(), "timed out after") {
					t.Errorf("caller %d: err = %v, want a timeout error that wraps context.DeadlineExceeded", i, res.err)
				}
				for _, want := range []string{"out-final", "err-final"} {
					if !strings.Contains(string(res.out), want) {
						t.Errorf("caller %d: missing %q in the output %q", i, want, res.out)
					}
				}
			}
			if results[0].err != results[1].err {
				t.Errorf("errors differ: %v and %v", results[0].err, results[1].err)
			}
			if got := calls.Load(); got != 1 {
				t.Errorf("signer calls = %d, want 1", got)
			}
		})
	}
}

// TestCodesignBoundsHeldOutputPipe lets the signing command exit with status 0
// while a descendant keeps the output pipe open. The deadline does not fire, so
// only the drain allowance ends the wait, and the signing fails.
func TestCodesignBoundsHeldOutputPipe(t *testing.T) {
	t.Parallel()
	addr, ready := holdListener(t)
	bin, args := helperArgs()
	env := stalledBuildEnv(helperLeak, envHelperOutputHoldAddr+"="+addr)
	// The drain allowance also covers the start of the descendant, which
	// writes the output, on a loaded machine.
	budget := buildBudget{timeout: time.Minute, waitDelay: 5 * time.Second}
	var s signOnce
	done := startSign(&s, func(string, string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), budget.timeout)
		defer cancel()
		return runSignerContext(ctx, budget, env, bin, args...)
	})
	res := waitSignResult(t, done)
	select {
	case conn := <-ready:
		t.Cleanup(func() { conn.Close() })
	case <-time.After(stalledBuildSlack):
		t.Fatalf("the descendant did not report its output within %s", stalledBuildSlack)
	}
	if !errors.Is(res.err, exec.ErrWaitDelay) {
		t.Errorf("err = %v, want exec.ErrWaitDelay", res.err)
	}
	for _, want := range []string{"out-final", "err-final"} {
		if !strings.Contains(string(res.out), want) {
			t.Errorf("missing %q in the output %q", want, res.out)
		}
	}
}

func TestCodesignKeepsResultOfFinishedSigner(t *testing.T) {
	t.Parallel()
	bin, args := helperArgs()
	for _, tc := range []struct {
		mode    helperMode
		success bool
	}{
		{mode: helperExit, success: true},
		{mode: helperFail},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), stalledBuildSlack)
		defer cancel()
		budget := buildBudget{timeout: stalledBuildSlack, waitDelay: time.Second}
		out, err := runSignerContext(ctx, budget, stalledBuildEnv(tc.mode), bin, args...)
		var exitErr *exec.ExitError
		if tc.success && err != nil || !tc.success && (!errors.As(err, &exitErr) || errors.Is(err, context.DeadlineExceeded)) {
			t.Errorf("%s: err = %v", tc.mode, err)
		}
		if !strings.Contains(string(out), "out-final") || !strings.Contains(string(out), "err-final") {
			t.Errorf("%s: output = %q, want the output of both streams", tc.mode, out)
		}
	}
}

func TestCodesignUsesBoundedBudget(t *testing.T) {
	t.Parallel()
	if codesignBudget.timeout != 2*time.Minute || codesignBudget.waitDelay != 10*time.Second {
		t.Fatalf("codesignBudget = %+v, want a two-minute timeout and a ten-second drain", codesignBudget)
	}
}
