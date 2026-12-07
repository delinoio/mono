// SPDX-License-Identifier: FSL-1.1-ALv2

package update

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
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

func TestArtifactCancellationInterruptsRequestWithoutRetry(t *testing.T) { //nolint:paralleltest // Not parallel: the timeouts are package variables.
	setRequestTimeouts(t, time.Minute, time.Minute)
	r, srv, gets := newStalledRelease(t, "/agent", stallBody, 0)
	u, _, _ := newUpdater(t, r, "1.0.0", &atomic.Bool{})
	u.opts.HTTP, u.opts.ManifestURL = srv.Client(), srv.URL+"/manifest.json"
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- u.Handle(ctx, &ownsandv1.UpdateAgentCommand{TargetVersion: "1.1.0"}) }()
	deadline := time.Now().Add(5 * time.Second)
	for gets.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("update error = %v, want cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not interrupt the stalled download")
	}
	if got := gets.Load(); got != 3 {
		t.Fatalf("requests = %d, want 3 (no retry after cancellation)", got)
	}
}
