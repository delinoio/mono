// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/sandrun/sandruntest"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// manifestWriteMode selects how the proxy treats the final manifest write.
type manifestWriteMode int

const (
	// manifestWriteHold admits the write but delays it until release closes,
	// like a guest worker that outlives the caller.
	manifestWriteHold manifestWriteMode = iota
	// manifestWriteMismatch applies the write and answers with an
	// acknowledgement for another write.
	manifestWriteMismatch
)

// manifestWriteProxy relays all calls to the fake guest server. It treats the
// first final write of the manifest file in the way mode selects.
type manifestWriteProxy struct {
	upstream *url.URL
	manifest string
	mode     manifestWriteMode

	mu       sync.Mutex
	armed    bool
	admitted chan struct{} // closed when the proxy holds the manifest write
	release  chan struct{} // the test closes it to let the held write continue
	applied  chan struct{} // closed when the held write reached the fake guest
}

func newManifestWriteProxy(t *testing.T, srv *sandruntest.Server, manifest string, mode manifestWriteMode) (*manifestWriteProxy, string) {
	t.Helper()
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	p := &manifestWriteProxy{
		upstream: target, manifest: manifest, mode: mode, armed: true,
		admitted: make(chan struct{}), release: make(chan struct{}), applied: make(chan struct{}),
	}
	server := httptest.NewUnstartedServer(p)
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetUnencryptedHTTP2(true)
	server.Start()
	t.Cleanup(func() {
		// A held write must not keep the server from closing.
		p.releaseHeld()
		server.Close()
	})
	return p, server.URL
}

func (p *manifestWriteProxy) releaseHeld() {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.release:
	default:
		close(p.release)
	}
}

