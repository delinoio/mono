// SPDX-License-Identifier: FSL-1.1-ALv2

package layers_test

import (
	"context"
	"errors"
	"net/http"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/ownsand"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
	"github.com/delinoio/mono/servers/sandrun-api/internal/api"
	"github.com/delinoio/mono/servers/sandrun-api/internal/devsession"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient"
	"github.com/delinoio/mono/servers/sandrun-api/internal/ownsandclient/ownsandfake"
	"github.com/delinoio/mono/servers/sandrun-api/internal/testenv"
)

type gatedWriteProvider struct {
	*ownsandfake.Fake
	started, resume  chan struct{}
	chunks, finishes atomic.Int32
	mu               sync.Mutex
	opens            []observedWriteOpen
}

type observedWriteOpen struct {
	key, sandboxID string
	params         ownsand.FileWriteParams
}

func (p *gatedWriteProvider) writeOpens() []observedWriteOpen {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.opens)
}

func (p *gatedWriteProvider) New(orgID, key string) (ownsandclient.Client, error) {
	client, err := p.Fake.New(orgID, key)
	if err != nil {
		return nil, err
	}
	return &gatedWriteClient{Client: client, provider: p, key: key}, nil
}

type gatedWriteClient struct {
	ownsandclient.Client
	provider *gatedWriteProvider
	key      string
}

func (c *gatedWriteClient) OpenFileWrite(sandboxID string, params ownsand.FileWriteParams) (ownsandclient.FileWrite, error) {
	c.provider.mu.Lock()
	c.provider.opens = append(c.provider.opens, observedWriteOpen{key: c.key, sandboxID: sandboxID, params: params})
	c.provider.mu.Unlock()
	write, err := c.Client.OpenFileWrite(sandboxID, params)
	if err != nil {
		return nil, err
	}
	return &gatedFileWrite{FileWrite: write, provider: c.provider}, nil
}

type gatedFileWrite struct {
	ownsandclient.FileWrite
	provider *gatedWriteProvider
}

func (w *gatedFileWrite) WriteChunk(ctx context.Context, offset int64, data []byte) (*ownsandv1.WriteFileResponse, error) {
	first := w.provider.chunks.Add(1) == 1
	res, err := w.FileWrite.WriteChunk(ctx, offset, data)
	if !first || err != nil || w.provider.started == nil {
		return res, err
	}
	// Hold the response after the guest retains the chunk. The credential
	// can change while SandRun still owns the write entry.
	close(w.provider.started)
	select {
	case <-w.provider.resume:
		return res, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (w *gatedFileWrite) Finish(ctx context.Context, offset int64, data []byte, size int64, mode uint32) (*ownsandv1.WriteFileResponse, error) {
	w.provider.finishes.Add(1)
	return w.FileWrite.Finish(ctx, offset, data, size, mode)
}

type writeWaitContext struct {
	context.Context
	reachedWait func()
}

func (c writeWaitContext) Done() <-chan struct{} {
	// acquire reads Done when it selects on an existing write entry. The
	// fixture holds that entry so the waiting chunk cannot acquire it yet.
	var pcs [1]uintptr
	n := runtime.Callers(2, pcs[:])
	frame, _ := runtime.CallersFrames(pcs[:n]).Next()
	if frame.Function == "github.com/delinoio/mono/servers/sandrun-api/internal/devsession.(*writes).acquire" {
		c.reachedWait()
	}
	return c.Context.Done()
}

// expiringContext follows its parent until expire ends it with a chosen error.
// The parent is set before the context is shared, so it needs no lock. Every
// Done call returns the same channel, as the context contract requires. The
// channel closes when expire runs or when the parent ends, whichever is first.
type expiringContext struct {
	context.Context
	done      chan struct{}
	watch     sync.Once
	closeDone sync.Once
	mu        sync.Mutex
	err       error
}

func (c *expiringContext) Done() <-chan struct{} {
	// The parent is assigned after construction, so the watcher starts on the
	// first Done call, which happens only after the parent is set.
	c.watch.Do(func() {
		go func() {
			select {
			case <-c.Context.Done():
				c.close()
			case <-c.done:
			}
		}()
	})
	return c.done
}

func (c *expiringContext) close() {
	c.closeDone.Do(func() { close(c.done) })
}

func (c *expiringContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	return c.Context.Err()
}

func (c *expiringContext) expire(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = err
		c.close()
	}
}

func TestExpiringContextKeepsOneDoneChannel(t *testing.T) {
	t.Parallel()
	newContext := func(parent context.Context) *expiringContext {
		return &expiringContext{Context: parent, done: make(chan struct{})}
	}
	closed := func(c <-chan struct{}) bool {
		select {
		case <-c:
			return true
		default:
			return false
		}
	}
	t.Run("every Done returns the same open channel", func(t *testing.T) {
		t.Parallel()
		parent, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := newContext(parent)
		first := c.Done()
		if second := c.Done(); first != second {
			t.Fatal("Done returned a different channel on the second call")
		}
		if closed(first) || c.Err() != nil {
			t.Fatalf("a live context is closed: err = %v", c.Err())
		}
	})
	for _, expiry := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run("expire with "+expiry.Error(), func(t *testing.T) {
			t.Parallel()
			parent, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := newContext(parent)
			before := c.Done()
			c.expire(expiry)
			// The channel is closed when expire returns, not after a relay
			// goroutine runs.
			if !closed(before) || !closed(c.Done()) {
				t.Fatal("the done channel is open right after expire")
			}
			if c.Done() != before {
				t.Fatal("Done returned a different channel after expire")
			}
			if err := c.Err(); !errors.Is(err, expiry) {
				t.Fatalf("Err() = %v, want %v", err, expiry)
			}
			// A later expiry or parent cancellation keeps the first error.
			c.expire(errors.New("later"))
			cancel()
			if err := c.Err(); !errors.Is(err, expiry) {
				t.Fatalf("Err() after a later expiry = %v, want %v", err, expiry)
			}
		})
	}
	t.Run("parent cancellation closes the same channel", func(t *testing.T) {
		t.Parallel()
		parent, cancel := context.WithCancel(t.Context())
		c := newContext(parent)
		done := c.Done()
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("parent cancellation did not close the done channel")
		}
		if c.Done() != done {
			t.Fatal("Done returned a different channel after parent cancellation")
		}
		if err := c.Err(); !errors.Is(err, context.Canceled) {
			t.Fatalf("Err() = %v, want context.Canceled", err)
		}
	})
}

