// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// writeCancelFixture is a fake with one running dev session. A test calls the
// handler directly, so it can hold the busy slot of a write as the earlier
// chunk that a later chunk waits for.
type writeCancelFixture struct {
	s       *Server
	ds      *sandrunv1.DevSession
	writeID string
	dir     string
}

func newWriteCancelFixture(t *testing.T) *writeCancelFixture {
	t.Helper()
	writeID, err := uuidv7.NewString()
	if err != nil {
		t.Fatal(err)
	}
	ds := &sandrunv1.DevSession{
		OrganizationId: "018f0000-0000-7000-8000-0000000000e0",
		DevSessionId:   "018f0000-0000-7000-8000-0000000000e1",
		State:          sandrunv1.RequestState_REQUEST_STATE_RUNNING,
		WorkspacePath:  fixtureTempDir(t),
	}
	s := &Server{
		orgs:         []*sandrunv1.Organization{{OrganizationId: ds.GetOrganizationId()}},
		sessions:     []*devSessionRecord{{session: ds}},
		sessionExecs: make(map[string]*sessionExecs),
	}
	s.guest = newGuest(s)
	t.Cleanup(s.guest.cancel)
	return &writeCancelFixture{s: s, ds: ds, writeID: writeID, dir: ds.GetWorkspacePath()}
}

func (f *writeCancelFixture) write(ctx context.Context, offset int64, data string, final bool) (*sandrunv1.WriteDevSessionFileResponse, error) {
	res, err := (&devSessionService{s: f.s}).WriteDevSessionFile(ctx, connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
		OrganizationId: f.ds.GetOrganizationId(),
		DevSessionId:   f.ds.GetDevSessionId(),
		WriteId:        f.writeID,
		Path:           "out.txt",
		Offset:         offset,
		Data:           []byte(data),
		Final:          final,
	}))
	if err != nil {
		return nil, err
	}
	return res.Msg, nil
}

// pending returns the write state of the fixture's write ID, or nil.
func (f *writeCancelFixture) pending() *pendingWrite {
	f.s.guest.mu.Lock()
	defer f.s.guest.mu.Unlock()
	return f.s.guest.writes[writeKey{
		organizationID: f.ds.GetOrganizationId(),
		devSessionID:   f.ds.GetDevSessionId(),
		writeID:        f.writeID,
	}]
}

// staged returns the staged bytes of the write, in order, with the ranges
// guarded the way a chunk guards them.
func (f *writeCancelFixture) staged(t *testing.T) []string {
	t.Helper()
	w := f.pending()
	if w == nil {
		t.Fatal("the write ID is not bound")
	}
	w.busy <- struct{}{}
	defer func() { <-w.busy }()
	var out []string
	for _, r := range w.ranges {
		out = append(out, string(r.data))
	}
	return out
}

func (f *writeCancelFixture) requireNoDestination(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(f.dir, "out.txt")); !os.IsNotExist(err) {
		t.Fatalf("the destination exists or cannot be checked: %v", err)
	}
}

func (f *writeCancelFixture) requireDestination(t *testing.T, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(f.dir, "out.txt"))
	if err != nil || string(got) != want {
		t.Fatalf("destination = %q, %v, want %q", got, err, want)
	}
}

func TestWriteDevSessionFileWaitHonorsContext(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		code connect.Code
		// ctx returns the request context of the waiting chunk and a function
		// that ends the request. A deadline ends the request without it.
		ctx func(t *testing.T) (context.Context, func())
	}{
		{
			name: "canceled chunk",
			code: connect.CodeCanceled,
			ctx: func(t *testing.T) (context.Context, func()) {
				ctx, cancel := context.WithCancel(t.Context())
				return ctx, cancel
			},
		},
		{
			name: "expired final chunk",
			code: connect.CodeDeadlineExceeded,
			ctx: func(t *testing.T) (context.Context, func()) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				t.Cleanup(cancel)
				// The synctest clock moves to the deadline when every
				// goroutine waits, so the test only has to wait for the result.
				return ctx, func() {}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newWriteCancelFixture(t)
				if _, err := f.write(t.Context(), 0, "ab", false); err != nil {
					t.Fatal(err)
				}
				w := f.pending()

				// The earlier chunk is still in flight: it holds the write.
				w.busy <- struct{}{}
				ctx, end := tc.ctx(t)
				type result struct {
					res *sandrunv1.WriteDevSessionFileResponse
					err error
				}
				done := make(chan result, 1)
				go func() {
					res, err := f.write(ctx, 4, "ef", true)
					done <- result{res, err}
				}()
				synctest.Wait()
				select {
				case r := <-done:
					t.Fatalf("the waiting chunk returned before the earlier chunk or its context ended: %v, %v", r.res, r.err)
				default:
				}
				end()
				r := <-done
				if got := connect.CodeOf(r.err); got != tc.code || r.res != nil {
					t.Fatalf("waiting chunk = %v, %v, want code %v", r.res, r.err, tc.code)
				}
				<-w.busy
				if got := f.staged(t); len(got) != 1 || got[0] != "ab" {
					t.Fatalf("staged ranges = %q, want only the first chunk", got)
				}
				f.requireNoDestination(t)

				// The earlier chunk can still finish.
				if _, err := f.write(t.Context(), 2, "cd", false); err != nil {
					t.Fatalf("earlier chunk: %v", err)
				}
				if got := f.staged(t); len(got) != 1 || got[0] != "abcd" {
					t.Fatalf("staged ranges = %q, want the two finished chunks", got)
				}
				f.requireNoDestination(t)

				// A retry reuses the write ID and path, and the finished write
				// replays its final chunk.
				first, err := f.write(t.Context(), 4, "ef", true)
				if err != nil || !first.GetFinished() || first.GetSizeBytes() != 6 {
					t.Fatalf("retry = %v, %v, want a finished 6-byte write", first, err)
				}
				f.requireDestination(t, "abcdef")
				replay, err := f.write(t.Context(), 4, "ef", true)
				if err != nil || replay.GetSizeBytes() != 6 || !replay.GetFinished() {
					t.Fatalf("final replay = %v, %v", replay, err)
				}
				f.requireDestination(t, "abcdef")
			})
		})
	}
}

