// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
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
	// The scenario runs in a synctest bubble so that "the forwarding worker
	// goroutine has exited" is observable: synctest.Test fails with a deadlock
	// panic when the bubble function returns while a goroutine of the bubble
	// is still blocked, for example a worker blocked publishing its result to
	// an abandoned unbuffered channel. The callback returning does not prove
	// the worker exited, because the worker publishes the result afterwards.
	defer func() {
		if r := recover(); r != nil {
			if !strings.Contains(fmt.Sprint(r), "deadlock") {
				panic(r)
			}
			t.Fatalf("a goroutine of awaitNativeCall stayed blocked after the native call returned and the caller was gone (the worker must publish to a buffered result channel and exit): %v", r)
		}
	}()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		release := make(chan struct{})
		// Release the held call also when an assertion fails, so that the
		// failure is not hidden behind a blocked goroutine.
		releaseCall := sync.OnceFunc(func() { close(release) })
		t.Cleanup(releaseCall)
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
		synctest.Wait()
		select {
		case <-started:
		default:
			t.Fatal("awaitNativeCall did not start the native call")
		}
		cancel()
		// Every goroutine of the bubble is blocked: the caller has returned
		// without the native call finishing. Fake time does not advance, so
		// the bound is the bubble's own quiescence, not a wall-clock timeout.
		synctest.Wait()
		select {
		case err := <-errc:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v; want context.Canceled", err)
			}
		default:
			t.Fatal("awaitNativeCall did not return after cancel while the native call was held")
		}
		select {
		case <-finished:
			t.Fatal("the native call was stopped; it must keep running")
		default:
		}
		// Release the call after the caller returned. Once the bubble is
		// quiescent again the callback has returned and its worker goroutine
		// has published the result and exited; a worker still blocked makes
		// synctest.Test fail when this function returns.
		releaseCall()
		synctest.Wait()
		select {
		case <-finished:
		default:
			t.Fatal("the native call did not finish after release")
		}
	})
}

func TestAwaitNativeCallReturnsCauseOnDeadline(t *testing.T) {
	t.Parallel()
	// bound only limits how long a broken awaitNativeCall can hang the test.
	const bound = 10 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	release := make(chan struct{})
	releaseCall := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseCall)
	started := make(chan struct{})
	errc := make(chan error, 1)
	go func() {
		_, err := awaitNativeCall(ctx, func() (int, error) {
			close(started)
			<-release
			return 0, nil
		})
		errc <- err
	}()
	select {
	case <-started:
	case <-time.After(bound):
		t.Fatal("awaitNativeCall did not start the native call")
	}
	select {
	case err := <-errc:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v; want context.DeadlineExceeded", err)
		}
	case <-time.After(bound):
		t.Fatal("awaitNativeCall did not return after the deadline while the native call was held")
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
