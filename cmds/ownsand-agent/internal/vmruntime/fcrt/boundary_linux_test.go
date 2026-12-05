// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	freezeExec = "exec fsfreeze --freeze /"
	thawExec   = "exec fsfreeze --unfreeze /"
	pausedAPI  = `api PATCH /vm {"state":"Paused"}`
	resumedAPI = `api PATCH /vm {"state":"Resumed"}`
)

// guestFS models the write path of a guest with a page cache. A write
// completes into the cache at once unless the file system is frozen, in
// which case it waits for the thaw. The disk image on the host holds only
// committed writes, and `sync` and a freeze commit the cache.
type guestFS struct {
	mu        sync.Mutex
	cond      *sync.Cond
	cache     []string
	disk      []string
	completed []string
	frozen    bool
	diskPath  string
	// atPause records the writes that had completed when the fake Firecracker
	// received the pause request, and the disk at that moment.
	pauseSeen       bool
	completedAtStop []string
	diskAtStop      []string
	// lateDone closes when the write that races the flush completes.
	lateDone chan struct{}
}

func newGuestFS(diskPath string) *guestFS {
	g := &guestFS{diskPath: diskPath, lateDone: make(chan struct{})}
	g.cond = sync.NewCond(&g.mu)
	return g
}

// write returns once the write completed, which a frozen file system delays.
func (g *guestFS) write(s string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for g.frozen {
		g.cond.Wait()
	}
	g.cache = append(g.cache, s)
	g.completed = append(g.completed, s)
}

func (g *guestFS) commitLocked() {
	g.disk = append(g.disk, g.cache...)
	g.cache = nil
	// The host disk image changes with every commit.
	_ = os.WriteFile(g.diskPath, []byte(strings.Join(g.disk, ",")), 0o600)
}

// raceWrite starts a write after the flush began, as a guest process does at
// any time, and gives it time to complete when nothing blocks it.
func (g *guestFS) raceWrite() {
	go func() {
		g.write("late")
		close(g.lateDone)
	}()
	select {
	case <-g.lateDone:
	case <-time.After(100 * time.Millisecond):
	}
}

// exec handles the guest commands of the pause rules.
func (g *guestFS) exec(command string) *ownsandv1.ExecExited {
	switch command {
	case "sync":
		g.mu.Lock()
		g.commitLocked()
		g.mu.Unlock()
		g.raceWrite()
	case strings.Join([]string{"fsfreeze", "--freeze", "/"}, " "):
		g.mu.Lock()
		g.commitLocked()
		g.frozen = true
		g.mu.Unlock()
		g.raceWrite()
	case strings.Join([]string{"fsfreeze", "--unfreeze", "/"}, " "):
		g.mu.Lock()
		g.frozen = false
		g.cond.Broadcast()
		g.mu.Unlock()
	}
	return nil
}

// api marks the instant of the vCPU pause.
func (g *guestFS) api(w http.ResponseWriter, _ *http.Request, body string) {
	if strings.Contains(body, `"Paused"`) {
		g.mu.Lock()
		g.pauseSeen = true
		g.completedAtStop = slices.Clone(g.completed)
		g.diskAtStop = slices.Clone(g.disk)
		g.mu.Unlock()
	}
	w.WriteHeader(http.StatusNoContent)
}

// newGuestFSVM returns a disk-only VM with a modelled guest file system.
func newGuestFSVM(t *testing.T, id string) (*Runtime, *vm, *guestFS, *recorder) {
	t.Helper()
	r := newFlushCheckedRuntime(t)
	rec := &recorder{}
	v := startFakeVM(t, r, id, rec)
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	g := newGuestFS(filepath.Join(v.dir, diskFile))
	rec.handleExec = g.exec
	rec.handleAPI = g.api
	return r, v, g, rec
}

// requireDurableCapture checks the ordering rule: the captured disk holds
// every write that completed before the vCPU pause, and the write that
// raced the flush neither completed before the pause nor reached the disk
// until the thaw let it.
func requireDurableCapture(t *testing.T, g *guestFS, snapDir string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(snapDir, snapDisk))
	if err != nil {
		t.Fatal(err)
	}
	captured := strings.Split(string(b), ",")
	g.mu.Lock()
	completed := slices.Clone(g.completedAtStop)
	g.mu.Unlock()
	for _, w := range completed {
		if !slices.Contains(captured, w) {
			t.Errorf("the capture %q misses the write %q that completed before the pause (completed: %q)", captured, w, completed)
		}
	}
	if slices.Contains(completed, "late") {
		t.Errorf("the write that raced the flush completed before the pause, so the guest was not quiesced: %q", completed)
	}
}

