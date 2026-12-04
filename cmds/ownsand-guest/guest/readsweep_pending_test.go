// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// flakyRemover fails removals while fail is set and otherwise removes the file
// for real. The tests drive sweep with explicit times, so they use no timers.
type flakyRemover struct {
	fail  bool
	calls int
}

func (f *flakyRemover) remove(path string) error {
	f.calls++
	if f.fail {
		return &fs.PathError{Op: "remove", Path: path, Err: errors.New("device busy")}
	}
	return os.Remove(path)
}

// pendingFixture is a manager with one expired read whose snapshot file
// exists.
type pendingFixture struct {
	m     *readManager
	rm    *flakyRemover
	snap  string
	end   time.Time
	out   func() string
	count func(substr string) int
}

func newPendingFixture(t *testing.T, readID string) *pendingFixture {
	t.Helper()
	logger, buf := newBufferLogger()
	m, err := newReadManager(filepath.Join(t.TempDir(), "reads"), time.Now, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.close(time.Second) })
	rm := &flakyRemover{fail: true}
	m.removeFile = rm.remove
	snap := filepath.Join(m.dir, readID)
	if err := os.WriteFile(snap, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	end := time.Now()
	m.entries[readID] = settledReadEntry(snap, end)
	return &pendingFixture{
		m: m, rm: rm, snap: snap, end: end,
		out:   buf.String,
		count: func(substr string) int { return strings.Count(buf.String(), substr) },
	}
}

func (f *pendingFixture) exists(t *testing.T) bool {
	t.Helper()
	_, err := os.Lstat(f.snap)
	if err == nil {
		return true
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return false
}

// sweepRemovals runs one sweep at now and returns how many removal attempts it
// made, so a test can tell a skipped retry from a retry that failed again.
func (f *pendingFixture) sweepRemovals(now time.Time) int {
	before := f.rm.calls
	f.m.sweep(now)
	return f.rm.calls - before
}

func (f *pendingFixture) wantRemovals(t *testing.T, step string, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: sweep made %d removal attempts, want %d", step, got, want)
	}
}

func TestReadSweepRetriesFailedRemoval(t *testing.T) {
	t.Parallel()
	f := newPendingFixture(t, "read-1")
	m := f.m
	first := f.end.Add(m.retention)
	f.wantRemovals(t, "initial failing sweep", f.sweepRemovals(first), 1)

	if !f.exists(t) {
		t.Fatal("snapshot was removed although the removal failed")
	}
	if got := m.pending["read-1"]; got == nil || got.path != f.snap {
		t.Fatalf("pending = %v, want the snapshot path", got)
	}
	if _, ok := m.entries["read-1"]; ok {
		t.Fatal("entry stayed after expiry")
	}
	// The read_id fails as expired while the removal is still pending.
	_, err := m.begin("read-1", filepath.Join(t.TempDir(), "src"))
	if detailOf(err).GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || !strings.Contains(err.Error(), "read expired") {
		t.Fatalf("begin = %v, want read expired", err)
	}

	// A sweep whose retry still fails keeps the path and logs no new warning.
	f.wantRemovals(t, "failing retry", f.sweepRemovals(first.Add(time.Second)), 1)
	if len(m.pending) != 1 || !f.exists(t) {
		t.Fatal("failed retry dropped the pending removal")
	}
	if n := f.count("remove read snapshot failed"); n != 1 {
		t.Fatalf("warning count = %d, want 1: %q", n, f.out())
	}

	// The next sweep after the failure cleared removes the file.
	f.rm.fail = false
	f.wantRemovals(t, "successful retry", f.sweepRemovals(first.Add(2*time.Second)), 1)
	if f.exists(t) {
		t.Fatal("snapshot was not removed by the retry")
	}
	if len(m.pending) != 0 {
		t.Fatalf("pending = %v, want empty", m.pending)
	}
	if _, expired := m.expired["read-1"]; !expired {
		t.Fatal("the expired memory of the read_id was lost")
	}
	if n := f.count("remove read snapshot failed"); n != 1 {
		t.Fatalf("warning count = %d, want 1: %q", n, f.out())
	}

	// A cleared removal is not retried again.
	f.wantRemovals(t, "sweep after the removal cleared", f.sweepRemovals(first.Add(3*time.Second)), 0)
	for _, secret := range []string{f.snap, m.dir} {
		if strings.Contains(f.out(), secret) {
			t.Fatalf("log leaks %q: %q", secret, f.out())
		}
	}
}

