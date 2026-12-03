// SPDX-License-Identifier: FSL-1.1-ALv2

package testenv

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

// waitClosed waits until the read loop of ch has ended.
func waitClosed(t *testing.T, ch agentStream) {
	t.Helper()
	select {
	case <-ch.closed:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for the channel to close")
	}
}

// After a reopen, CloseErr is nil until the replacement closes, and then it
// is the error of the replacement.
func TestFakeAgentReopenClearsCloseErr(t *testing.T) {
	t.Parallel()
	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})

	h.open(a)
	first := a.channel()
	first.cancel()
	waitClosed(t, first)
	if err := a.CloseErr(); !errors.Is(err, context.Canceled) {
		t.Fatalf("CloseErr after the first channel was canceled = %v, want context.Canceled", err)
	}

	h.open(a)
	second := a.channel()
	// The replacement is open and has not ended.
	select {
	case <-second.closed:
		t.Fatal("the replacement closed unexpectedly")
	default:
	}
	if err := a.CloseErr(); err != nil {
		t.Fatalf("CloseErr while the replacement is open = %v, want nil", err)
	}

	// Stream 2 is the replacement; the harness server ends it cleanly.
	h.endStream(2, second, nil)
	if err := a.CloseErr(); !errors.Is(err, io.EOF) {
		t.Fatalf("CloseErr after the replacement ended = %v, want io.EOF", err)
	}
}

// A read loop of a replaced channel that ends after the reopen does not set
// the error of the replacement.
func TestFakeAgentLateOldReaderKeepsCloseErrNil(t *testing.T) {
	t.Parallel()
	h := newReplaceHarness(t)
	a := (&Env{T: t}).NewFakeAgent(&Device{Epoch: "test-epoch"})

	h.open(a)
	first := a.channel()
	h.open(a)
	second := a.channel()

	// The first read loop is still blocked in Receive. End it now, after the
	// reopen.
	first.cancel()
	waitClosed(t, first)
	if err := a.CloseErr(); err != nil {
		t.Fatalf("CloseErr after the old read loop ended late = %v, want nil", err)
	}

	// Stream 2 is the replacement; the harness server ends it cleanly.
	h.endStream(2, second, nil)
	if err := a.CloseErr(); !errors.Is(err, io.EOF) {
		t.Fatalf("CloseErr after the replacement ended = %v, want io.EOF", err)
	}
}