func TestDevSessionFileWriteWaitHonorsContext(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		final bool
		code  connect.Code
	}{
		{name: "canceled chunk", code: connect.CodeCanceled},
		{name: "deadline on finish", final: true, code: connect.CodeDeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := &gatedWriteProvider{
				Fake: ownsandfake.New(), started: make(chan struct{}), resume: make(chan struct{}),
			}
			w := newWorkWorldWithProvider(t, devsession.Timing{}, provider.Fake, provider)
			s, sandboxID := w.runningSession(t)

			// The waiter ends only after writes.acquire reached the busy-entry
			// wait, so a server-side expiry before admission cannot satisfy
			// this test.
			waiterReachedWait := make(chan struct{})
			waiterCtx := &expiringContext{done: make(chan struct{})}
			reachedWait := sync.OnceFunc(func() {
				close(waiterReachedWait)
				if tc.code == connect.CodeCanceled {
					waiterCtx.expire(context.Canceled)
				} else {
					waiterCtx.expire(context.DeadlineExceeded)
				}
			})
			handler := w.env.App.Handler()
			httpClient, baseURL := startStreamH2C(t, http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
				if req.Header.Get("X-Test-Write-Waiter") == "true" {
					// End the server context first so the test observes the
					// handler's RPC response while the client still waits.
					// Keep Connect from wrapping the observer in a deadline
					// context; the client context still bounds the request.
					req.Header.Del("Connect-Timeout-Ms")
					waiterCtx.Context = req.Context()
					req = req.WithContext(writeWaitContext{Context: waiterCtx, reachedWait: reachedWait})
				}
				handler.ServeHTTP(rw, req)
			}), 1<<16)

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			resume := sync.OnceFunc(func() { close(provider.resume) })
			defer resume()
			client := sandrunv1connect.NewDevSessionServiceClient(httpClient, baseURL)
			writeID := api.NewID()
			write := func(ctx context.Context, offset int64, data string, final, waiter bool) (*connect.Response[sandrunv1.WriteDevSessionFileResponse], error) {
				req := connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
					OrganizationId: w.org.ID, DevSessionId: s.GetDevSessionId(), WriteId: writeID,
					Path: "fixture.txt", Offset: offset, Data: []byte(data), Final: final,
				})
				req.Header().Set("Authorization", "Bearer "+testenv.UserTokenPrefix+w.org.Member)
				if waiter {
					req.Header().Set("X-Test-Write-Waiter", "true")
				}
				return client.WriteDevSessionFile(ctx, req)
			}
			first := make(chan error, 1)
			go func() {
				_, err := write(t.Context(), 0, "a", false, false)
				first <- err
			}()
			select {
			case <-provider.started:
			case err := <-first:
				t.Fatalf("first chunk returned before the provider gate: %v", err)
			case <-ctx.Done():
				t.Fatal("first chunk did not reach OwnSand")
			}

			_, err := write(ctx, 1, "b", tc.final, true)
			select {
			case <-waiterReachedWait:
			default:
				t.Fatalf("waiter returned %v before the second write reached the busy-entry wait", err)
			}
			wantErr := context.Canceled
			if tc.code == connect.CodeDeadlineExceeded {
				wantErr = context.DeadlineExceeded
			}
			var rpcErr *connect.Error
			if ctx.Err() != nil || !errors.As(err, &rpcErr) || rpcErr.Code() != tc.code || rpcErr.Message() != wantErr.Error() {
				t.Fatalf("waiter returned %v with client context %v, want server response %v while the first chunk is blocked", err, ctx.Err(), tc.code)
			}
			if chunks, finishes := provider.chunks.Load(), provider.finishes.Load(); chunks != 1 || finishes != 0 {
				t.Fatalf("provider calls before unblocking first chunk: chunks=%d finishes=%d", chunks, finishes)
			}
			t.Logf("SandRun returned %s over HTTP/2 before the first chunk was released; OwnSand saw one chunk and zero finishes", tc.code)

			resume()
			select {
			case err := <-first:
				if err != nil {
					t.Fatalf("first chunk: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("first chunk did not complete")
			}
			r, err := write(ctx, 1, "b", true, false)
			if err != nil || !r.Msg.GetFinished() || r.Msg.GetSizeBytes() != 2 {
				t.Fatalf("retry: %v, %v", r, err)
			}
			if opens, chunks, finishes := len(provider.writeOpens()), provider.chunks.Load(), provider.finishes.Load(); opens != 1 || chunks != 1 || finishes != 1 {
				t.Fatalf("provider calls after retry: opens=%d chunks=%d finishes=%d", opens, chunks, finishes)
			}
			if got, ok := w.fake.File(w.osOrg, sandboxID, "/home/dev/work/fixture.txt"); !ok || string(got) != "ab" {
				t.Fatalf("unexpected file contents: %q (exists=%t)", got, ok)
			}
			t.Log("The first chunk succeeded; the live final retry reused the one open handle and stored both fixture bytes")
		})
	}
}