func TestReadSweepRetriesPastExpiredMemory(t *testing.T) {
	t.Parallel()
	f := newPendingFixture(t, "read-1")
	m := f.m
	first := f.end.Add(m.retention)
	f.wantRemovals(t, "initial failing sweep", f.sweepRemovals(first), 1)

	// The expired memory ends while the removal keeps failing.
	later := first.Add(ExpiredMemory)
	f.wantRemovals(t, "retry when the expired memory ends", f.sweepRemovals(later), 1)
	if _, ok := m.expired["read-1"]; ok {
		t.Fatal("the read_id stayed in the expired memory past ExpiredMemory")
	}
	if len(m.pending) != 1 || !f.exists(t) {
		t.Fatal("the pending removal ended with the expired memory")
	}
	f.wantRemovals(t, "retry past the expired memory", f.sweepRemovals(later.Add(time.Minute)), 1)
	if n := f.count("remove read snapshot failed"); n != 1 {
		t.Fatalf("warning count = %d, want 1: %q", n, f.out())
	}

	f.rm.fail = false
	f.wantRemovals(t, "successful retry", f.sweepRemovals(later.Add(2*time.Minute)), 1)
	if f.exists(t) || len(m.pending) != 0 {
		t.Fatalf("snapshot exists = %v, pending = %v after the failure cleared", f.exists(t), m.pending)
	}
}

func TestReadSweepAbsentFileClearsPending(t *testing.T) {
	t.Parallel()
	f := newPendingFixture(t, "read-1")
	m := f.m
	first := f.end.Add(m.retention)
	m.sweep(first)
	if len(m.pending) != 1 {
		t.Fatal("removal was not left pending")
	}

	// Somebody else removed the file; the retry sees ErrNotExist.
	f.rm.fail = false
	if err := os.Remove(f.snap); err != nil {
		t.Fatal(err)
	}
	m.sweep(first.Add(time.Second))
	if len(m.pending) != 0 {
		t.Fatalf("pending = %v, want empty", m.pending)
	}
	if n := f.count("remove read snapshot failed"); n != 1 {
		t.Fatalf("warning count = %d, want 1: %q", n, f.out())
	}
}

func TestReadSweepImmediateSuccessLeavesNothingPending(t *testing.T) {
	t.Parallel()
	f := newPendingFixture(t, "read-1")
	m := f.m
	f.rm.fail = false
	m.sweep(f.end.Add(m.retention))
	if f.exists(t) || len(m.pending) != 0 {
		t.Fatalf("snapshot exists = %v, pending = %v", f.exists(t), m.pending)
	}
	if strings.Contains(f.out(), "level=WARN") {
		t.Fatalf("unexpected warning: %q", f.out())
	}
}

