// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/delinoio/mono/go/uuidv7"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/protos/delino/sandrun/v1/sandrunv1connect"
)

func TestFakeReadBinding(t *testing.T) {
	s := New()
	const timeout = 5 * time.Second
	t.Cleanup(func() {
		done := make(chan struct{})
		go func() {
			s.Close()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(timeout):
			t.Error("the fake server did not close within the timeout")
		}
	})
	org := s.AddOrganization("read binding").GetOrganizationId()
	client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
	ctx := t.Context()
	newSession := func() *sandrunv1.DevSession {
		t.Helper()
		profile := s.AddDevSessionProfile(org, "read", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
		res, err := client.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{
			OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(),
		}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg.GetDevSession()
	}
	writeFixture := func(session *sandrunv1.DevSession, path, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(session.GetWorkspacePath(), path), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	type readResult struct {
		data string
		// offsets holds the wire offset of each data chunk in arrival order.
		offsets []int64
		events  int
		size    int64
		err     error
	}
	read := func(session *sandrunv1.DevSession, id, path string, offset int64) readResult {
		readCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		result := readResult{size: -1}
		stream, err := client.ReadDevSessionFile(readCtx, listTestRequest(&sandrunv1.ReadDevSessionFileRequest{
			OrganizationId: org, DevSessionId: session.GetDevSessionId(), ReadId: id, Path: path, Offset: offset,
		}))
		if err != nil {
			result.err = err
			return result
		}
		defer stream.Close()
		for stream.Receive() {
			result.events++
			event := stream.Msg()
			if chunk := event.GetChunk(); chunk != nil {
				result.offsets = append(result.offsets, chunk.GetOffset())
				result.data += string(chunk.GetData())
			}
			if end := event.GetEnd(); end != nil {
				result.size = end.GetSizeBytes()
			}
		}
		result.err = stream.Err()
		return result
	}
	// checkReadFrom also verifies the wire offset of the first chunk equals the
	// requested offset, so a fake that sends the right bytes with a
	// rounded-down offset fails.
	checkReadFrom := func(t *testing.T, got readResult, offset int64, want string, size int64) {
		t.Helper()
		if got.err != nil || got.data != want || got.size != size {
			t.Fatalf("read returned %+v, want %q and end size %d", got, want, size)
		}
		if want == "" {
			if len(got.offsets) != 0 {
				t.Fatalf("read returned chunk offsets %v, want no chunks", got.offsets)
			}
			return
		}
		if len(got.offsets) == 0 || got.offsets[0] != offset {
			t.Fatalf("read returned chunk offsets %v, want the first offset to equal the requested offset %d", got.offsets, offset)
		}
	}
	checkRead := func(t *testing.T, got readResult, want string, size int64) {
		t.Helper()
		checkReadFrom(t, got, 0, want, size)
	}
	checkRejected := func(t *testing.T, got readResult, code connect.Code) {
		t.Helper()
		if connect.CodeOf(got.err) != code || got.events != 0 {
			t.Fatalf("read returned %v and %d events, want %v and zero events", got.err, got.events, code)
		}
	}

	const (
		path, otherPath = "fixture.txt", "other.txt"
		original        = "original snapshot"
		replacement     = "replaced file"
		independent     = "second session"
	)
	first, second := newSession(), newSession()
	writeFixture(first, path, original)
	writeFixture(first, otherPath, "different path")
	writeFixture(second, path, independent)
	const retainedID = "018f0000-0000-7000-8000-000000000001"
	checkRead(t, read(first, retainedID, path, 0), original, int64(len(original)))

	for _, tc := range []struct {
		name    string
		path    string
		message string
	}{
		{"empty path", "", "invalid path: is required"},
		{"path contains NUL", "bad\x00path", "invalid path: must be valid UTF-8 without NUL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, err := uuidv7.NewString()
			if err != nil {
				t.Fatal(err)
			}
			before := len(s.ReadRequests())
			got := read(first, id, tc.path, 0)
			checkRejected(t, got, connect.CodeInvalidArgument)
			var rpcErr *connect.Error
			if !errors.As(got.err, &rpcErr) || rpcErr.Message() != tc.message {
				t.Fatalf("read returned %v, want %q", got.err, tc.message)
			}
			requests := s.ReadRequests()[before:]
			if len(requests) != 1 {
				t.Fatalf("recorded %d requests, want one", len(requests))
			}
			req := requests[0]
			if req.GetReadId() != id || req.GetPath() != tc.path || req.GetOffset() != 0 {
				t.Fatalf("recorded request %v, want read ID %q, path %q and offset zero", req, id, tc.path)
			}
			checkRead(t, read(first, id, path, 0), original, int64(len(original)))
		})
	}
	t.Run("directory", func(t *testing.T) {
		checkRejected(t, read(first, "018f0000-0000-7000-8000-000000000007", ".", 0), connect.CodeFailedPrecondition)
	})
	t.Run("missing file", func(t *testing.T) {
		checkRejected(t, read(first, "018f0000-0000-7000-8000-000000000008", "missing.txt", 0), connect.CodeNotFound)
	})
	t.Run("symlink to regular file", func(t *testing.T) {
		const link = "link.txt"
		if err := os.Symlink(path, filepath.Join(first.GetWorkspacePath(), link)); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("cannot create a symlink on this Windows host: %v", err)
			}
			t.Fatal(err)
		}
		checkRead(t, read(first, "018f0000-0000-7000-8000-000000000009", link, 0), original, int64(len(original)))
	})
	t.Run("FIFO without a writer", func(t *testing.T) {
		if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
			t.Skip("the FIFO fixture runs on Linux and macOS")
		}
		const pipe = "input.pipe"
		setupCtx, cancel := context.WithTimeout(t.Context(), timeout)
		defer cancel()
		if out, err := exec.CommandContext(setupCtx, "mkfifo", filepath.Join(first.GetWorkspacePath(), pipe)).CombinedOutput(); err != nil {
			t.Fatalf("mkfifo: %v: %s", err, out)
		}
		checkRejected(t, read(first, "018f0000-0000-7000-8000-000000000010", pipe, 0), connect.CodeFailedPrecondition)
	})

	t.Run("different session", func(t *testing.T) {
		checkRejected(t, read(second, retainedID, path, 0), connect.CodeAlreadyExists)
		checkRead(t, read(second, "018f0000-0000-7000-8000-000000000018", path, 0), independent, int64(len(independent)))
	})
	t.Run("different path", func(t *testing.T) {
		checkRejected(t, read(first, retainedID, otherPath, 0), connect.CodeFailedPrecondition)
	})
	writeFixture(first, path, replacement)
	t.Run("resume original snapshot", func(t *testing.T) {
		const offset = 4
		absolute := filepath.Join(first.GetWorkspacePath(), path)
		checkReadFrom(t, read(first, retainedID, absolute, offset), offset, original[offset:], int64(len(original)))
	})
	t.Run("case-equivalent read ID", func(t *testing.T) {
		s.guest.mu.Lock()
		before := len(s.guest.snapshots)
		s.guest.mu.Unlock()
		upper := strings.ToUpper(retainedID)
		if upper == retainedID {
			t.Fatalf("fixture read ID %q has no letters to change case", retainedID)
		}
		// The uppercase spelling addresses the snapshot that the lowercase
		// spelling bound, even though the file has changed since.
		checkRead(t, read(first, upper, path, 0), original, int64(len(original)))
		checkReadFrom(t, read(first, upper, path, 4), 4, original[4:], int64(len(original)))
		checkRejected(t, read(second, upper, path, 0), connect.CodeAlreadyExists)
		checkRejected(t, read(first, upper, otherPath, 0), connect.CodeFailedPrecondition)
		s.guest.mu.Lock()
		after := len(s.guest.snapshots)
		s.guest.mu.Unlock()
		if after != before {
			t.Fatalf("snapshots grew from %d to %d, want the canonical ID to share one snapshot", before, after)
		}
	})
	t.Run("invalid read IDs", func(t *testing.T) {
		for _, tc := range []struct{ name, id string }{
			{"empty", ""},
			{"not a UUID", "retained-read"},
			{"UUID v4", "550e8400-e29b-41d4-a716-446655440000"},
			{"nil UUID", "00000000-0000-0000-0000-000000000000"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s.guest.mu.Lock()
				snapshots, reads := len(s.guest.snapshots), len(s.guest.reads)
				s.guest.mu.Unlock()
				got := read(first, tc.id, path, 0)
				checkRejected(t, got, connect.CodeInvalidArgument)
				var rpcErr *connect.Error
				if !errors.As(got.err, &rpcErr) || rpcErr.Message() != "invalid read_id: must be a UUID v7" {
					t.Fatalf("read returned %v, want the invalid read_id message", got.err)
				}
				s.guest.mu.Lock()
				defer s.guest.mu.Unlock()
				if len(s.guest.snapshots) != snapshots || len(s.guest.reads) != reads {
					t.Fatalf("invalid read ID left %d snapshots and %d recorded reads, want %d and %d",
						len(s.guest.snapshots), len(s.guest.reads), snapshots, reads)
				}
			})
		}
	})
	t.Run("snapshot size boundary", func(t *testing.T) {
		size := int64(len(original))
		atEnd := read(first, retainedID, path, size)
		checkRead(t, atEnd, "", size)
		if atEnd.events != 1 {
			t.Fatalf("read at size sent %d events, want one end event", atEnd.events)
		}
		checkPastEnd := func(t *testing.T, got readResult) {
			t.Helper()
			checkRejected(t, got, connect.CodeOutOfRange)
			const message = "OwnSand: offset is beyond the end of the file"
			var rpcErr *connect.Error
			if !errors.As(got.err, &rpcErr) || rpcErr.Message() != message {
				t.Fatalf("read returned %v, want %q", got.err, message)
			}
		}
		// The bound read ID keeps the size of its snapshot, not of the
		// replaced file, and a new read ID uses the current size.
		checkPastEnd(t, read(first, retainedID, path, size+1))
		checkPastEnd(t, read(first, "018f0000-0000-7000-8000-000000000011", path, int64(len(replacement))+1))
	})

	t.Run("concurrent first reads", func(t *testing.T) {
		const id = "018f0000-0000-7000-8000-000000000002"
		sessions := [2]*sandrunv1.DevSession{first, second}
		var results [2]readResult
		var requests sync.WaitGroup
		start := make(chan struct{})

		// Stage both handlers at the initial snapshot miss, before either binds,
		// so the post-read recheck decides the winner. Deleting the recheck then
		// binds the ID twice and the fixture fails.
		stagingCtx, stopStaging := context.WithTimeout(t.Context(), timeout)
		defer stopStaging()
		gate := newStagingGate(stagingCtx, len(sessions))
		var missCount atomic.Int32
		s.guest.mu.Lock()
		s.guest.afterSnapshotMiss = func(missID string) {
			if missID != id {
				return
			}
			missCount.Add(1)
			gate.arrive()
		}
		s.guest.mu.Unlock()
		t.Cleanup(func() {
			s.guest.mu.Lock()
			s.guest.afterSnapshotMiss = nil
			s.guest.mu.Unlock()
		})
		for i, session := range sessions {
			requests.Go(func() {
				<-start
				results[i] = read(session, id, path, 0)
			})
		}
		close(start)
		requests.Wait()
		// A read that failed before the hook leaves the gate waiting. Settle and
		// join it so that no waiter outlives this subtest.
		stopStaging()
		gate.join()
		if got := missCount.Load(); got != int32(len(sessions)) {
			t.Fatalf("%d reads reached the initial snapshot miss, want %d", got, len(sessions))
		}

		// Until the minimum Go version includes the fix for golang/go#80127,
		// select the expected string directly to avoid an ARM64 stack slot overlap.
		winner, loser := 0, 1
		want := replacement
		if results[0].err != nil {
			winner, loser = 1, 0
			want = independent
		}
		size := int64(len(want))
		checkRead(t, results[winner], want, size)
		checkRejected(t, results[loser], connect.CodeAlreadyExists)
		checkReadFrom(t, read(sessions[winner], id, path, 1), 1, want[1:], size)
	})

	t.Run("negative offsets", func(t *testing.T) {
		checkNegative := func(t *testing.T, id, path string) {
			t.Helper()
			before := len(s.ReadRequests())
			checkRejected(t, read(first, id, path, -1), connect.CodeInvalidArgument)
			requests := s.ReadRequests()[before:]
			if len(requests) != 1 {
				t.Fatalf("recorded %d requests, want one", len(requests))
			}
			got := requests[0]
			if got.GetReadId() != id || got.GetPath() != path || got.GetOffset() != -1 {
				t.Fatalf("recorded request %v, want read ID %q, path %q and offset -1", got, id, path)
			}
		}
		t.Run("retry on another path", func(t *testing.T) {
			const id = "018f0000-0000-7000-8000-000000000003"
			checkNegative(t, id, path)
			checkRead(t, read(first, id, otherPath, 0), "different path", int64(len("different path")))
		})
		t.Run("retry after file changes", func(t *testing.T) {
			const id = "018f0000-0000-7000-8000-000000000004"
			checkNegative(t, id, path)
			writeFixture(first, path, "new")
			checkRead(t, read(first, id, path, 0), "new", 3)
		})
		t.Run("missing path", func(t *testing.T) {
			checkNegative(t, "018f0000-0000-7000-8000-000000000005", "missing.txt")
		})
	})
}

