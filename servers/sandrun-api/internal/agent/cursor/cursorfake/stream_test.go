// SPDX-License-Identifier: FSL-1.1-ALv2

package cursorfake

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestCloseRejectsLateStream(t *testing.T) {
	t.Parallel()

	f := &Fake{Key: "test-key", Pool: "test-pool", streams: make(map[int]chan string), closing: make(chan struct{})}
	entered := make(chan struct{})
	resume := make(chan struct{})
	f.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") != "late" {
			f.serve(w, r)
			return
		}
		close(entered)
		select {
		case <-resume:
			f.serve(w, r)
		case <-r.Context().Done():
		}
	}))
	listener := &closeSignalingListener{Listener: f.Server.Listener, closed: make(chan struct{})}
	f.Server.Listener = listener
	f.Server.Start()
	t.Cleanup(f.Server.Close)

	// Keep the client connected until after the shutdown assertions.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waitCtx, stopWaiting := context.WithTimeout(t.Context(), 3*time.Second)
	defer stopWaiting()
	active, err := openStream(waitCtx, f, "active")
	if err != nil {
		t.Fatal(err)
	}
	defer active.Body.Close()
	if active.StatusCode != http.StatusOK {
		t.Fatalf("active stream status = %d, want %d", active.StatusCode, http.StatusOK)
	}
	response := make(chan error, 1)
	go func() {
		resp, err := openStream(ctx, f, "late")
		if err == nil {
			defer resp.Body.Close()
			_, err = io.Copy(io.Discard, resp.Body)
			if err == nil && resp.StatusCode != http.StatusServiceUnavailable {
				err = fmt.Errorf("late stream status = %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
			}
		}
		response <- err
	}()
	waitForSignal(t, waitCtx, entered, "request to enter the handler")

	closed := make(chan struct{})
	go func() {
		f.close()
		close(closed)
	}()
	waitForSignal(t, waitCtx, listener.closed, "listener to close")
	close(resume)
	waitForSignal(t, waitCtx, closed, "fake cleanup to return with the client connected")
	if _, err := io.Copy(io.Discard, active.Body); err != nil {
		t.Fatalf("drain active stream: %v", err)
	}

	select {
	case err := <-response:
		if err != nil {
			t.Fatal(err)
		}
	case <-waitCtx.Done():
		t.Fatal("timed out waiting for the late stream response")
	}
}

func TestDropStreamsAllowsReconnect(t *testing.T) {
	t.Parallel()

	f := New(t, "test-key", "test-pool")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	// Exercise the same fake twice and verify that each stream opens and ends.
	for attempt := 1; attempt <= 2; attempt++ {
		resp, err := openStream(ctx, f, "cursor")
		if err != nil {
			t.Fatalf("open stream %d: %v", attempt, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("stream %d status = %d, want %d", attempt, resp.StatusCode, http.StatusOK)
		}
		f.DropStreams()
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			t.Fatalf("drain stream %d: %v", attempt, err)
		}
	}
}

func openStream(ctx context.Context, f *Fake, cursor string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		f.Server.URL+"/v0/private-workers/pending-requests/stream?pool="+f.Pool+"&cursor="+cursor, nil)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(f.Key, "")
	return f.Server.Client().Do(req)
}

func waitForSignal(t *testing.T, ctx context.Context, signal <-chan struct{}, event string) {
	t.Helper()
	select {
	case <-signal:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s", event)
	}
}

type closeSignalingListener struct {
	net.Listener
	closed chan struct{}
	once   sync.Once
}

func (l *closeSignalingListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() { close(l.closed) })
	return err
}
