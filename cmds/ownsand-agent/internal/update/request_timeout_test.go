// SPDX-License-Identifier: FSL-1.1-ALv2

package update

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Stall modes for the test server.
const (
	stallNone    = iota
	stallHeaders // accept the request, never answer
	stallBody    // send headers and part of the body, then stop
)

// setRequestTimeouts shortens the request limits for one test. The variables
// are package state, so the tests that call it stay serial.
func setRequestTimeouts(t *testing.T, manifest, artifact time.Duration) {
	t.Helper()
	oldManifest, oldArtifact := manifestTimeout, artifactTimeout
	manifestTimeout, artifactTimeout = manifest, artifact
	t.Cleanup(func() { manifestTimeout, artifactTimeout = oldManifest, oldArtifact })
}

// stalledCallTimeout is the caller deadline of each stalled subtest. It
// replaces an unbounded context, so a bug that ignores the request limits
// fails the subtest instead of hanging it until the package timeout.
const stalledCallTimeout = 5 * time.Second

// newCallerContext returns the bounded caller context of one stalled subtest.
// The context is cancelled when the subtest ends.
func newCallerContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), stalledCallTimeout)
	t.Cleanup(cancel)
	return ctx
}

// requireCallerLive fails the subtest with a fixture-specific message when the
// caller deadline has expired. A deadline error from the caller context looks
// like a deadline error from the request limit, so call it before the result
// of the call under test is interpreted.
func requireCallerLive(t *testing.T, ctx context.Context) {
	t.Helper()
	if err := ctx.Err(); err != nil {
		t.Fatalf("stalled fixture: the %v caller context expired before the request limit applied (%v)", stalledCallTimeout, err)
	}
}

// newStalledRelease builds a release whose manifest points at the stalling
// server, because the signed manifest fixes the artifact URL.
func newStalledRelease(t *testing.T, stalled string, mode int, firstOnly int32) (*release, *httptest.Server, *atomic.Int32) {
	t.Helper()
	var r *release
	srv, gets := stallServer(t, &r, stalled, mode, firstOnly)
	r = newRelease(t, func(m *Manifest, _ *[]byte) { m.Releases[0].Artifacts[0].URL = srv.URL + "/agent" })
	return r, srv, gets
}

// stallServer serves the signed release. mode applies to the path in stalled
// and, for the artifact path, only to the first firstOnly requests (0 = all).
func stallServer(t *testing.T, rp **release, stalled string, mode int, firstOnly int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	release := make(chan struct{})
	gets := &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := gets.Add(1)
		r := *rp
		var body []byte
		switch req.URL.Path {
		case "/manifest.json":
			body = r.manifest
		case "/manifest.json.sig":
			body = []byte(base64.StdEncoding.EncodeToString(r.sig))
		case "/agent":
			body = r.artifact
		default:
			http.NotFound(w, req)
			return
		}
		if req.URL.Path == stalled && (firstOnly == 0 || n <= firstOnly) {
			switch mode {
			case stallHeaders:
				select {
				case <-release:
				case <-req.Context().Done():
				}
				return
			case stallBody:
				w.Header().Set("Content-Length", "1000000")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(body[:1])
				w.(http.Flusher).Flush()
				select {
				case <-release:
				case <-req.Context().Done():
				}
				return
			}
		}
		_, _ = w.Write(body)
	}))
	// Unblock stalled handlers first so that Close does not wait for them.
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	return srv, gets
}

func TestFetchTimesOutOnStalledRequest(t *testing.T) { //nolint:paralleltest // Not parallel: the timeouts are package variables.
	for _, tc := range []struct {
		name string
		mode int
	}{{"headers", stallHeaders}, {"body", stallBody}} {
		t.Run(tc.name, func(t *testing.T) {
			r, srv, _ := newStalledRelease(t, "/manifest.json", tc.mode, 0)
			u, _, _ := newUpdater(t, r, "1.0.0", &atomic.Bool{})
			u.opts.HTTP = srv.Client()
			ctx := newCallerContext(t)
			start := time.Now()
			_, err := u.fetch(ctx, srv.URL+"/manifest.json", maxManifestBytes, 100*time.Millisecond)
			requireCallerLive(t, ctx)
			if !errors.Is(err, context.DeadlineExceeded) || !transientArtifactError(err) {
				t.Fatalf("fetch error = %v, want a transient deadline error", err)
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Fatalf("fetch took %v", elapsed)
			}
		})
	}
}

