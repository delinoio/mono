// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestVirtualizationSigningKeepsProcessExecutableStable(t *testing.T) {
	t.Parallel()
	bins := t.TempDir()
	original := filepath.Join(bins, "ownsand-agent")
	if err := os.WriteFile(original, []byte("original"), 0o700); err != nil {
		t.Fatal(err)
	}
	var cache virtualizationAgentCache
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	signer := func(binary, _ string) ([]byte, error) {
		if calls.Add(1) != 1 {
			return nil, errors.New("unexpected second signing call")
		}
		if err := os.WriteFile(binary, []byte("partially signed"), 0o700); err != nil {
			return nil, err
		}
		close(started)
		<-release
		return nil, os.WriteFile(binary, []byte("signed"), 0o700)
	}
	type setupResult struct {
		agent agentRuntime
		err   error
	}
	results := make(chan setupResult, 2)
	setup := func() {
		agent, err := cache.runtime(signer, bins, "entitlements.plist", "kernel", "rootfs")
		results <- setupResult{agent, err}
	}
	var callers sync.WaitGroup
	callers.Go(setup)
	t.Cleanup(func() {
		unblock()
		callers.Wait()
	})
	select {
	case <-started:
	case r := <-results:
		t.Fatalf("Virtualization.framework setup returned before signing started: %+v", r)
	}
	callers.Go(setup)
	processBinary := agentRuntime{env: processRuntimeEnv(bins)}.executable(bins)
	if processBinary != original {
		t.Errorf("process executable = %q; want %q", processBinary, original)
	}
	if data, err := os.ReadFile(processBinary); err != nil || string(data) != "original" {
		t.Errorf("process executable during signing = %q, %v; want original bytes", data, err)
	}
	select {
	case r := <-results:
		t.Fatalf("Virtualization.framework setup returned during signing: %+v", r)
	default:
	}
	unblock()
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || calls.Load() != 1 {
		t.Fatalf("setup errors = %v, %v, signing calls = %d; want two successes and one signer", first.err, second.err, calls.Load())
	}
	binary := first.agent.executable(bins)
	if binary == original || second.agent.executable(bins) != binary {
		t.Fatalf("Virtualization.framework executables = %q, %q; want a shared copy of %q", binary, second.agent.executable(bins), original)
	}
	if data, err := os.ReadFile(binary); err != nil || string(data) != "signed" {
		t.Errorf("Virtualization.framework executable = %q, %v; want signed bytes", data, err)
	}
}

func TestVirtualizationSigningFailureDoesNotPublishAgent(t *testing.T) {
	t.Parallel()
	bins := t.TempDir()
	if err := os.WriteFile(filepath.Join(bins, "ownsand-agent"), []byte("original"), 0o700); err != nil {
		t.Fatal(err)
	}
	var cache virtualizationAgentCache
	signErr := errors.New("signing failed")
	var calls int
	signer := func(_, _ string) ([]byte, error) {
		calls++
		return []byte("signer output"), signErr
	}
	for range 2 {
		agent, err := cache.runtime(signer, bins, "entitlements.plist", "kernel", "rootfs")
		if agent.binary != "" || !errors.Is(err, signErr) || err.Error() != "codesign: signing failed\nsigner output" {
			t.Fatalf("setup = %+v, %v; want no executable and the signing error with output", agent, err)
		}
	}
	if calls != 1 {
		t.Errorf("signing calls = %d; want 1", calls)
	}
	entries, err := os.ReadDir(bins)
	if err != nil || len(entries) != 1 || entries[0].Name() != "ownsand-agent" {
		t.Errorf("build directory after signing failure = %v, %v; want only the original executable", entries, err)
	}
}