func TestReadSweepPendingSkipsLiveEntries(t *testing.T) {
	t.Parallel()
	f := newPendingFixture(t, "read-1")
	m := f.m
	// An entry that is active, or whose snapshot is still being prepared, is
	// never removed, and a pending path of its read_id is not retried.
	f.rm.fail = false
	active := settledReadEntry(f.snap, f.end)
	active.open = 1
	m.entries["read-1"] = active
	m.pending["read-1"] = &readRemoval{path: f.snap, failed: true}
	preparing := filepath.Join(m.dir, "read-2")
	if err := os.WriteFile(preparing, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.entries["read-2"] = &readEntry{snapshot: preparing, ready: make(chan struct{}), lastEnd: f.end}

	m.sweep(f.end.Add(2 * m.retention))
	if f.rm.calls != 0 {
		t.Fatalf("remove was called %d times for live entries", f.rm.calls)
	}
	if !f.exists(t) {
		t.Fatal("the snapshot of an active read was removed")
	}
	if _, err := os.Lstat(preparing); err != nil {
		t.Fatalf("the snapshot being prepared was removed: %v", err)
	}
}

func TestReadBeginSettlesPendingRemovalFirst(t *testing.T) {
	t.Parallel()
	f := newPendingFixture(t, "read-1")
	m := f.m
	src := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(src, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := f.end.Add(m.retention)
	m.sweep(first)
	// Let the expired memory end while the removal keeps failing.
	m.sweep(first.Add(ExpiredMemory))
	if _, ok := m.expired["read-1"]; ok || len(m.pending) != 1 {
		t.Fatalf("expired = %v, pending = %v", m.expired, m.pending)
	}

	// The read_id is free again, but the old file still blocks its path.
	e, err := m.begin("read-1", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	if detailOf(e.err).GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("preparation error = %v, want unavailable", e.err)
	}
	m.end("read-1", e)
	if _, ok := m.entries["read-1"]; ok {
		t.Fatal("failed preparation kept the read entry")
	}
	if strings.Contains(e.err.Error(), f.snap) {
		t.Fatalf("error leaks the path: %v", e.err)
	}

	// Once the removal works, begin clears it and starts a new snapshot that
	// a later sweep retry does not delete.
	f.rm.fail = false
	e, err = m.begin("read-1", src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e.ready)
	if e.err != nil {
		t.Fatal(e.err)
	}
	m.end("read-1", e)
	if len(m.pending) != 0 {
		t.Fatalf("pending = %v, want empty", m.pending)
	}
	if !f.exists(t) {
		t.Fatal("the new snapshot is missing")
	}
	// The new entry ended just now, so a sweep at the current time keeps it.
	m.sweep(m.now())
	if !f.exists(t) {
		t.Fatal("a sweep removed the live snapshot of the new read")
	}
}

func TestReadKeepaliveAndCancelWhileRemovalPending(t *testing.T) {
	t.Parallel()
	h := newHarness(t, func(c *Config) { c.KeepaliveInterval = 20 * time.Millisecond })
	m := h.srv.reads
	src := filepath.Join(t.TempDir(), "source")
	const payload = "fresh snapshot"
	if err := os.WriteFile(src, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	req := readReq(t, src)
	id := req.GetReadId()
	snap := filepath.Join(m.dir, id)
	if err := os.WriteFile(snap, []byte("old snapshot"), 0o600); err != nil {
		t.Fatal(err)
	}
	gate, started, release := newReadPreparationGate(t)
	defer release()
	m.pending[id] = &readRemoval{path: snap, failed: true}
	m.removeFile = func(path string) error {
		gate()
		return os.Remove(path)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := h.open(ctx)
	defer s.s.CloseRequest()
	defer s.s.CloseResponse()
	s.send(1, req)
	waitStarted(t, started)
	if f := s.recv(); f.GetFileReadEvent().GetKeepalive() == nil {
		t.Fatalf("read while removal is blocked returned %v, want keepalive", f)
	}

	// A competing caller cannot bind the ID to a different path while
	// admission owns the old snapshot.
	competing := readReq(t, filepath.Join(t.TempDir(), "competing"))
	competing.ReadId = id
	if _, _, got := h.readAll(competing); got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("competing read returned %v, want unavailable", got)
	}
	cancel()
	_ = s.s.CloseResponse()
	h.waitReadCallsEnded(id)
	// The reservation remains with the worker after the stream ends.
	if _, _, got := h.readAll(competing); got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("competing read after cancellation returned %v, want unavailable", got)
	}
	release()
	m.wg.Wait()
	requireReadPayload(t, h, req, payload)
	t.Log("received a keepalive and canceled before releasing removal; competing reads stayed unavailable and retry read the fresh snapshot")
}

func TestReadPreparationRetriesFailedRemoval(t *testing.T) {
	t.Parallel()
	for _, retry := range []string{"sweep", "already-absent", "same-ID admission"} {
		t.Run(retry, func(t *testing.T) {
			h := newHarness(t, nil)
			m := h.srv.reads
			logger, logs := newBufferLogger()
			m.logger = logger
			m.forceCopy = true
			gate, started, releaseCopy := newReadPreparationGate(t)
			m.copyHook = gate

			path := filepath.Join(t.TempDir(), "private-source")
			if err := os.WriteFile(path, []byte("before"), 0o600); err != nil {
				t.Fatal(err)
			}
			req := readReq(t, path)
			id := req.GetReadId()
			snap := filepath.Join(m.dir, id)
			remover := &flakyRemover{fail: true}
			if runtime.GOOS != "windows" {
				m.removeFile = remover.remove
			}

			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			s := h.open(ctx)
			defer s.s.CloseRequest()
			s.send(1, req)
			waitStarted(t, started)
			waiter, err := m.begin(id, path)
			if err != nil {
				t.Fatal(err)
			}
			unblockRemoval := func() { remover.fail = false }
			if runtime.GOOS == "windows" {
				// A Windows os.Open handle denies delete sharing.
				locked, err := os.Open(snap)
				if err != nil {
					t.Fatal(err)
				}
				defer locked.Close()
				unblockRemoval = func() {
					if err := locked.Close(); err != nil {
						t.Fatal(err)
					}
				}
			}
			const updated = "after, longer"
			if err := os.WriteFile(path, []byte(updated), 0o600); err != nil {
				t.Fatal(err)
			}
			releaseCopy()

			const abortMessage = "read: file changed during the snapshot copy"
			if got := s.recv().GetError(); got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || got.GetMessage() != abortMessage {
				t.Fatalf("read returned %v, want the original preparation error", got)
			}
			waitClosed(t, waiter.ready)
			if got := detailOf(waiter.err); got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || got.GetMessage() != abortMessage {
				t.Fatalf("waiting caller got %v, want the original preparation error", got)
			}
			m.end(id, waiter)
			h.waitReadCallsEnded(id)
			if m.hasEntry(id) {
				t.Fatal("failed entry stayed after the last call ended")
			}

			m.sweep(h.clock.Now())
			if pending := m.pending[id]; pending == nil || pending.path != snap || !pending.failed {
				t.Fatalf("failed sweep lost the pending removal: %v", pending)
			}
			if _, err := os.Lstat(snap); err != nil {
				t.Fatalf("failed sweep lost the snapshot or pending removal: stat error %v, pending %v", err, m.pending)
			}
			if _, _, got := h.readAll(req); got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
				t.Fatalf("retry while removal fails returned %v, want unavailable", got)
			}
			h.waitReadCallsEnded(id)
			m.wg.Wait()
			if got := logs.String(); strings.Count(got, "remove read snapshot failed") != 1 ||
				strings.Contains(got, filepath.Base(m.dir)) || strings.Contains(got, filepath.Base(path)) ||
				strings.Contains(got, updated) || strings.Contains(got, "before") {
				t.Fatalf("want one warning and no paths or file contents in the logs, got %q", got)
			}

			m.copyHook = nil
			unblockRemoval()
			if retry == "already-absent" {
				if err := os.Remove(snap); err != nil {
					t.Fatal(err)
				}
			}
			if retry != "same-ID admission" {
				m.sweep(h.clock.Now())
				if _, err := os.Lstat(snap); !errors.Is(err, fs.ErrNotExist) || len(m.pending) != 0 {
					t.Fatalf("sweep did not clear the snapshot and pending removal: stat error %v, pending %v", err, m.pending)
				}
			}
			if data, size, got := h.readAll(req); got != nil || string(data) != updated || size != int64(len(updated)) {
				t.Fatalf("retry after cleanup returned %q, size %d, error %v", data, size, got)
			}
			h.waitReadCallsEnded(id)
			m.sweep(h.clock.Now())
			if data, err := os.ReadFile(snap); err != nil || string(data) != updated || len(m.pending) != 0 {
				t.Fatalf("new snapshot after sweep contains %q, error %v, pending %v", data, err, m.pending)
			}
		})
	}
}

func TestReadPreparationPreservesExistingDestination(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	m := h.srv.reads
	path := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(path, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := readReq(t, path)
	id := req.GetReadId()
	snap := filepath.Join(m.dir, id)
	if err := os.WriteFile(snap, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, got := h.readAll(req); got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INTERNAL {
		t.Fatalf("exclusive creation returned %v, want the original filesystem error", got)
	}
	h.waitReadCallsEnded(id)
	m.sweep(h.clock.Now())
	if data, err := os.ReadFile(snap); err != nil || string(data) != "existing" || len(m.pending) != 0 {
		t.Fatalf("preexisting destination contains %q, error %v, pending %v", data, err, m.pending)
	}
}

// TestReadBeginExpiresIdleReadWithoutSweep checks that begin applies the idle
// deadline itself, so a read that is idle past its retention time never
// resumes just because no sweep has run yet.
func TestReadBeginExpiresIdleReadWithoutSweep(t *testing.T) {
	t.Parallel()
	src := filepath.Join(t.TempDir(), "source")
	if err := os.WriteFile(src, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		idle    func(retention time.Duration) time.Duration
		expired bool
	}{
		{"just before the deadline", func(r time.Duration) time.Duration { return r - time.Nanosecond }, false},
		{"at the deadline", func(r time.Duration) time.Duration { return r }, true},
		{"after the deadline", func(r time.Duration) time.Duration { return r + time.Hour }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPendingFixture(t, "read-1")
			m := f.m
			f.rm.fail = false
			entry := m.entries["read-1"]
			entry.path = nativePath(src)
			clock := f.end.Add(tc.idle(m.retention))
			m.now = func() time.Time { return clock }

			e, err := m.begin("read-1", src)
			if !tc.expired {
				if err != nil {
					t.Fatal(err)
				}
				if e != entry || e.open != 1 {
					t.Fatalf("begin did not reuse the snapshot: entry = %p, open = %d", e, e.open)
				}
				if !f.exists(t) {
					t.Fatal("the snapshot of a retried read was removed")
				}
				return
			}
			if detailOf(err).GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
				t.Fatalf("begin error = %v, want not_found", err)
			}
			if _, ok := m.entries["read-1"]; ok {
				t.Fatal("the expired entry is still registered")
			}
			if _, ok := m.expired["read-1"]; !ok {
				t.Fatal("the expired read_id is not remembered")
			}
			if m.pending["read-1"] == nil {
				t.Fatal("the snapshot removal is not pending")
			}
			// A repeated call stays not_found and does not start a snapshot.
			if _, err := m.begin("read-1", src); detailOf(err).GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
				t.Fatalf("second begin error = %v, want not_found", err)
			}
			// The next sweep still removes the snapshot file.
			m.sweep(clock)
			if f.exists(t) || len(m.pending) != 0 {
				t.Fatalf("snapshot exists = %v, pending = %v", f.exists(t), m.pending)
			}
		})
	}
}

// TestReadBeginKeepsActiveAndPreparingReads checks that begin never expires a
// read with an open call or a snapshot that is still being prepared.
func TestReadBeginKeepsActiveAndPreparingReads(t *testing.T) {
	t.Parallel()
	f := newPendingFixture(t, "read-1")
	m := f.m
	src := filepath.Join(t.TempDir(), "source")
	active := m.entries["read-1"]
	active.path = nativePath(src)
	active.open = 1
	preparing := &readEntry{path: nativePath(src), snapshot: f.snap, ready: make(chan struct{}), lastEnd: f.end}
	m.entries["read-2"] = preparing
	clock := f.end.Add(10 * m.retention)
	m.now = func() time.Time { return clock }

	for id, want := range map[string]*readEntry{"read-1": active, "read-2": preparing} {
		e, err := m.begin(id, src)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		if e != want || e.open != 2 && id == "read-1" || e.open != 1 && id == "read-2" {
			t.Fatalf("%s: unexpected entry state, open = %d", id, e.open)
		}
	}
	if len(m.expired) != 0 {
		t.Fatalf("expired = %v, want empty", m.expired)
	}
}