// claim reports whether r is the manifest write that the proxy treats once.
func (p *manifestWriteProxy) claim(r *http.Request, body []byte) bool {
	if r.URL.Path != writeProc {
		return false
	}
	var req sandrunv1.WriteDevSessionFileRequest
	if proto.Unmarshal(body, &req) != nil || req.GetPath() != p.manifest || !req.GetFinal() {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.armed {
		return false
	}
	p.armed = false
	return true
}

// forward sends the request to the fake guest without the caller's
// cancellation, as a server finishes an admitted request after the client left.
func (p *manifestWriteProxy) forward(r *http.Request, body []byte) (*http.Response, error) {
	target := *p.upstream
	target.Path = r.URL.Path
	out, err := http.NewRequestWithContext(context.WithoutCancel(r.Context()), r.Method, target.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	out.Header = r.Header.Clone()
	// Read the acknowledgement as plain protobuf bytes.
	out.Header.Del("Accept-Encoding")
	out.Header.Del("Connect-Accept-Encoding")
	return http.DefaultClient.Do(out)
}

func (p *manifestWriteProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	held := p.claim(r, body)
	if held && p.mode == manifestWriteHold {
		close(p.admitted)
		<-p.release
	}
	resp, err := p.forward(r, body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if held && p.mode == manifestWriteHold {
		close(p.applied)
	}
	if held && p.mode == manifestWriteMismatch {
		var ack sandrunv1.WriteDevSessionFileResponse
		if err := proto.Unmarshal(data, &ack); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		ack.WriteId = "018f0000-0000-7000-8000-0000000000ff"
		if data, err = proto.Marshal(&ack); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	}
	for k, v := range resp.Header {
		if k != "Content-Length" {
			w.Header()[k] = v
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(data)
}

// requireRetainedSyncLock checks that a later sync cannot take the lock
// and that it issues no guest file write.
func requireRetainedSyncLock(t *testing.T, c *Client, srv *sandruntest.Server, params SyncParams) {
	t.Helper()
	writes := srv.Calls(writeProc)
	res, err := c.Sync(t.Context(), params)
	if res != nil || !errors.Is(err, ErrSyncLocked) || connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("later sync = %+v, %v, want ErrSyncLocked", res, err)
	}
	if got := srv.Calls(writeProc) - writes; got != 0 {
		t.Fatalf("sync that found the lock issued %d write calls", got)
	}
}

type manifestWriteFixture struct {
	direct   *Client
	srv      *sandruntest.Server
	ds       *sandrunv1.DevSession
	params   SyncParams
	previous []byte
}

// newManifestWriteFixture syncs a.txt, then changes it locally so the next sync
// has an apply and a final manifest write.
func newManifestWriteFixture(t *testing.T) *manifestWriteFixture {
	t.Helper()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	params := SyncParams{
		OrganizationID: org, DevSessionID: ds.GetDevSessionId(),
		LocalDir: newRepo(t, map[string]string{"a.txt": "previous"}, nil, ""),
	}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	previous, err := os.ReadFile(ds.GetWorkspacePath() + manifestSuffix)
	if err != nil {
		t.Fatal(err)
	}
	f := &manifestWriteFixture{direct: c, srv: srv, ds: ds, params: params, previous: previous}
	f.setLocal(t, "first")
	return f
}

func (f *manifestWriteFixture) setLocal(t *testing.T, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.params.LocalDir, "a.txt"), []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

// through returns a client that reaches the fake guest through baseURL.
func (f *manifestWriteFixture) through(t *testing.T, baseURL string) *Client {
	t.Helper()
	c, err := New(Options{BaseURL: baseURL, APIKey: f.srv.AccessToken})
	if err != nil {
		t.Fatal(err)
	}
	c.timing = f.direct.timing
	return c
}

func (f *manifestWriteFixture) requireManifest(t *testing.T, want []byte) {
	t.Helper()
	got, err := os.ReadFile(f.ds.GetWorkspacePath() + manifestSuffix)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("guest manifest = %q, %v, want %q", got, err, want)
	}
}

func (f *manifestWriteFixture) requireLock(t *testing.T, held bool) {
	t.Helper()
	_, err := os.Stat(f.ds.GetWorkspacePath() + lockSuffix)
	if held && err != nil || !held && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock stat = %v, want held = %t", err, held)
	}
}

func (f *manifestWriteFixture) requirePending(t *testing.T, held bool) {
	t.Helper()
	_, err := os.Stat(f.ds.GetWorkspacePath() + pendingUpdatesSuffix)
	if held && err != nil || !held && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending update list stat = %v, want held = %t", err, held)
	}
}

// requireForcedRecovery syncs with force and checks that the forced sync
// publishes a manifest that covers the later file, and that an ordinary sync
// after it has nothing left to change. The manifest is read before that
// follow-up sync, which could otherwise repair a stale manifest unseen.
func (f *manifestWriteFixture) requireForcedRecovery(t *testing.T) {
	t.Helper()
	f.setLocal(t, "second")
	forced := f.params
	forced.Force = true
	res, err := f.direct.Sync(t.Context(), forced)
	if err != nil || res.Uploaded != 1 {
		t.Fatalf("forced sync = %+v, %v, want one upload", res, err)
	}
	if got := readGuest(t, f.ds, "a.txt"); got != "second" {
		t.Fatalf("guest file after forced sync = %q, want second", got)
	}
	f.requireLock(t, false)
	f.requirePending(t, false)
	sum := sha256.Sum256([]byte("second"))
	want := manifestEntry{Size: int64(len("second")), SHA256: hex.EncodeToString(sum[:]), Mode: modeFile}
	if got := guestManifest(t, f.ds).Files["a.txt"]; got != want {
		t.Fatalf("manifest entry after forced sync = %+v, want %+v", got, want)
	}
	res, err = f.direct.Sync(t.Context(), f.params)
	if err != nil || res.Uploaded != 0 || res.Deleted != 0 || res.BytesSent != 0 || res.Skipped != 1 {
		t.Fatalf("sync after recovery = %+v, %v, want one skipped file and no changes", res, err)
	}
}

func TestSyncKeepsLockAfterUnconfirmedManifestWrite(t *testing.T) {
	t.Run("caller canceled after admission", func(t *testing.T) {
		f := newManifestWriteFixture(t)
		proxy, baseURL := newManifestWriteProxy(t, f.srv, f.ds.GetWorkspacePath()+manifestSuffix, manifestWriteHold)
		c := f.through(t, baseURL)

		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		errc := make(chan error, 1)
		go func() {
			res, err := c.Sync(ctx, f.params)
			if res != nil && err == nil {
				err = errors.New("sync returned a result")
			}
			errc <- err
		}()
		select {
		case <-proxy.admitted:
		case err := <-errc:
			t.Fatalf("sync ended before the manifest write: %v", err)
		case <-ctx.Done():
			t.Fatalf("waiting for the manifest write: %v", ctx.Err())
		}
		cancel()
		select {
		case err := <-errc:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled sync = %v, want the original cancellation", err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("canceled sync did not return")
		}

		// The write is admitted but not applied. Recovery data stays.
		f.requireLock(t, true)
		f.requirePending(t, true)
		f.requireManifest(t, f.previous)
		requireRetainedSyncLock(t, f.direct, f.srv, f.params)
		f.requireManifest(t, f.previous)

		// The late write finishes. No later sync could publish a manifest
		// meanwhile, so the late write replaces nothing newer.
		proxy.releaseHeld()
		select {
		case <-proxy.applied:
		case <-time.After(20 * time.Second):
			t.Fatal("late manifest write did not reach the guest")
		}
		if got, err := os.ReadFile(f.ds.GetWorkspacePath() + manifestSuffix); err != nil || bytes.Equal(got, f.previous) {
			t.Fatalf("late write did not replace the manifest: %q, %v", got, err)
		}
		f.requireLock(t, true)
		requireRetainedSyncLock(t, f.direct, f.srv, f.params)
		f.requireForcedRecovery(t)
	})

	t.Run("acknowledgement mismatch", func(t *testing.T) {
		f := newManifestWriteFixture(t)
		_, baseURL := newManifestWriteProxy(t, f.srv, f.ds.GetWorkspacePath()+manifestSuffix, manifestWriteMismatch)
		c := f.through(t, baseURL)

		res, err := c.Sync(t.Context(), f.params)
		if res != nil || connect.CodeOf(err) != connect.CodeDataLoss {
			t.Fatalf("sync = %+v, %v, want data_loss", res, err)
		}
		f.requireLock(t, true)
		f.requirePending(t, true)
		requireRetainedSyncLock(t, f.direct, f.srv, f.params)
		f.requireForcedRecovery(t)
	})

	t.Run("definitive rejection releases the lock", func(t *testing.T) {
		f := newManifestWriteFixture(t)
		ws := f.ds.GetWorkspacePath()
		f.srv.BeforeExec = func(req *sandrunv1.ExecDevSessionRequest) {
			env := req.GetEnv()
			if env[guestEnvWorkspace] == ws && env[guestEnvLock] == "" {
				f.srv.Fail(writeProc, connect.NewError(connect.CodePermissionDenied, errors.New("manifest write denied")))
			}
		}
		res, err := f.direct.Sync(t.Context(), f.params)
		f.srv.BeforeExec = nil
		if res != nil || connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("sync = %+v, %v, want permission_denied", res, err)
		}
		f.requireLock(t, false)
		f.requireManifest(t, f.previous)
		if res, err := f.direct.Sync(t.Context(), f.params); err != nil || res.Uploaded != 1 {
			t.Fatalf("retry = %+v, %v, want one upload", res, err)
		}
	})
}