// requireLateWriteAfterResume checks that the write blocked by the freeze
// completes once the source resumed and the guest was thawed.
func requireLateWriteAfterResume(t *testing.T, g *guestFS) {
	t.Helper()
	select {
	case <-g.lateDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the source cannot write after the resume: the blocked write never completed")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.frozen {
		t.Error("the guest stays frozen after the resume")
	}
}

// A snapshot of a running disk-only sandbox keeps the disk quiesced from the
// final flush through the vCPU pause and the copy, and the source writes
// again after its resume.
func TestSnapshotTemporaryPauseQuiescesDiskUntilResume(t *testing.T) {
	r, v, g, rec := newGuestFSVM(t, "ordering-snapshot")
	g.write("before")
	snapDir := filepath.Join(t.TempDir(), "snap")
	if _, err := r.Snapshot(context.Background(), v, snapDir); err != nil {
		t.Fatal(err)
	}
	requireDurableCapture(t, g, snapDir)
	requireLateWriteAfterResume(t, g)
	if got, want := rec.list(), []string{freezeExec, pausedAPI, resumedAPI, thawExec}; !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q", got, want)
	}
	if v.isFrozen() {
		t.Error("the runtime still marks the guest as frozen after the snapshot")
	}
}

// An explicit pause keeps the disk quiesced until the resume, so a later
// disk-only snapshot of the paused sandbox holds every completed write.
func TestExplicitPauseQuiescesDiskUntilResume(t *testing.T) {
	r, v, g, rec := newGuestFSVM(t, "ordering-pause")
	g.write("before")
	ctx := context.Background()
	if err := r.Pause(ctx, v); err != nil {
		t.Fatal(err)
	}
	snapDir := filepath.Join(t.TempDir(), "snap")
	if _, err := r.Snapshot(ctx, v, snapDir); err != nil {
		t.Fatal(err)
	}
	requireDurableCapture(t, g, snapDir)
	// The paused guest stays frozen: the write is still blocked.
	select {
	case <-g.lateDone:
		t.Fatal("a write completed while the paused sandbox was quiesced")
	case <-time.After(50 * time.Millisecond):
	}
	if err := r.Resume(ctx, v); err != nil {
		t.Fatal(err)
	}
	requireLateWriteAfterResume(t, g)
	if got, want := rec.list(), []string{freezeExec, pausedAPI, resumedAPI, thawExec}; !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q", got, want)
	}
}

