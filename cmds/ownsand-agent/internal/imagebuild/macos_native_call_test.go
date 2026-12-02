// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAwaitNativeCallReturnsResult(t *testing.T) {
	t.Parallel()
	got, err := awaitNativeCall(t.Context(), func() (string, error) { return "ok", nil })
	if err != nil || got != "ok" {
		t.Fatalf("awaitNativeCall = %q, %v; want ok, nil", got, err)
	}
}

func TestAwaitNativeCallPropagatesOrdinaryError(t *testing.T) {
	t.Parallel()
	want := errors.New("restore failed")
	_, err := awaitNativeCall(t.Context(), func() (int, error) { return 0, want })
	if !errors.Is(err, want) {
		t.Fatalf("err = %v; want %v", err, want)
	}
}

func TestAwaitNativeCallReturnsPromptlyOnCancel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	release := make(chan struct{})
	started := make(chan struct{})
	finished := make(chan struct{})
	errc := make(chan error, 1)
	go func() {
		_, err := awaitNativeCall(ctx, func() (int, error) {
			defer close(finished)
			close(started)
			<-release
			return 1, nil
		})
		errc <- err
	}()
	<-started
	cancel()
	select {
	case err := <-errc:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v; want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("awaitNativeCall did not return after cancel while the native call was held")
	}
	select {
	case <-finished:
		t.Fatal("the native call was stopped; it must keep running")
	default:
	}
	// Release the call after the caller returned: it must finish without
	// blocking on its buffered result channel.
	close(release)
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("the native call did not finish after release")
	}
}

func TestAwaitNativeCallReturnsCauseOnDeadline(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	_, err := awaitNativeCall(ctx, func() (int, error) {
		<-release
		return 0, nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v; want context.DeadlineExceeded", err)
	}
}

func TestAwaitNativeCallPrefersContextErrorOverNativeError(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	_, err := awaitNativeCall(ctx, func() (int, error) {
		cancel()
		return 0, errors.New("native failure after cancel")
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v; want context.Canceled", err)
	}
}

func TestAwaitNativeCallDiscardsResultWhenCanceledBeforeReturn(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	got, err := awaitNativeCall(ctx, func() (string, error) {
		cancel()
		return "late", nil
	})
	if !errors.Is(err, context.Canceled) || got != "" {
		t.Fatalf("awaitNativeCall = %q, %v; want empty, context.Canceled", got, err)
	}
}