func TestDevSessionFileWriteRefreshesCredential(t *testing.T) {
	t.Parallel()
	provider := &gatedWriteProvider{
		Fake: ownsandfake.New(), started: make(chan struct{}), resume: make(chan struct{}),
	}
	w := newWorkWorldWithProvider(t, devsession.Timing{}, provider.Fake, provider)
	session, sandboxID := w.runningSession(t)
	owner := w.env.User(w.org.Member)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	resume := sync.OnceFunc(func() { close(provider.resume) })
	defer resume()

	waiterReachedWait := make(chan struct{})
	reachedWait := sync.OnceFunc(func() { close(waiterReachedWait) })
	handler := w.env.App.Handler()
	httpClient, baseURL := startStreamH2C(t, http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		// Keep Connect from wrapping the observer in a deadline context.
		// The client still cancels the request when the test context expires.
		req.Header.Del("Connect-Timeout-Ms")
		handler.ServeHTTP(rw, req.WithContext(writeWaitContext{Context: req.Context(), reachedWait: reachedWait}))
	}), 1<<16)
	waiter := sandrunv1connect.NewDevSessionServiceClient(httpClient, baseURL)

	const path = "rotation.txt"
	writeID, expiredID := api.NewID(), api.NewID()
	write := func(client sandrunv1connect.DevSessionServiceClient, id, path string, offset int64, data string, final bool) (*sandrunv1.WriteDevSessionFileResponse, error) {
		req := connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), WriteId: id, Path: path,
			Offset: offset, Data: []byte(data), Final: final,
		})
		req.Header().Set("Authorization", "Bearer "+testenv.UserTokenPrefix+w.org.Member)
		res, err := client.WriteDevSessionFile(ctx, req)
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	first := make(chan error, 1)
	go func() {
		_, err := write(owner.DevSession, writeID, path, 0, "a", false)
		first <- err
	}()
	select {
	case <-provider.started:
	case err := <-first:
		t.Fatalf("first chunk returned before the gate: %v", err)
	case <-ctx.Done():
		t.Fatal("first chunk did not reach OwnSand")
	}

	// This different write can reach OwnSand while the first response is held.
	if _, err := write(owner.DevSession, expiredID, "expired.txt", 0, "x", false); err != nil {
		t.Fatalf("first chunk of the second write: %v", err)
	}

	waitingResult := make(chan error, 1)
	go func() {
		_, err := write(waiter, writeID, path, 1, "b", false)
		waitingResult <- err
	}()
	select {
	case <-waiterReachedWait:
	case err := <-waitingResult:
		t.Fatalf("waiting chunk returned before reaching the write entry wait: %v", err)
	case <-ctx.Done():
		t.Fatal("waiting chunk did not reach the write entry wait")
	}
	t.Log("The second chunk reached the write entry wait before credential rotation")

	// AddOrg replaces the key for this fake organization and rejects further
	// calls with the old key. It keeps the sandboxes and their write state.
	newKey := ownsandKey('b')
	w.fake.AddOrg(w.osOrg, newKey)
	if _, err := w.setLink(w.org.Admin, w.osOrg, newKey); err != nil {
		t.Fatal(err)
	}
	if got := provider.chunks.Load(); got != 2 {
		t.Fatalf("%d chunks reached OwnSand while the first response was held, want 2", got)
	}
	resume()
	for _, result := range []<-chan error{first, waitingResult} {
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("waiting for the chunks to complete")
		}
	}

	const resolved = "/home/dev/work/" + path
	opens := provider.writeOpens()
	if len(opens) != 3 {
		t.Fatalf("opened %d handles, want one per write and one after rotation", len(opens))
	}
	before, after := opens[0], opens[2]
	if before.key != ownsandKey('a') || after.key != newKey ||
		before.sandboxID != sandboxID || after.sandboxID != sandboxID ||
		after.params.WriteID != writeID || after.params.Path != resolved || len(after.params.BindingSalt) == 0 ||
		before.params.WriteID != after.params.WriteID || before.params.Path != after.params.Path ||
		!slices.Equal(before.params.BindingSalt, after.params.BindingSalt) {
		t.Fatal("the waiting chunk did not open a handle with the replacement key and the original write binding")
	}
	t.Log("The waiting chunk used the replacement credential and the original write binding")

	_, err := write(owner.DevSession, writeID, "wrong.txt", 2, "c", true)
	wantCode(t, "path change after rotation", err, connect.CodeInvalidArgument)
	res, err := write(owner.DevSession, writeID, path, 2, "c", true)
	if err != nil || res.GetOffset() != 2 || res.GetLength() != 1 || !res.GetFinished() || res.GetSizeBytes() != 3 {
		t.Fatalf("finish: %v, %v", res, err)
	}
	if got, ok := w.fake.File(w.osOrg, sandboxID, resolved); !ok || string(got) != "abc" {
		t.Fatalf("file = %q (exists=%t), want abc", got, ok)
	}

	if _, err := write(owner.DevSession, writeID, path, 2, "c", true); err != nil {
		t.Fatalf("replay finished write: %v", err)
	}
	if n := len(provider.writeOpens()); n != 4 {
		t.Fatalf("finish replay opened %d total handles, want 4 after eviction", n)
	}

	// Make the fake guest report that its retained write expired.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.FileError = connect.NewWireError(connect.CodeNotFound, errors.New("write expired"))
	})
	for range 2 {
		_, err := write(owner.DevSession, expiredID, "expired.txt", 1, "y", true)
		wantCode(t, "expired write", err, connect.CodeNotFound)
	}
	opens = provider.writeOpens()
	if len(opens) != 6 || opens[4].key != newKey || opens[5].key != newKey {
		t.Fatal("expected a fresh handle with the replacement key on each expired write attempt")
	}
}