// Sanity check of the fixture: with the old flush-only rule the raced write
// completes before the pause and the capture misses it.
func TestOrderingFixtureDetectsFlushOnlyPause(t *testing.T) {
	r, v, g, _ := newGuestFSVM(t, "ordering-flush-only")
	// A NONE sandbox keeps the flush-only rule (its memory holds the cache).
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_NONE
	g.write("before")
	if err := r.Pause(context.Background(), v); err != nil {
		t.Fatal(err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if !slices.Contains(g.completedAtStop, "late") || slices.Contains(g.diskAtStop, "late") {
		t.Fatalf("the fixture did not show the window: completed %q, disk %q", g.completedAtStop, g.diskAtStop)
	}
}

func exitCode(code int64) *ownsandv1.ExecExited {
	return &ownsandv1.ExecExited{Status: &ownsandv1.ExecExited_ExitCode{ExitCode: code}}
}

// failExec makes the guest answer the commands with a nonzero exit.
func failExec(commands ...string) func(string) *ownsandv1.ExecExited {
	return func(command string) *ownsandv1.ExecExited {
		if slices.Contains(commands, command) {
			return exitCode(1)
		}
		return nil
	}
}

const (
	freezeCommand = "fsfreeze --freeze /"
	thawCommand   = "fsfreeze --unfreeze /"
)

func newFailureVM(t *testing.T, id string, rec *recorder) (*Runtime, *vm, *captureHandler) {
	t.Helper()
	r, h := newCapturingRuntime(t)
	v := startFakeVM(t, r, id, rec)
	v.network = ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND
	if err := os.WriteFile(filepath.Join(v.dir, diskFile), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	return r, v, h
}

// A snapshot of a running disk-only sandbox whose freeze fails sends no pause
// and records no snapshot, and the guest keeps running unfrozen.
func TestSnapshotFreezeFailureFailsWithoutPause(t *testing.T) {
	rec := &recorder{handleExec: failExec(freezeCommand)}
	r, v, _ := newFailureVM(t, "freeze-fails", rec)
	snapDir := filepath.Join(t.TempDir(), "snap")
	info, err := r.Snapshot(context.Background(), v, snapDir)
	if !errors.Is(err, vmruntime.ErrNoDurableBoundary) {
		t.Fatalf("snapshot error %v, want vmruntime.ErrNoDurableBoundary", err)
	}
	if info.SizeBytes != 0 || info.HasMemoryState || info.SourceStateUncertain {
		t.Fatalf("snapshot info %+v, want none", info)
	}
	if _, statErr := os.Stat(filepath.Join(snapDir, snapDisk)); statErr == nil {
		t.Error("a disk was captured without a durable boundary")
	}
	// The failed freeze gets a thaw (the freeze may have applied), then the
	// best-effort flush; the VM is never paused.
	want := []string{freezeExec, thawExec, "exec sync"}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q", got, want)
	}
	if v.isPaused() || v.isFrozen() {
		t.Errorf("paused %v, frozen %v, want a running unfrozen source", v.isPaused(), v.isFrozen())
	}
}

// An explicit pause whose freeze fails still pauses (as the pause command
// does without a flush), but the pause has no durable boundary: a disk-only
// snapshot of the paused sandbox fails until a resume and a new pause.
func TestPauseWithoutBoundaryCannotSnapshotDiskOnly(t *testing.T) {
	var failFreeze atomic.Bool
	failFreeze.Store(true)
	rec := &recorder{}
	rec.handleExec = func(command string) *ownsandv1.ExecExited {
		if failFreeze.Load() && command == freezeCommand {
			return exitCode(1)
		}
		return nil
	}
	r, v, h := newFailureVM(t, "pause-no-boundary", rec)
	ctx := context.Background()
	if err := r.Pause(ctx, v); err != nil {
		t.Fatal(err)
	}
	if n := h.count(slog.LevelWarn, guestFreezeFailedMessage); n != 1 {
		t.Fatalf("%d %q warnings, want 1", n, guestFreezeFailedMessage)
	}
	if !v.isPaused() || v.isFrozen() {
		t.Fatalf("paused %v frozen %v, want a paused sandbox without a freeze", v.isPaused(), v.isFrozen())
	}
	before := len(rec.list())
	snapDir := filepath.Join(t.TempDir(), "snap")
	if _, err := r.Snapshot(ctx, v, snapDir); !errors.Is(err, vmruntime.ErrNoDurableBoundary) {
		t.Fatalf("snapshot of the unbounded pause: %v, want vmruntime.ErrNoDurableBoundary", err)
	}
	if _, statErr := os.Stat(filepath.Join(snapDir, snapDisk)); statErr == nil {
		t.Error("a disk was captured without a durable boundary")
	}
	if got := rec.list(); len(got) != before {
		t.Fatalf("the refused snapshot changed the VM: %q", got[before:])
	}

	// A resume and a pause that freezes restore the guarantee.
	failFreeze.Store(false)
	if err := r.Resume(ctx, v); err != nil {
		t.Fatal(err)
	}
	if err := r.Pause(ctx, v); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot(ctx, v, snapDir); err != nil {
		t.Fatalf("snapshot after a bounded pause: %v", err)
	}
}

// A pause that Firecracker rejects thaws the guest, so the source keeps
// writing.
func TestPauseRejectedThawsGuest(t *testing.T) {
	rec := &recorder{}
	rec.handleAPI = func(w http.ResponseWriter, _ *http.Request, body string) {
		if strings.Contains(body, `"Paused"`) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"fault_message":"pause rejected"}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
	r, v, _ := newFailureVM(t, "pause-rejected", rec)
	if err := r.Pause(context.Background(), v); err == nil {
		t.Fatal("pause succeeded, want the rejection")
	}
	want := []string{freezeExec, pausedAPI, thawExec}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q", got, want)
	}
	if v.isPaused() || v.isFrozen() {
		t.Errorf("paused %v, frozen %v, want a running unfrozen source", v.isPaused(), v.isFrozen())
	}

	// The same for the temporary pause of a snapshot.
	rec2 := &recorder{handleAPI: rec.handleAPI}
	r2, v2, _ := newFailureVM(t, "snapshot-pause-rejected", rec2)
	if _, err := r2.Snapshot(context.Background(), v2, filepath.Join(t.TempDir(), "snap")); err == nil {
		t.Fatal("snapshot succeeded, want the pause rejection")
	}
	if got := rec2.list(); !slices.Equal(got, want) {
		t.Fatalf("snapshot events %q, want %q", got, want)
	}
	if v2.isFrozen() {
		t.Error("the snapshot left the guest frozen after a rejected pause")
	}
}

// A failed thaw after a resume leaves the vCPUs running and the guest frozen:
// the command fails, the next resume retries only the thaw, and the guest
// writes again.
func TestResumeThawFailureIsRetried(t *testing.T) {
	var failThaw atomic.Bool
	failThaw.Store(true)
	rec := &recorder{}
	rec.handleExec = func(command string) *ownsandv1.ExecExited {
		if failThaw.Load() && command == thawCommand {
			return exitCode(1)
		}
		return nil
	}
	r, v, _ := newFailureVM(t, "thaw-fails", rec)
	ctx := context.Background()
	if err := r.Pause(ctx, v); err != nil {
		t.Fatal(err)
	}
	if err := r.Resume(ctx, v); err == nil {
		t.Fatal("resume succeeded although the thaw failed")
	}
	if v.isPaused() || !v.isFrozen() {
		t.Fatalf("paused %v, frozen %v, want running vCPUs and a thaw still owed", v.isPaused(), v.isFrozen())
	}
	want := []string{freezeExec, pausedAPI, resumedAPI, thawExec, thawExec, thawExec}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q", got, want)
	}

	failThaw.Store(false)
	before := len(rec.list())
	if err := r.Resume(ctx, v); err != nil {
		t.Fatalf("retried resume: %v", err)
	}
	if got, want := rec.list()[before:], []string{thawExec}; !slices.Equal(got, want) {
		t.Fatalf("retried resume events %q, want only the thaw %q", got, want)
	}
	if v.isFrozen() {
		t.Error("the retried resume left the guest frozen")
	}
}