// stagingGate holds staged reads until all of them arrive or its context ends.
// The context bounds the wait, so a read that never arrives cannot strand the
// others or the gate's own goroutine.
type stagingGate struct {
	arrived chan struct{}
	release chan struct{}
	// complete is written before release is closed and read only after it.
	complete bool
}

func newStagingGate(ctx context.Context, want int) *stagingGate {
	g := &stagingGate{arrived: make(chan struct{}, want), release: make(chan struct{})}
	go func() {
		defer close(g.release)
		for range want {
			select {
			case <-g.arrived:
			case <-ctx.Done():
				return
			}
		}
		g.complete = true
	}()
	return g
}

// arrive records one staged read and blocks until the gate settles.
func (g *stagingGate) arrive() {
	select {
	case g.arrived <- struct{}{}:
	default:
	}
	<-g.release
}

// join waits for the gate to settle and reports whether every read arrived.
func (g *stagingGate) join() bool {
	<-g.release
	return g.complete
}

func TestFakeReadBindingStagingGate(t *testing.T) {
	t.Parallel()
	const bound = 5 * time.Second
	for _, tc := range []struct {
		name string
		// staged says for each fake read whether it reaches the staging hook
		// or returns before it.
		staged [2]bool
		// timeout ends the gate's own context. Zero means that only the
		// cancellation below can end it.
		timeout time.Duration
		cancel  bool
		want    bool
	}{
		{name: "both reads stage", staged: [2]bool{true, true}, want: true},
		{name: "read returns early, timeout", staged: [2]bool{true, false}, timeout: 50 * time.Millisecond},
		{name: "read returns early, cancellation", staged: [2]bool{true, false}, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.timeout > 0 {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, tc.timeout)
				defer stop()
			}
			gate := newStagingGate(ctx, len(tc.staged))
			var reads sync.WaitGroup
			for _, staged := range tc.staged {
				reads.Go(func() {
					if staged {
						gate.arrive()
					}
				})
			}
			if tc.cancel {
				cancel()
			}
			done := make(chan bool, 1)
			go func() {
				reads.Wait()
				done <- gate.join()
			}()
			select {
			case got := <-done:
				if got != tc.want {
					t.Fatalf("gate reported %v, want %v", got, tc.want)
				}
			case <-time.After(bound):
				t.Fatal("the fixture waiters did not exit")
			}
		})
	}
}