func TestDevSessionReplaysLostWriteFinish(t *testing.T) {
	t.Parallel()
	provider := &gatedWriteProvider{Fake: ownsandfake.New()}
	w := newWorkWorldWithProvider(t, devsession.Timing{}, provider.Fake, provider)
	session, sandboxID := w.runningSession(t)
	owner := w.env.User(w.org.Member)
	ctx := t.Context()
	const path = "fixture.txt"

	writeID := api.NewID()
	if _, err := owner.DevSession.WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
		OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), WriteId: writeID,
		Path: path, Data: []byte("abc"),
	})); err != nil {
		t.Fatal(err)
	}

	// Send the final request over HTTP but drop its response before Connect
	// can deliver it to the caller.
	client := sandrunv1connect.NewDevSessionServiceClient(dropWriteResponse{owner.HTTP}, w.env.Server.URL)
	final := &sandrunv1.WriteDevSessionFileRequest{
		OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), WriteId: writeID,
		Path: path, Offset: 3, Data: []byte("def"), Final: true, Mode: 0o600,
	}
	_, err := client.WriteDevSessionFile(ctx, connect.NewRequest(final))
	wantCode(t, "lost finish response", err, connect.CodeUnavailable)
	checkFile := func(want string) {
		t.Helper()
		got, ok := w.fake.File(w.osOrg, sandboxID, "/home/dev/work/"+path)
		if !ok || string(got) != want {
			t.Fatalf("file = %q (exists %t), want %q", got, ok, want)
		}
	}
	checkFile("abcdef")

	if _, err := owner.DevSession.WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
		OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), WriteId: api.NewID(),
		Path: path, Data: []byte("newer"), Final: true, Mode: 0o644,
	})); err != nil {
		t.Fatal(err)
	}

	// Fill every other slot of the sandbox with an open write. The finished
	// write is not an open write, so the sandbox is exactly at its limit.
	const limit = 64
	open := make([]string, limit)
	for i := range open {
		open[i] = api.NewID()
		if _, err := owner.DevSession.WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), WriteId: open[i],
			Path: "open.txt", Data: []byte("a"),
		})); err != nil {
			t.Fatalf("open write %d: %v", i, err)
		}
	}
	write := func(req *sandrunv1.WriteDevSessionFileRequest) (*sandrunv1.WriteDevSessionFileResponse, error) {
		res, err := owner.DevSession.WriteDevSessionFile(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	type counts struct{ opens, chunks, finishes int }
	snapshot := func() counts {
		return counts{len(provider.writeOpens()), int(provider.chunks.Load()), int(provider.finishes.Load())}
	}

	// A new write ID is rejected before OwnSand, with a first or a final chunk.
	atCap := snapshot()
	for _, final := range []bool{false, true} {
		_, err := write(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), WriteId: api.NewID(),
			Path: path, Data: []byte("new"), Final: final,
		})
		var rpcErr *connect.Error
		if !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeResourceExhausted ||
			rpcErr.Message() != "too many open file writes for this sandbox" {
			t.Fatalf("new write at capacity (final=%t): %v", final, err)
		}
	}
	if got := snapshot(); got != atCap {
		t.Fatalf("a rejected write reached OwnSand: %+v, want %+v", got, atCap)
	}

	// A different operation under the finished write ID is still rejected,
	// by the relay for another path and by OwnSand for other finish fields.
	changedPath := proto.CloneOf(final)
	changedPath.Path = "other.txt"
	_, err = write(changedPath)
	wantCode(t, "replay with another path", err, connect.CodeInvalidArgument)
	changedData := proto.CloneOf(final)
	changedData.Data = []byte("xyz")
	_, err = write(changedData)
	wantCode(t, "replay with other finish fields", err, connect.CodeFailedPrecondition)
	if got := snapshot(); got.chunks != atCap.chunks || got.finishes != atCap.finishes+1 {
		t.Fatalf("unexpected OwnSand calls after the rejected operations: %+v, want one finish more than %+v", got, atCap)
	}
	checkFile("newer")

	// The original final request replays the retained result at the limit.
	// The replay neither rewrites the file nor takes a slot.
	for range 2 {
		got, err := write(final)
		if err != nil {
			t.Fatalf("replay at capacity: %v", err)
		}
		if got.GetWriteId() != writeID || got.GetOffset() != 3 || got.GetLength() != 3 || !got.GetFinished() || got.GetSizeBytes() != 6 {
			t.Fatalf("replayed finish = %v, want write %s finished at offset 3 with length 3 and size 6", got, writeID)
		}
		checkFile("newer")
		_, err = write(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), WriteId: api.NewID(),
			Path: path, Data: []byte("new"),
		})
		wantCode(t, "new write after the replay", err, connect.CodeResourceExhausted)
	}
	if got := snapshot(); got.chunks != atCap.chunks {
		t.Fatalf("a replay sent a chunk: %+v, want %d chunks", got, atCap.chunks)
	}
	// All 64 writes are still open: each continues without a new handle.
	opens := len(provider.writeOpens())
	for _, id := range open {
		if _, err := write(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), WriteId: id,
			Path: "open.txt", Offset: 1, Data: []byte("b"),
		}); err != nil {
			t.Fatalf("open write after the replays: %v", err)
		}
	}
	if got := len(provider.writeOpens()); got != opens {
		t.Fatalf("continuing the open writes opened %d new handles", got-opens)
	}

	// After OwnSand drops the retained result, the replay fails with
	// not_found and the relay stops admitting it at the limit.
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.FileError = connect.NewWireError(connect.CodeNotFound, errors.New("write expired"))
	})
	_, err = write(final)
	wantCode(t, "replay after the retained result expired", err, connect.CodeNotFound)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) { o.FileError = nil })
	_, err = write(final)
	wantCode(t, "replay at capacity after expiry", err, connect.CodeResourceExhausted)
	checkFile("newer")
	t.Logf("With %d other writes open, the lost final request of a finished write replayed its retained result twice. A new write ID, another path and other finish fields were rejected. After the retained result expired, the same request failed with not_found and then resource_exhausted.", limit)
}