func TestManifestAndSignatureRequestsAreBounded(t *testing.T) { //nolint:paralleltest // Not parallel: the timeouts are package variables.
	for _, path := range []string{"/manifest.json", "/manifest.json.sig"} {
		for _, tc := range []struct {
			name string
			mode int
		}{{"headers", stallHeaders}, {"body", stallBody}} {
			t.Run(path+" "+tc.name, func(t *testing.T) {
				setRequestTimeouts(t, 100*time.Millisecond, time.Minute)
				r, srv, gets := newStalledRelease(t, path, tc.mode, 0)
				u, _, _ := newUpdater(t, r, "1.0.0", &atomic.Bool{})
				u.opts.HTTP, u.opts.ManifestURL = srv.Client(), srv.URL+"/manifest.json"
				ctx := newCallerContext(t)
				start := time.Now()
				err := u.Handle(ctx, &ownsandv1.UpdateAgentCommand{TargetVersion: "1.1.0"})
				requireCallerLive(t, ctx)
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("update error = %v, want a deadline error", err)
				}
				if elapsed := time.Since(start); elapsed > 5*time.Second {
					t.Fatalf("update took %v", elapsed)
				}
				// Only artifact downloads retry; manifest requests do not.
				want := int32(1)
				if path == "/manifest.json.sig" {
					want = 2
				}
				if got := gets.Load(); got != want {
					t.Fatalf("requests = %d, want %d", got, want)
				}
			})
		}
	}
}

func TestArtifactTimeoutUsesTheSingleRetry(t *testing.T) { //nolint:paralleltest // Not parallel: the timeouts are package variables.
	for _, tc := range []struct {
		name      string
		mode      int
		firstOnly int32
		wantGets  int32 // Requests in all: manifest, signature and artifact attempts.
		wantErr   bool
	}{
		{"headers stall once", stallHeaders, 3, 4, false},
		{"body stall once", stallBody, 3, 4, false},
		{"headers stall always", stallHeaders, 0, 4, true},
		{"body stall always", stallBody, 0, 4, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setRequestTimeouts(t, time.Minute, 200*time.Millisecond)
			// The first two requests are the manifest and signature; the
			// third is the first artifact attempt.
			r, srv, gets := newStalledRelease(t, "/agent", tc.mode, tc.firstOnly)
			u, _, _ := newUpdater(t, r, "1.0.0", &atomic.Bool{})
			u.opts.HTTP, u.opts.ManifestURL = srv.Client(), srv.URL+"/manifest.json"
			ctx := newCallerContext(t)
			err := u.Handle(ctx, &ownsandv1.UpdateAgentCommand{TargetVersion: "1.1.0"})
			requireCallerLive(t, ctx)
			if tc.wantErr != (err != nil) || (tc.wantErr && !errors.Is(err, context.DeadlineExceeded)) {
				t.Fatalf("update error = %v, want error %t", err, tc.wantErr)
			}
			if got := gets.Load(); got != tc.wantGets {
				t.Fatalf("requests = %d, want %d", got, tc.wantGets)
			}
		})
	}
}

// Limits of the cancellation fixture. Each wait is bounded so that a fixture
// failure reports itself instead of hanging until the package timeout.
const (
	// bodyReadWait bounds the wait for the updater to enter the read of the
	// withheld artifact bytes.
	bodyReadWait = 5 * time.Second
	// cancelResultWait bounds the wait for the update to return after the
	// cancellation.
	cancelResultWait = 5 * time.Second
)

// artifactPath is the path of the artifact request of the stalled fixtures.
const artifactPath = "/agent"

// bodyReadSignal reports when the updater enters a read of an artifact
// response body after it received the first bytes. A server-side request count
// or flush does not prove this: the count is taken before the response headers
// are written, and the client may still be in HTTP.Do.
type bodyReadSignal struct {
	entered   chan struct{}
	once      sync.Once
	artifacts atomic.Int32 // Artifact requests that reached the client transport.
}

// bodyReadTransport wraps only the artifact response body of its base
// transport, so every other request, and the original body, behave as usual.
type bodyReadTransport struct {
	base   http.RoundTripper
	signal *bodyReadSignal
}

func (tr *bodyReadTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := tr.base.RoundTrip(req)
	if err != nil || req.URL.Path != artifactPath {
		return resp, err
	}
	tr.signal.artifacts.Add(1)
	resp.Body = &signalingBody{ReadCloser: resp.Body, signal: tr.signal}
	return resp, nil
}

// signalingBody delegates reads and close to the original body, so the request
// context still controls cancellation. It signals when a Read starts after an
// earlier Read returned data, which is the read for the withheld bytes.
type signalingBody struct {
	io.ReadCloser
	signal *bodyReadSignal
	got    bool
}

