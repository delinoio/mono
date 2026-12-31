// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package credstore

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

const syntheticCredentials = "synthetic"

// holdRead replaces the credential file of s with a named pipe, so a read of
// it stays pending. The returned function waits until a read is pending, and
// the cleanup lets that read finish with synthetic credentials.
func holdRead(t *testing.T, s Store) (waitPending func()) {
	t.Helper()
	if err := syscall.Mkfifo(s.Path(), 0o600); err != nil {
		t.Fatal(err)
	}
	var writer *os.File
	waitPending = func() {
		t.Helper()
		// A non-blocking open for writing succeeds only once a reader has
		// the pipe open.
		for stop := time.Now().Add(10 * time.Second); writer == nil; time.Sleep(time.Millisecond) {
			f, err := os.OpenFile(s.Path(), os.O_WRONLY|syscall.O_NONBLOCK, 0)
			if err == nil {
				writer = f
			} else if !errors.Is(err, syscall.ENXIO) || time.Now().After(stop) {
				t.Fatalf("no pending read: %v", err)
			}
		}
	}
	t.Cleanup(func() {
		if writer == nil {
			return
		}
		if _, err := writer.WriteString(syntheticCredentials); err != nil {
			t.Error(err)
		}
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	})
	return waitPending
}

func TestLoadEndsAPendingRead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		context func(context.Context) (context.Context, context.CancelFunc)
		cancel  bool
		want    error
	}{
		{"canceled", context.WithCancel, true, context.Canceled},
		{"deadline", func(parent context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(parent, 2*time.Second)
		}, false, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Store{Dir: t.TempDir()}
			waitPending := holdRead(t, s)
			ctx, cancel := tc.context(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				c, err := s.Load(ctx, time.Now().Add(WaitLimit))
				if c != nil {
					err = errors.New("returned credentials from a pending read")
				}
				done <- err
			}()
			waitPending()
			if tc.cancel {
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, tc.want) {
					t.Fatalf("got %v, want %v", err, tc.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("Load still waits for the pending read")
			}
		})
	}
}

func TestUpdateEndsAPendingRead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		context func(context.Context) (context.Context, context.CancelFunc)
		cancel  bool
		want    error
	}{
		{"canceled", context.WithCancel, true, context.Canceled},
		{"deadline", func(parent context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(parent, time.Second)
		}, false, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := Store{Dir: t.TempDir()}
			waitPending := holdRead(t, s)
			ctx, cancel := tc.context(t.Context())
			defer cancel()
			called := false
			done := make(chan error, 1)
			go func() {
				done <- s.Update(ctx, time.Time{}, func([]byte, bool) ([]byte, bool, error) {
					called = true
					return nil, false, nil
				})
			}()
			waitPending()
			if tc.cancel {
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, tc.want) {
					t.Fatalf("got %v, want %v", err, tc.want)
				}
				if called {
					t.Fatal("Update ran its callback for a pending read")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Update still waits for the pending read")
			}
			unlock, err := s.lockUntil(t.Context(), time.Now().Add(time.Second))
			if err != nil {
				t.Fatalf("store lock stayed held after Update returned: %v", err)
			}
			unlock()
		})
	}
}

func TestUpdateEndsAPendingReadAtStoreDeadline(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	waitPending := holdRead(t, s)
	called := false
	done := make(chan error, 1)
	go func() {
		done <- s.Update(t.Context(), time.Now().Add(time.Second), func([]byte, bool) ([]byte, bool, error) {
			called = true
			return nil, false, nil
		})
	}()
	waitPending()
	select {
	case err := <-done:
		if !errors.Is(err, ErrLockTimeout) {
			t.Fatalf("got %v, want ErrLockTimeout", err)
		}
		if called {
			t.Fatal("Update ran its callback for a pending read")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Update still waits for the pending read")
	}
	unlock, err := s.lockUntil(t.Context(), time.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("store lock stayed held after Update returned: %v", err)
	}
	unlock()
}

func TestUpdateEndsAPendingReadAtAbsoluteDeadline(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	waitPending := holdRead(t, s)
	called := false
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		ctx := deadlineOnlyContext{Context: context.Background(), deadline: start.Add(time.Second)}
		done <- s.Update(ctx, start.Add(time.Minute), func([]byte, bool) ([]byte, bool, error) {
			called = true
			return nil, false, nil
		})
	}()
	waitPending()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v, want DeadlineExceeded", err)
		}
		if called {
			t.Fatal("Update ran its callback for a pending read")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Update still waits for the pending read")
	}
	unlock, err := s.lockUntil(t.Context(), time.Now().Add(time.Second))
	if err != nil {
		t.Fatalf("store lock stayed held after Update returned: %v", err)
	}
	unlock()
}

func TestLoadWithinStopsAtTheWaitLimit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		// The abandoned read must finish inside the bubble.
		defer close(release)
		start := time.Now()
		c, err := (Store{Dir: "unused"}).loadWithin(t.Context(), func(string) ([]byte, error) {
			<-release
			return []byte(syntheticCredentials), nil
		})
		if c != nil || !errors.Is(err, errReadTimeout) {
			t.Fatalf("got %v, %v, want the read timeout", c, err)
		}
		if elapsed := time.Since(start); elapsed != WaitLimit {
			t.Fatalf("waited %v, want %v", elapsed, WaitLimit)
		}
	})
}

func TestLoadWithinKeepsAReadThatFinishesInTime(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c, err := (Store{Dir: "unused"}).loadWithin(t.Context(), func(string) ([]byte, error) {
			time.Sleep(WaitLimit - time.Nanosecond)
			return []byte(syntheticCredentials), nil
		})
		if err != nil || string(c) != syntheticCredentials {
			t.Fatalf("got %v, %v, want the credentials", c, err)
		}
	})
}

// A caller reads once more after its retry deadline, so that deadline must not
// end an ordinary read.
func TestLoadReadsAfterTheRetryDeadline(t *testing.T) {
	t.Parallel()
	s := Store{Dir: t.TempDir()}
	for _, deadline := range []time.Time{{}, time.Now().Add(-time.Second)} {
		if _, err := s.Load(t.Context(), deadline); !errors.Is(err, ErrNotFound) {
			t.Fatalf("deadline %v: got %v, want ErrNotFound", deadline, err)
		}
	}
	if err := s.Save([]byte(syntheticCredentials)); err != nil {
		t.Fatal(err)
	}
	for _, deadline := range []time.Time{{}, time.Now().Add(-time.Second)} {
		if c, err := s.Load(t.Context(), deadline); err != nil || string(c) != syntheticCredentials {
			t.Fatalf("deadline %v: got %v, %v", deadline, c, err)
		}
	}
}