func TestFakeReadStreamChunkLimit(t *testing.T) {
	const path = "fixture.txt"
	chunk := &sandrunv1.ReadDevSessionFileResponse{
		Event: &sandrunv1.ReadDevSessionFileResponse_Chunk{
			Chunk: &sandrunv1.DevSessionFileChunk{Data: []byte("x")},
		},
	}
	end := &sandrunv1.ReadDevSessionFileResponse{
		Event: &sandrunv1.ReadDevSessionFileResponse_End{
			End: &sandrunv1.DevSessionFileEnd{SizeBytes: 1},
		},
	}
	for _, tc := range []struct {
		name  string
		limit int
		want  []*sandrunv1.ReadDevSessionFileResponse
	}{
		{name: "at limit", limit: 1, want: []*sandrunv1.ReadDevSessionFileResponse{chunk}},
		{name: "below limit", limit: 2, want: []*sandrunv1.ReadDevSessionFileResponse{chunk, end}},
		{name: "disabled", limit: 0, want: []*sandrunv1.ReadDevSessionFileResponse{chunk, end}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := New()
			s.ReadStreamChunkLimit = tc.limit
			t.Cleanup(s.Close)
			org := s.AddOrganization("chunk limit").GetOrganizationId()
			profile := s.AddDevSessionProfile(org, "read", sandrunv1.GuestOs_GUEST_OS_LINUX, t.TempDir())
			client := sandrunv1connect.NewDevSessionServiceClient(http.DefaultClient, s.URL)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			res, err := client.CreateDevSession(ctx, listTestRequest(&sandrunv1.CreateDevSessionRequest{
				OrganizationId: org, RunnerProfileId: profile.GetRunnerProfileId(),
			}))
			if err != nil {
				t.Fatal(err)
			}
			session := res.Msg.GetDevSession()
			if err := os.WriteFile(filepath.Join(session.GetWorkspacePath(), path), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}

			checkStream := func(offset int64, want ...*sandrunv1.ReadDevSessionFileResponse) {
				t.Helper()
				stream, err := client.ReadDevSessionFile(ctx, listTestRequest(&sandrunv1.ReadDevSessionFileRequest{
					OrganizationId: org, DevSessionId: session.GetDevSessionId(), ReadId: "018f0000-0000-7000-8000-000000000006", Path: path, Offset: offset,
				}))
				if err != nil {
					t.Fatal(err)
				}
				defer stream.Close()
				for i, event := range want {
					if !stream.Receive() {
						t.Fatalf("offset %d: stream closed before event %d: %v", offset, i, stream.Err())
					}
					if !proto.Equal(stream.Msg(), event) {
						t.Fatalf("offset %d: event %d = %v, want %v", offset, i, stream.Msg(), event)
					}
				}
				if stream.Receive() {
					t.Fatalf("offset %d: unexpected event %v", offset, stream.Msg())
				}
				if err := stream.Err(); err != nil {
					t.Fatalf("offset %d: stream failed: %v", offset, err)
				}
			}
			checkStream(0, tc.want...)
			if tc.limit == 1 {
				checkStream(1, end)
			}
		})
	}
}

func TestValidateTransferPath(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		path string
		ok   bool
	}{
		{"relative", "dir/file.txt", true},
		{"non-ASCII", "\u00e9.txt", true},
		{"NUL", "bad\x00path", false},
		{"invalid UTF-8", "bad\xffpath", false},
		{"truncated UTF-8", "bad\xe2\x82", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := validateTransferPath(tc.path)
			if tc.ok {
				if err != nil {
					t.Fatalf("validateTransferPath(%q) = %v, want nil", tc.path, err)
				}
				return
			}
			var rpcErr *connect.Error
			if !errors.As(err, &rpcErr) || rpcErr.Code() != connect.CodeInvalidArgument ||
				rpcErr.Message() != "invalid path: must be valid UTF-8 without NUL" {
				t.Fatalf("validateTransferPath(%q) = %v, want the malformed path error", tc.path, err)
			}
		})
	}
}