func (b *signalingBody) Read(p []byte) (int, error) {
	if b.got {
		b.signal.once.Do(func() { close(b.signal.entered) })
	}
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.got = true
	}
	return n, err
}

// cancelFixture is one running update against a stalled artifact.
type cancelFixture struct {
	cancel context.CancelFunc
	done   chan error
	exited chan struct{} // Closed when the update worker has returned.
	signal *bodyReadSignal
	gets   *atomic.Int32
}

// startCancelFixture starts an update whose artifact response stalls in mode.
// Cleanup cancels the command and waits, bounded, for the worker to return, so
// a failed subtest leaves neither the worker nor a stalled request behind. It
// runs before the server cleanups, which were registered earlier.
func startCancelFixture(t *testing.T, mode int) *cancelFixture {
	t.Helper()
	setRequestTimeouts(t, time.Minute, time.Minute)
	r, srv, gets := newStalledRelease(t, artifactPath, mode, 0)
	u, _, _ := newUpdater(t, r, "1.0.0", &atomic.Bool{})
	signal := &bodyReadSignal{entered: make(chan struct{})}
	client := *srv.Client()
	client.Transport = &bodyReadTransport{base: srv.Client().Transport, signal: signal}
	u.opts.HTTP, u.opts.ManifestURL = &client, srv.URL+"/manifest.json"
	ctx, cancel := context.WithCancel(t.Context())
	fx := &cancelFixture{cancel: cancel, done: make(chan error, 1), exited: make(chan struct{}), signal: signal, gets: gets}
	go func() {
		defer close(fx.exited)
		fx.done <- u.Handle(ctx, &ownsandv1.UpdateAgentCommand{TargetVersion: "1.1.0"})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-fx.exited:
		case <-time.After(cancelResultWait):
			t.Error("stalled fixture: the update worker did not return after cleanup cancelled it")
		}
	})
	return fx
}

// awaitBodyRead waits up to wait for the updater to enter the read of the
// withheld artifact bytes. It fails with a fixture-specific error when the
// update returns first or the wait expires.
func (fx *cancelFixture) awaitBodyRead(wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-fx.signal.entered:
		return nil
	case err := <-fx.done:
		return fmt.Errorf("stalled fixture: the update returned (%v) before it entered the read of the withheld artifact bytes", err)
	case <-timer.C:
		return fmt.Errorf("stalled fixture: the update did not enter the read of the withheld artifact bytes within %v (%d requests so far, %d artifact responses received)",
			wait, fx.gets.Load(), fx.signal.artifacts.Load())
	}
}

func TestArtifactCancellationInterruptsRequestWithoutRetry(t *testing.T) { //nolint:paralleltest // Not parallel: the timeouts are package variables.
	fx := startCancelFixture(t, stallBody)
	if err := fx.awaitBodyRead(bodyReadWait); err != nil {
		t.Fatal(err)
	}
	fx.cancel()
	select {
	case err := <-fx.done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("update error = %v, want cancellation", err)
		}
	case <-time.After(cancelResultWait):
		t.Fatal("cancellation did not interrupt the stalled download")
	}
	if got := fx.gets.Load(); got != 3 {
		t.Fatalf("requests = %d, want 3 (no retry after cancellation)", got)
	}
	if got := fx.signal.artifacts.Load(); got != 1 {
		t.Fatalf("artifact requests = %d, want 1 (no retry after cancellation)", got)
	}
}

// TestCancellationFixtureReportsMissingBodyRead is the negative control of the
// readiness wait: when the artifact headers are withheld, the server counts the
// third request but the updater never reads the body, so the wait must fail
// instead of the cancellation test passing through HTTP.Do.
func TestCancellationFixtureReportsMissingBodyRead(t *testing.T) { //nolint:paralleltest // Not parallel: the timeouts are package variables.
	fx := startCancelFixture(t, stallHeaders)
	deadline := time.Now().Add(bodyReadWait)
	for fx.gets.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := fx.gets.Load(); got != 3 {
		t.Fatalf("requests = %d, want 3 before the readiness wait", got)
	}
	err := fx.awaitBodyRead(200 * time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not enter the read of the withheld artifact bytes") {
		t.Fatalf("readiness wait error = %v, want a missing body read failure", err)
	}
	if got := fx.signal.artifacts.Load(); got != 0 {
		t.Fatalf("artifact responses = %d, want 0 while the headers are withheld", got)
	}
	fx.cancel()
	select {
	case err := <-fx.done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("update error = %v, want cancellation", err)
		}
	case <-time.After(cancelResultWait):
		t.Fatal("cancellation did not release the request with withheld headers")
	}
}