// A snapshot whose thaw fails after the resume fails without a snapshot and
// reports an uncertain source, which the manager clears with its next pause or
// resume.
func TestSnapshotThawFailureFailsSnapshot(t *testing.T) {
	rec := &recorder{handleExec: failExec(thawCommand)}
	r, v, _ := newFailureVM(t, "snapshot-thaw-fails", rec)
	info, err := r.Snapshot(context.Background(), v, filepath.Join(t.TempDir(), "snap"))
	if err == nil || !strings.Contains(err.Error(), "thaw after snapshot") {
		t.Fatalf("snapshot error %v, want the thaw failure", err)
	}
	if !info.SourceStateUncertain || info.SizeBytes != 0 {
		t.Fatalf("snapshot info %+v, want an uncertain source and no size", info)
	}
	if !v.isFrozen() || v.isPaused() {
		t.Errorf("frozen %v, paused %v, want a running source with a thaw owed", v.isFrozen(), v.isPaused())
	}
}

// A snapshot whose resume is rejected keeps the freeze: the paused source has
// its durable boundary, so a later snapshot of it succeeds, and its resume
// releases the freeze.
func TestSnapshotResumeFailureKeepsBoundaryUntilResume(t *testing.T) {
	rec := &recorder{rejectResume: true}
	r, v, _ := newFailureVM(t, "resume-fails", rec)
	ctx := context.Background()
	if _, err := r.Snapshot(ctx, v, filepath.Join(t.TempDir(), "snap")); err == nil {
		t.Fatal("snapshot succeeded although the resume failed")
	}
	if !v.isPaused() || !v.isFrozen() {
		t.Fatalf("paused %v, frozen %v, want a paused source that keeps its boundary", v.isPaused(), v.isFrozen())
	}
	if _, err := r.Snapshot(ctx, v, filepath.Join(t.TempDir(), "snap2")); err != nil {
		t.Fatalf("snapshot of the paused source with a boundary: %v", err)
	}
	rec.setRejectResume(false)
	if err := r.Resume(ctx, v); err != nil {
		t.Fatal(err)
	}
	if v.isFrozen() || v.isPaused() {
		t.Errorf("frozen %v, paused %v after the resume, want neither", v.isFrozen(), v.isPaused())
	}
	if got := rec.list(); got[len(got)-1] != thawExec {
		t.Errorf("the resume did not end with the thaw: %q", got)
	}
}

// A canceled snapshot context still releases the guest: the thaw ignores the
// cancellation of the command.
func TestSnapshotCancelAfterFreezeThawsGuest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &recorder{}
	rec.handleExec = func(command string) *ownsandv1.ExecExited {
		if command == freezeCommand {
			// The channel context ends after the guest froze, before the pause.
			cancel()
		}
		return nil
	}
	r, v, _ := newFailureVM(t, "cancel-after-freeze", rec)
	if _, err := r.Snapshot(ctx, v, filepath.Join(t.TempDir(), "snap")); !errors.Is(err, context.Canceled) {
		t.Fatalf("snapshot error %v, want context.Canceled", err)
	}
	want := []string{freezeExec, thawExec}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q (no pause request after the cancellation)", got, want)
	}
	if v.isFrozen() || v.isPaused() {
		t.Errorf("frozen %v, paused %v, want a running unfrozen source", v.isFrozen(), v.isPaused())
	}
}