type dropWriteResponse struct{ client *http.Client }

func (d dropWriteResponse) Do(req *http.Request) (*http.Response, error) {
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("expected a successful response before simulating its loss")
	}
	return nil, connect.NewError(connect.CodeUnavailable, errors.New("finish response lost"))
}

func TestDevSessionFileWriteCap(t *testing.T) {
	t.Parallel()
	provider := &gatedWriteProvider{Fake: ownsandfake.New()}
	w := newWorkWorldWithProvider(t, devsession.Timing{}, provider.Fake, provider)
	profile := w.createProfile(t, devProfileProto("linux-dev", 0, 0))
	owner := w.env.User(w.org.Member)
	startSession := func() *sandrunv1.DevSession {
		t.Helper()
		s := w.createSession(t, owner, profile)
		return w.waitState(t, s.GetDevSessionId(), sandrunv1.RequestState_REQUEST_STATE_RUNNING)
	}
	first, second := startSession(), startSession()

	write := func(session *sandrunv1.DevSession, id string, offset int64, final bool) (*sandrunv1.WriteDevSessionFileResponse, error) {
		res, err := owner.DevSession.WriteDevSessionFile(t.Context(), connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
			OrganizationId: w.org.ID, DevSessionId: session.GetDevSessionId(), WriteId: id,
			Path: "fixture.txt", Offset: offset, Data: []byte("a"), Final: final,
		}))
		if err != nil {
			return nil, err
		}
		return res.Msg, nil
	}
	mustWrite := func(session *sandrunv1.DevSession, id string, offset int64, final bool) {
		t.Helper()
		res, err := write(session, id, offset, final)
		if err != nil || res.GetFinished() != final {
			t.Fatalf("write at offset %d (final=%t): %v, %v", offset, final, res, err)
		}
	}

	const limit = 64
	var ids [limit]string
	for i := range ids {
		ids[i] = api.NewID()
		mustWrite(first, ids[i], 0, false)
	}
	newID := api.NewID()
	_, err := write(first, newID, 0, false)
	var rpcErr *connect.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeResourceExhausted ||
		rpcErr.Message() != "too many open file writes for this sandbox" {
		t.Fatalf("write at capacity: %v", err)
	}
	if opens, chunks, finishes := len(provider.writeOpens()), provider.chunks.Load(), provider.finishes.Load(); opens != limit || chunks != limit || finishes != 0 {
		t.Fatalf("rejected write reached OwnSand: opens=%d chunks=%d finishes=%d", opens, chunks, finishes)
	}

	mustWrite(second, newID, 0, false)
	mustWrite(first, ids[0], 1, false)
	if got := len(provider.writeOpens()); got != limit+1 {
		t.Fatalf("unexpected handle count after continuing a write: got %d, want %d", got, limit+1)
	}
	mustWrite(first, ids[0], 2, true)
	mustWrite(first, newID, 0, false)

	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.FileError = connect.NewWireError(connect.CodeNotFound, errors.New("write expired"))
	})
	_, err = write(first, ids[1], 1, false)
	wantCode(t, "guest expiry", err, connect.CodeNotFound)
	w.fake.Update(w.osOrg, func(o *ownsandfake.Org) {
		o.FileError = nil
	})
	mustWrite(first, api.NewID(), 0, false)
	t.Logf("Connect rejected a new write at the sandbox limit of %d before any OwnSand call. Another sandbox and an existing write succeeded at the limit. Finish and guest not_found each freed a slot.", limit)
}