func TestWriteDevSessionFileEndedRequestBindsNothing(t *testing.T) {
	t.Parallel()
	f := newWriteCancelFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.write(ctx, 0, "ab", true); connect.CodeOf(err) != connect.CodeCanceled {
		t.Fatalf("write with a canceled context = %v, want canceled", err)
	}
	if f.pending() != nil {
		t.Fatal("a canceled first chunk bound the write ID")
	}
	f.requireNoDestination(t)

	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	if _, err := f.write(expired, 0, "ab", true); connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		t.Fatalf("write with an expired context = %v, want deadline_exceeded", err)
	}
	if f.pending() != nil {
		t.Fatal("an expired first chunk bound the write ID")
	}

	// The same write ID and path still work.
	if res, err := f.write(t.Context(), 0, "ab", true); err != nil || !res.GetFinished() {
		t.Fatalf("retry = %v, %v", res, err)
	}
	f.requireDestination(t, "ab")
}

// endsWhileWaitingContext is live until the handler checks it once. The test
// then ends it with end, so the request ends while the handler waits for
// guest.mu and not before the handler's first check.
type endsWhileWaitingContext struct {
	context.Context
	checked chan struct{}
	once    sync.Once
	mu      sync.Mutex
	err     error
}

func newEndsWhileWaitingContext(parent context.Context) *endsWhileWaitingContext {
	return &endsWhileWaitingContext{Context: parent, checked: make(chan struct{})}
}

func (c *endsWhileWaitingContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.once.Do(func() { close(c.checked) })
	}
	return c.err
}

func (c *endsWhileWaitingContext) end(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = err
}

func TestWriteDevSessionFileEndedWhileWaitingForGuestBindsNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		err  error
		code connect.Code
	}{
		{name: "canceled", err: context.Canceled, code: connect.CodeCanceled},
		{name: "deadline", err: context.DeadlineExceeded, code: connect.CodeDeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWriteCancelFixture(t)
			ctx := newEndsWhileWaitingContext(t.Context())

			// Another call holds guest.mu while the first chunk of a new write
			// waits for it.
			f.s.guest.mu.Lock()
			type result struct {
				res *sandrunv1.WriteDevSessionFileResponse
				err error
			}
			done := make(chan result, 1)
			go func() {
				res, err := f.write(ctx, 0, "ab", true)
				done <- result{res, err}
			}()
			<-ctx.checked
			ctx.end(tc.err)
			f.s.guest.mu.Unlock()

			r := <-done
			if got := connect.CodeOf(r.err); got != tc.code || r.res != nil {
				t.Fatalf("waiting first chunk = %v, %v, want code %v", r.res, r.err, tc.code)
			}
			if f.pending() != nil {
				t.Fatal("a first chunk that ended while it waited bound the write ID")
			}
			f.requireNoDestination(t)

			// The same write ID still works with a path that differs from the
			// ended request.
			retry, err := (&devSessionService{s: f.s}).WriteDevSessionFile(t.Context(), connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
				OrganizationId: f.ds.GetOrganizationId(),
				DevSessionId:   f.ds.GetDevSessionId(),
				WriteId:        f.writeID,
				Path:           "other.txt",
				Data:           []byte("cd"),
				Final:          true,
			}))
			if err != nil || !retry.Msg.GetFinished() {
				t.Fatalf("retry with another path = %v, %v", retry, err)
			}
		})
	}
}

func TestWriteDevSessionFileEndedWhileWaitingKeepsBoundPathCheck(t *testing.T) {
	t.Parallel()
	f := newWriteCancelFixture(t)
	if _, err := f.write(t.Context(), 0, "ab", false); err != nil {
		t.Fatal(err)
	}
	// A bound ID still rejects a different path.
	_, err := (&devSessionService{s: f.s}).WriteDevSessionFile(t.Context(), connect.NewRequest(&sandrunv1.WriteDevSessionFileRequest{
		OrganizationId: f.ds.GetOrganizationId(),
		DevSessionId:   f.ds.GetDevSessionId(),
		WriteId:        f.writeID,
		Path:           "other.txt",
		Offset:         2,
		Data:           []byte("cd"),
	}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("bound ID with another path = %v, want invalid_argument", err)
	}
	if f.pending() == nil {
		t.Fatal("the bound write ID was lost")
	}
}

func TestWriteDevSessionFileUncanceledChunksCompleteAndReplay(t *testing.T) {
	t.Parallel()
	f := newWriteCancelFixture(t)
	if _, err := f.write(t.Context(), 0, "ab", false); err != nil {
		t.Fatal(err)
	}
	final, err := f.write(t.Context(), 2, "cd", true)
	if err != nil || !final.GetFinished() || final.GetSizeBytes() != 4 {
		t.Fatalf("final chunk = %v, %v", final, err)
	}
	f.requireDestination(t, "abcd")
	replay, err := f.write(t.Context(), 2, "cd", true)
	if err != nil || !replay.GetFinished() || replay.GetSizeBytes() != 4 {
		t.Fatalf("final replay = %v, %v", replay, err)
	}
}