func TestManifestWriteOutcomeUnknown(t *testing.T) {
	t.Parallel()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	wire := func(code connect.Code) error {
		// A server status that the client received has a wire error.
		return connect.NewWireError(code, errors.New("server status"))
	}
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{name: "caller canceled", ctx: canceled, err: context.Canceled, want: true},
		{name: "caller error without a canceled context", ctx: t.Context(), err: context.DeadlineExceeded, want: true},
		{name: "retry budget", ctx: t.Context(), err: localError(connect.CodeDeadlineExceeded, errTransferBudget), want: true},
		{name: "transport failure", ctx: t.Context(), err: io.ErrUnexpectedEOF, want: true},
		{name: "acknowledgement mismatch", ctx: t.Context(), err: localError(connect.CodeDataLoss, errors.New("mismatch")), want: true},
		{name: "server data loss", ctx: t.Context(), err: wire(connect.CodeDataLoss), want: true},
		{name: "server internal error", ctx: t.Context(), err: wire(connect.CodeInternal), want: true},
		{name: "permission denied", ctx: t.Context(), err: wire(connect.CodePermissionDenied)},
		{name: "failed precondition", ctx: t.Context(), err: wire(connect.CodeFailedPrecondition)},
		{name: "unauthenticated", ctx: t.Context(), err: wire(connect.CodeUnauthenticated)},
		{name: "invalid argument", ctx: t.Context(), err: wire(connect.CodeInvalidArgument)},
	} {
		if got := manifestWriteOutcomeUnknown(tc.ctx, tc.err); got != tc.want {
			t.Errorf("%s: manifestWriteOutcomeUnknown = %t, want %t", tc.name, got, tc.want)
		}
	}
}
