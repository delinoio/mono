// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package sandruncmd

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/internal/credstore"
)

// holdCredentialRead replaces the credential file in dir with a named pipe, so
// a read of it stays pending. It returns a function that waits until a read is
// pending. The cleanup lets that read finish with the synthetic content.
func holdCredentialRead(t *testing.T, dir, content string) (waitPending func()) {
	t.Helper()
	path := filepath.Join(dir, credstore.FileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	var writer *os.File
	t.Cleanup(func() {
		if writer == nil {
			return
		}
		if _, err := writer.WriteString(content); err != nil {
			t.Error(err)
		}
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	})
	return func() {
		t.Helper()
		// A non-blocking open for writing succeeds only once a reader has
		// the pipe open.
		for stop := time.Now().Add(10 * time.Second); writer == nil; time.Sleep(time.Millisecond) {
			f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
			if err == nil {
				writer = f
			} else if !errors.Is(err, syscall.ENXIO) || time.Now().After(stop) {
				t.Fatalf("no pending read: %v", err)
			}
		}
	}
}

// A command ends with its context error while the read of the stored
// credentials is still pending, and it sends no request.
func TestRunEndsWhileTheCredentialReadIsPending(t *testing.T) {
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
			f := newFixture(t)
			content, err := os.ReadFile(filepath.Join(f.dir, credstore.FileName))
			if err != nil {
				t.Fatal(err)
			}
			waitPending := holdCredentialRead(t, f.dir, string(content))
			var requests atomic.Int32
			f.httpClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				requests.Add(1)
				return nil, errors.New("unexpected HTTP request")
			})}
			ctx, cancel := tc.context(t.Context())
			defer cancel()
			done := make(chan result, 1)
			go func() { done <- f.runContext(ctx, "", "org", "list") }()
			waitPending()
			if tc.cancel {
				cancel()
			}
			select {
			case r := <-done:
				if r.code == 0 || !strings.Contains(r.stderr, tc.want.Error()) {
					t.Fatalf("exit = %d, stderr = %q, want a failure with %v", r.code, r.stderr, tc.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the command still waits for the pending read")
			}
			if n := requests.Load(); n != 0 {
				t.Fatalf("sent %d requests, want none", n)
			}
		})
	}
}
