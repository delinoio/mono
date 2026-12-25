// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// dismountRecorder is a mountedISO.run that records its calls and returns the
// scripted results in order, then nil.
type dismountRecorder struct {
	results []error
	ctxErrs []error
	env     [][]string
}

func (d *dismountRecorder) run(ctx context.Context, script string, env ...string) ([]byte, error) {
	i := len(d.ctxErrs)
	d.ctxErrs = append(d.ctxErrs, ctx.Err())
	d.env = append(d.env, env)
	if !strings.Contains(script, "Dismount-DiskImage") {
		return nil, errors.New("unexpected script")
	}
	if i < len(d.results) {
		return nil, d.results[i]
	}
	return nil, nil
}

// The build dismounts once after the image is applied with the build context
// and defers a second dismount with a background context.
func TestMountedISOFailedExplicitDismountIsRetriedByDeferred(t *testing.T) {
	rec := &dismountRecorder{results: []error{errors.New("detach failed")}}
	m := &mountedISO{path: `C:\iso\win.iso`, ours: true, run: rec.run}
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	m.release(canceled, logger) // the explicit dismount, which fails
	if !m.ours {
		t.Fatal("ours was cleared by a failed dismount")
	}
	if !strings.Contains(buf.String(), "dismount the ISO failed") {
		t.Errorf("the failure was not logged: %q", buf.String())
	}
	m.finish(logger) // the deferred dismount
	if len(rec.ctxErrs) != 2 {
		t.Fatalf("the runner ran %d times, want 2", len(rec.ctxErrs))
	}
	if !errors.Is(rec.ctxErrs[0], context.Canceled) {
		t.Errorf("the explicit dismount did not use the canceled build context: %v", rec.ctxErrs[0])
	}
	if rec.ctxErrs[1] != nil {
		t.Errorf("the deferred dismount ran with a canceled context: %v", rec.ctxErrs[1])
	}
	if m.ours {
		t.Error("ours stayed set after the dismount succeeded")
	}
	if got := rec.env[1]; len(got) != 1 || got[0] != `OWNSAND_ISO=C:\iso\win.iso` {
		t.Errorf("env = %v", got)
	}
	m.release(context.Background(), logger)
	if len(rec.ctxErrs) != 2 {
		t.Errorf("a dismount after success ran the runner again (%d calls)", len(rec.ctxErrs))
	}
}

func TestMountedISOSuccessfulExplicitDismountLeavesDeferredIdle(t *testing.T) {
	rec := &dismountRecorder{}
	m := &mountedISO{path: "x.iso", ours: true, run: rec.run}
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	m.release(context.Background(), logger)
	m.finish(logger) // deferred
	if len(rec.ctxErrs) != 1 {
		t.Errorf("the runner ran %d times, want 1", len(rec.ctxErrs))
	}
	if m.ours || buf.Len() != 0 {
		t.Errorf("ours = %v, log = %q", m.ours, buf.String())
	}
}

func TestMountedISOCanceledDismountKeepsOurs(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	m := &mountedISO{path: "x.iso", ours: true}
	var calls int
	m.run = func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		calls++
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if err := m.dismount(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("dismount = %v, want context.Canceled", err)
	}
	if !m.ours {
		t.Fatal("a canceled dismount cleared ours")
	}
	if err := m.dismount(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || m.ours {
		t.Errorf("calls = %d, ours = %v", calls, m.ours)
	}
}

func TestMountedISONotOursMakesNoCall(t *testing.T) {
	m := &mountedISO{path: "x.iso", run: func(context.Context, string, ...string) ([]byte, error) {
		t.Error("dismount of an ISO the build did not attach ran a command")
		return nil, nil
	}}
	if err := m.dismount(context.Background()); err != nil {
		t.Fatal(err)
	}
	m.release(context.Background(), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
}

// fakeISOHost is an isoRunner that models the attach state of one ISO and
// records the steps. Each step can fail through its field; failMountAfter
// makes the mount step attach the image and still fail.
type fakeISOHost struct {
	attached bool
	steps    []string
	ctxErrs  map[string][]error

	queryErr, mountErr, volumeErr, dismountErr error
	mountAttachesOnError                       bool
	queryErrAfterMount                         error
	// lateAttachAt is the read of the attach state after the mount step, from
	// 1, at which a mount that failed completes; 0 never completes it.
	lateAttachAt, queriesAfterMount int
	volumeOut                       string
	onVolume                        func() // runs inside the volume step
}

func (f *fakeISOHost) run(ctx context.Context, script string, _ ...string) ([]byte, error) {
	var step string
	switch script {
	case isoQueryScript:
		step = "query"
	case isoMountScript:
		step = "mount"
	case isoVolumeScript:
		step = "volume"
	case isoDismountScript:
		step = "dismount"
	default:
		return nil, errors.New("unexpected script")
	}
	if f.ctxErrs == nil {
		f.ctxErrs = map[string][]error{}
	}
	f.ctxErrs[step] = append(f.ctxErrs[step], ctx.Err())
	f.steps = append(f.steps, step)
	switch step {
	case "query":
		mounted := false
		for _, s := range f.steps[:len(f.steps)-1] {
			mounted = mounted || s == "mount"
		}
		if mounted {
			f.queriesAfterMount++
			if f.queriesAfterMount == f.lateAttachAt {
				f.attached = true
			}
		}
		if mounted && f.queryErrAfterMount != nil {
			return nil, f.queryErrAfterMount
		}
		if f.queryErr != nil {
			return nil, f.queryErr
		}
		if f.attached {
			return []byte(`{"attached":true}`), nil
		}
		return []byte(`{"attached":false}`), nil
	case "mount":
		if f.mountErr != nil {
			f.attached = f.mountAttachesOnError
			return nil, f.mountErr
		}
		f.attached = true
		return nil, nil
	case "volume":
		if f.onVolume != nil {
			f.onVolume()
		}
		// Like the real step, which the build context cancels, fail with
		// the error of the context this step received.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if f.volumeErr != nil {
			return nil, f.volumeErr
		}
		out := f.volumeOut
		if out == "" {
			out = `{"letter":"E"}`
		}
		return []byte(out), nil
	default:
		if f.dismountErr != nil {
			return nil, f.dismountErr
		}
		f.attached = false
		return nil, nil
	}
}

func (f *fakeISOHost) count(step string) int {
	n := 0
	for _, s := range f.steps {
		if s == step {
			n++
		}
	}
	return n
}

func TestMountISOAttachesAndDismountsOnce(t *testing.T) {
	f := &fakeISOHost{}
	m, err := mountFixtureISO(t, `C:\iso\a.iso`, f.run, isoFixtureMountTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if m.Root != `E:\` || !m.ours {
		t.Fatalf("Root = %q, ours = %v", m.Root, m.ours)
	}
	if got := strings.Join(f.steps, ","); got != "query,mount,volume" {
		t.Fatalf("steps = %s", got)
	}
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	m.release(context.Background(), logger)
	m.release(context.Background(), logger)
	if f.count("dismount") != 1 || f.attached {
		t.Errorf("dismounts = %d, attached = %v", f.count("dismount"), f.attached)
	}
}

func TestMountISOKeepsAnISOAttachedBeforeTheBuild(t *testing.T) {
	f := &fakeISOHost{attached: true}
	m, err := mountFixtureISO(t, `C:\iso\b.iso`, f.run, isoFixtureMountTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if m.ours || f.count("mount") != 0 {
		t.Fatalf("ours = %v, mounts = %d", m.ours, f.count("mount"))
	}
	m.release(context.Background(), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	if f.count("dismount") != 0 || !f.attached {
		t.Errorf("a pre-attached ISO was dismounted (dismounts = %d)", f.count("dismount"))
	}
}

func TestMountISOPreAttachedStaysAttachedAfterFailedDiscovery(t *testing.T) {
	f := &fakeISOHost{attached: true, volumeErr: errors.New("Get-Volume failed")}
	_, err := mountTestISO(context.Background(), `C:\iso\c.iso`, f.run)
	if err == nil || !strings.Contains(err.Error(), "Get-Volume failed") {
		t.Fatalf("err = %v", err)
	}
	if f.count("dismount") != 0 || !f.attached {
		t.Errorf("a pre-attached ISO was dismounted after a failure")
	}
}

func TestMountISODiscoveryFailuresDismount(t *testing.T) {
	volumeErr := errors.New("Get-Volume failed")
	for _, tc := range []struct {
		name string
		host *fakeISOHost
		want string
	}{
		{"volume error", &fakeISOHost{volumeErr: volumeErr}, "Get-Volume failed"},
		{"malformed JSON", &fakeISOHost{volumeOut: "not json"}, "unexpected output"},
		{"no drive letter", &fakeISOHost{volumeOut: `{"letter":""}`}, "no drive letter"},
		{"bad drive letter", &fakeISOHost{volumeOut: `{"letter":"1"}`}, "no drive letter"},
		{"long drive letter", &fakeISOHost{volumeOut: `{"letter":"EF"}`}, "no drive letter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := mountTestISO(context.Background(), `C:\iso\d.iso`, tc.host.run)
			if m != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("m = %v, err = %v", m, err)
			}
			if tc.host.count("dismount") != 1 || tc.host.attached {
				t.Errorf("dismounts = %d, attached = %v", tc.host.count("dismount"), tc.host.attached)
			}
		})
	}
}

func TestMountISOCanceledDiscoveryDismountsOnAFreshContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Only the context the discovery receives is canceled; the fake reports
	// the cancellation itself, so discovery on a detached context succeeds.
	f := &fakeISOHost{onVolume: cancel}
	_, err := mountTestISO(ctx, `C:\iso\e.iso`, f.run)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if got := f.ctxErrs["volume"][0]; got != nil {
		t.Errorf("the discovery started on a canceled context: %v", got)
	}
	if f.count("volume") != 1 {
		t.Errorf("volume steps = %d, want 1", f.count("volume"))
	}
	if f.count("dismount") != 1 || f.attached {
		t.Fatalf("dismounts = %d, attached = %v", f.count("dismount"), f.attached)
	}
	if got := f.ctxErrs["dismount"][0]; got != nil {
		t.Errorf("the cleanup ran on a canceled context: %v", got)
	}
}

func TestMountISOCleanupFailureIsJoinedWithThePrimaryError(t *testing.T) {
	primary := errors.New("Get-Volume failed")
	cleanup := errors.New("detach failed")
	f := &fakeISOHost{volumeErr: primary, dismountErr: cleanup}
	_, err := mountTestISO(context.Background(), `C:\iso\f.iso`, f.run)
	if !errors.Is(err, primary) || !errors.Is(err, cleanup) {
		t.Fatalf("err = %v, want both the primary and the cleanup error", err)
	}
}

func TestMountISOCanceledDuringQuerySkipsTheMount(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fakeISOHost{}
	run := func(c context.Context, script string, env ...string) ([]byte, error) {
		if script == isoQueryScript {
			cancel()
		}
		return f.run(c, script, env...)
	}
	m, err := mountTestISO(ctx, `C:\iso\g.iso`, run)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if m != nil {
		t.Fatal("a canceled build received an attachment")
	}
	if got := strings.Join(f.steps, ","); got != "query" {
		t.Errorf("steps = %q, want only the query", got)
	}
}

func TestMountISOMountRunsDetachedFromCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &fakeISOHost{}
	var mountCtxErr error
	run := func(c context.Context, script string, env ...string) ([]byte, error) {
		out, err := f.run(c, script, env...)
		if script == isoMountScript {
			cancel() // the build is canceled after the mount has started
			// Read the error after the cancellation: a mount context that
			// is derived from the build context is canceled only now.
			mountCtxErr = c.Err()
		}
		return out, err
	}
	m, err := mountTestISO(ctx, `C:\iso\g.iso`, run)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if m != nil {
		t.Fatal("a canceled build received an attachment")
	}
	if mountCtxErr != nil {
		t.Errorf("the build cancellation reached the running mount: %v", mountCtxErr)
	}
	// The discovery sees the cancellation, and the build detaches the ISO
	// once on a fresh context.
	if f.count("dismount") != 1 || f.attached {
		t.Fatalf("dismounts = %d, attached = %v", f.count("dismount"), f.attached)
	}
	if got := f.ctxErrs["dismount"][0]; got != nil {
		t.Errorf("the cleanup ran on a canceled context: %v", got)
	}
}

func TestMountISOAmbiguousMountFailureIsReconciled(t *testing.T) {
	mountErr := errors.New("timed out")
	t.Run("attached despite the error", func(t *testing.T) {
		f := &fakeISOHost{mountErr: mountErr, mountAttachesOnError: true}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		_, err := mountTestISO(ctx, `C:\iso\h.iso`, f.run)
		if !errors.Is(err, mountErr) {
			t.Fatalf("err = %v", err)
		}
		if f.count("query") != 2 || f.count("dismount") != 1 || f.attached {
			t.Errorf("queries = %d, dismounts = %d, attached = %v", f.count("query"), f.count("dismount"), f.attached)
		}
	})
	t.Run("still detached", func(t *testing.T) {
		f := &fakeISOHost{mountErr: mountErr}
		_, err := mountTestISO(context.Background(), `C:\iso\i.iso`, f.run)
		if !errors.Is(err, mountErr) {
			t.Fatalf("err = %v", err)
		}
		if f.count("dismount") != 0 {
			t.Errorf("a detached ISO was dismounted")
		}
	})
	t.Run("state unknown", func(t *testing.T) {
		f := &fakeISOHost{mountErr: mountErr, mountAttachesOnError: true, queryErrAfterMount: errors.New("query failed")}
		_, err := mountTestISO(context.Background(), `C:\iso\j.iso`, f.run)
		if !errors.Is(err, mountErr) {
			t.Fatalf("err = %v", err)
		}
		if f.count("dismount") != 1 {
			t.Errorf("dismounts = %d, want 1: the attach state is unknown, so the build detaches", f.count("dismount"))
		}
	})
	t.Run("reconcile runs on a fresh context", func(t *testing.T) {
		f := &fakeISOHost{mountErr: mountErr, mountAttachesOnError: true}
		ctx, cancel := context.WithCancel(context.Background())
		f2 := f.run
		wrapped := func(c context.Context, script string, env ...string) ([]byte, error) {
			if script == isoMountScript {
				cancel() // the build is canceled while the mount command runs
			}
			return f2(c, script, env...)
		}
		_, err := mountTestISO(ctx, `C:\iso\k.iso`, wrapped)
		if !errors.Is(err, mountErr) {
			t.Fatalf("err = %v", err)
		}
		if got := f.ctxErrs["query"][1]; got != nil {
			t.Errorf("the re-query ran on a canceled context: %v", got)
		}
		if got := f.ctxErrs["dismount"][0]; got != nil {
			t.Errorf("the cleanup ran on a canceled context: %v", got)
		}
	})
}

// mountExit is the failure of a mount command that ended with an exit code.
type mountExit int

func (e mountExit) Error() string { return "exit status " + strconv.Itoa(int(e)) }

func (e mountExit) ExitCode() int { return int(e) }

// mountSettlingISO mounts path with a watch of the attach state after a mount
// that ended without a result.
func mountSettlingISO(t *testing.T, path string, run isoRunner, watch time.Duration) error {
	t.Helper()
	settle := isoSettle{timeout: watch, interval: time.Millisecond, logger: lockTestLogger()}
	m, err := mountISOWith(context.Background(), path, run, lockTestISO, settle)
	if m != nil {
		t.Cleanup(func() { m.finish(lockTestLogger()) })
		t.Fatal("a failed mount returned an attachment")
	}
	assertISOPathUnlocked(t, path)
	return err
}

func TestMountISOLateAttachAfterAnUnreportedMountFailureIsDetached(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mountErr error
		queryErr error
	}{
		{"timed out", context.DeadlineExceeded, nil},
		{"killed", mountExit(1), nil},
		{"unreadable state", context.DeadlineExceeded, errors.New("query failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeISOHost{mountErr: tc.mountErr, lateAttachAt: 3, queryErrAfterMount: tc.queryErr}
			// A watch with an unreadable state ends by its duration; a
			// readable one ends when the late attach shows.
			watch := time.Minute
			if tc.queryErr != nil {
				watch = 50 * time.Millisecond
			}
			err := mountSettlingISO(t, `C:\iso\late.iso`, f.run, watch)
			if !errors.Is(err, tc.mountErr) {
				t.Fatalf("err = %v, want %v", err, tc.mountErr)
			}
			if f.queriesAfterMount < 3 || f.count("dismount") != 1 || f.attached {
				t.Errorf("queries after mount = %d, dismounts = %d, attached = %v", f.queriesAfterMount, f.count("dismount"), f.attached)
			}
		})
	}
}

func TestMountISOLateAttachCleanupFailureIsJoinedWithTheMountError(t *testing.T) {
	cleanup := errors.New("detach failed")
	f := &fakeISOHost{mountErr: context.DeadlineExceeded, lateAttachAt: 2, dismountErr: cleanup}
	err := mountSettlingISO(t, `C:\iso\late-cleanup.iso`, f.run, time.Minute)
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, cleanup) {
		t.Fatalf("err = %v, want both the mount and the cleanup error", err)
	}
}

func TestMountISOReportsAnISOThatStaysDetachedThroughTheWatch(t *testing.T) {
	f := &fakeISOHost{mountErr: context.DeadlineExceeded}
	path := `C:\iso\never-attached.iso`
	err := mountSettlingISO(t, path, f.run, 20*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "Dismount-DiskImage") {
		t.Fatalf("err = %v, want the mount error and the detach instruction", err)
	}
	if f.queriesAfterMount < 2 || f.count("dismount") != 0 {
		t.Errorf("queries after mount = %d, dismounts = %d", f.queriesAfterMount, f.count("dismount"))
	}
}

// Mount-DiskImage reported the error itself, so a later attach is not from
// this build.
func TestMountISOReportedMountFailureIsReadOnce(t *testing.T) {
	f := &fakeISOHost{mountErr: mountExit(isoMountFailedExitCode), lateAttachAt: 2}
	err := mountSettlingISO(t, `C:\iso\reported.iso`, f.run, time.Hour)
	if !errors.Is(err, f.mountErr) || strings.Contains(err.Error(), "Dismount-DiskImage") {
		t.Fatalf("err = %v, want only the mount error", err)
	}
	if f.queriesAfterMount != 1 || f.count("dismount") != 0 {
		t.Errorf("queries after mount = %d, dismounts = %d", f.queriesAfterMount, f.count("dismount"))
	}
}

func TestMountISOQueryFailureAttachesNothing(t *testing.T) {
	f := &fakeISOHost{queryErr: errors.New("Get-DiskImage failed")}
	_, err := mountFixtureISO(t, `C:\iso\l.iso`, f.run, isoFixtureMountTimeout)
	if err == nil || f.count("mount") != 0 || f.count("dismount") != 0 {
		t.Fatalf("err = %v, steps = %v", err, f.steps)
	}
	// The path lock was released.
	f2 := &fakeISOHost{}
	m, err := mountFixtureISO(t, `C:\iso\l.iso`, f2.run, isoFixtureMountTimeout)
	if err != nil {
		t.Fatalf("the failed query kept the lock: %v", err)
	}
	m.release(context.Background(), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
}

func TestMountISOSerializesBuildsOfOneISOPath(t *testing.T) {
	f := &fakeISOHost{}
	first, err := mountFixtureISO(t, `C:\iso\m.iso`, f.run, isoFixtureMountTimeout)
	if err != nil {
		t.Fatal(err)
	}
	// A build of an overlapping path (the comparison ignores case) waits for
	// the held lock; canceling that wait returns without touching the
	// attachment.
	overlap := startContendedMount(t, context.Background(), `C:\ISO\M.iso`, f.run)
	overlap.requireContention(t)
	if m, err := overlap.stop(); m != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("overlapping mount = %v, %v, want a canceled wait", m, err)
	}
	if f.count("query") != 1 {
		t.Fatalf("an overlapping build queried the ISO while another build held it")
	}
	// A different path does not wait.
	other := &fakeISOHost{}
	o, err := mountFixtureISO(t, `C:\iso\n.iso`, other.run, isoFixtureMountTimeout)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	o.release(context.Background(), logger)

	ctx, cancel := context.WithTimeout(context.Background(), isoFixtureMountTimeout)
	defer cancel()
	// Runs before the cleanup of first, so a failed case cancels the waiting
	// worker while the path is still held.
	second := startContendedMount(t, ctx, `C:\iso\m.iso`, f.run)
	// The second build reached the held lock; it cannot mount before the
	// release.
	second.requireContention(t)
	select {
	case <-second.done:
		t.Fatal("the second build mounted before the first released the ISO")
	default:
	}
	first.release(context.Background(), logger)
	<-second.done // bounded by the deadline of ctx
	if second.err != nil {
		t.Fatalf("the second build did not proceed after the release: %v", second.err)
	}
	second.m.release(context.Background(), logger)
	isoLocks.Lock()
	n := len(isoLocks.m)
	isoLocks.Unlock()
	if n != 0 {
		t.Errorf("%d lock entries leaked", n)
	}
}

func TestMountISOFailedDismountKeepsTheLockUntilItSucceeds(t *testing.T) {
	f := &fakeISOHost{}
	m, err := mountFixtureISO(t, `C:\iso\o.iso`, f.run, isoFixtureMountTimeout)
	if err != nil {
		t.Fatal(err)
	}
	f.dismountErr = errors.New("detach failed")
	logger := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	m.release(context.Background(), logger)
	steps := len(f.steps)
	retry := startContendedMount(t, context.Background(), `C:\iso\o.iso`, f.run)
	retry.requireContention(t)
	if m, err := retry.stop(); m != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("mount while the ISO stays attached = %v, %v, want a canceled wait", m, err)
	}
	if len(f.steps) != steps {
		t.Fatalf("a build ran steps while the ISO stayed attached: %v", f.steps[steps:])
	}
	f.dismountErr = nil
	m.release(context.Background(), logger)
	m2, err := mountFixtureISO(t, `C:\iso\o.iso`, f.run, isoFixtureMountTimeout)
	if err != nil {
		t.Fatalf("the successful dismount kept the lock: %v", err)
	}
	m2.release(context.Background(), logger)
}

func mountTestISO(ctx context.Context, path string, run isoRunner) (*mountedISO, error) {
	// A zero watch reads the attach state once after a failed mount.
	return mountISOWith(ctx, path, run, lockTestISO, isoSettle{logger: lockTestLogger()})
}

// isoFixtureMountTimeout bounds a fixture mount that expects a free path, so
// that a retained path lock fails that case instead of the package timeout.
const isoFixtureMountTimeout = 5 * time.Second

// mountFixtureISO mounts path within timeout and registers the release of a
// successful mount before the caller can assert anything about it.
func mountFixtureISO(t *testing.T, path string, run isoRunner, timeout time.Duration) (*mountedISO, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	m, err := mountTestISO(ctx, path, run)
	if m != nil {
		t.Cleanup(func() { m.finish(lockTestLogger()) })
	}
	return m, err
}

// While the path lock stays held, a mount waits at the lock until its context
// ends and runs no step. The wait is observed at the lock, so a mount that
// the held lock did not delay cannot satisfy the check.
func TestMountFixtureISOWaitsWhileThePathStaysLocked(t *testing.T) {
	path := `C:\iso\fixture-lock-retained.iso`
	unlock, err := lockTestISO(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	host := &fakeISOHost{}
	wait := startContendedMount(t, context.Background(), path, host.run)
	wait.requireContention(t)
	if m, err := wait.stop(); m != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("mount of a locked path = %v, %v, want a canceled wait", m, err)
	}
	if len(host.steps) != 0 {
		t.Errorf("steps = %v, want none", host.steps)
	}
}

// An attempt that no held lock delays does not count as a wait: with an
// expired context on a free path, the mount fails with the deadline error of
// that context, the same error that a wait at a held lock ends with, yet the
// lock reports no contention, so requireContention fails for it.
func TestMountFixtureISOContentionIsNotObservedOnAFreePath(t *testing.T) {
	path := `C:\iso\fixture-lock-free.iso`
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	host := &fakeISOHost{}
	attempt := startContendedMount(t, ctx, path, host.run)
	if attempt.waitContended(isoFixtureMountTimeout) {
		t.Fatal("a free path reported contention")
	}
	if m, err := attempt.stop(); m != nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("mount with an expired context = %v, %v, want the deadline error", m, err)
	}
	assertISOPathUnlocked(t, path)
}

// The observation of the portable lock: the callback runs when the path is
// held, before the lock waits, and never when the path is free.
func TestLockTestISOObservesOnlyAHeldPath(t *testing.T) {
	path := `C:\iso\observed-lock.iso`
	var observed int
	lock := lockTestISOObserving(func() { observed++ })
	unlock, err := lock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if observed != 0 {
		t.Fatalf("a free path reported contention %d times", observed)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := lock(ctx, `C:\ISO\OBSERVED-LOCK.iso`); !errors.Is(err, context.Canceled) || observed != 1 {
		t.Fatalf("held path: err = %v, observed = %d, want a canceled wait that was observed once", err, observed)
	}
	unlock()
	assertISOPathUnlocked(t, path)
}

// contendedMount is a mount attempt in its own goroutine whose lock reports
// when it finds the ISO path held, so a case can require the contention
// before it ends the wait or releases the holder. Neither a deadline error
// nor the absence of a result proves that the attempt reached a held lock.
type contendedMount struct {
	cancel    context.CancelFunc
	contended chan struct{}
	done      chan struct{} // closed with m and err set
	m         *mountedISO
	err       error
}

// startContendedMount starts the attempt on a context that ends with ctx or
// with stop. A cleanup stops the attempt and releases an unexpected mount.
func startContendedMount(t *testing.T, ctx context.Context, path string, run isoRunner) *contendedMount {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	c := &contendedMount{cancel: cancel, contended: make(chan struct{}), done: make(chan struct{})}
	var once sync.Once
	lock := lockTestISOObserving(func() { once.Do(func() { close(c.contended) }) })
	go func() {
		defer close(c.done)
		c.m, c.err = mountISOWith(ctx, path, run, lock, isoSettle{logger: lockTestLogger()})
	}()
	t.Cleanup(func() {
		c.stop()
		if c.m != nil {
			c.m.finish(lockTestLogger())
		}
	})
	return c
}

// waitContended reports whether the attempt found the path held within
// timeout. It reports false at once when the attempt ended without that.
func (c *contendedMount) waitContended(timeout time.Duration) bool {
	select {
	case <-c.contended:
		return true
	case <-c.done:
		select {
		case <-c.contended:
			return true
		default:
			return false
		}
	case <-time.After(timeout):
		return false
	}
}

func (c *contendedMount) requireContention(t *testing.T) {
	t.Helper()
	if !c.waitContended(isoFixtureMountTimeout) {
		t.Fatal("the mount did not wait for the held ISO path lock")
	}
}

// stop cancels the attempt, waits for its end, and returns its result.
func (c *contendedMount) stop() (*mountedISO, error) {
	c.cancel()
	<-c.done
	return c.m, c.err
}

// isoLocks lets portable fixtures exercise the ISO lifetime with a
// process-local lock. Windows builds use lockWindowsISO.
var isoLocks = struct {
	sync.Mutex
	m map[string]*isoLockEntry
}{m: map[string]*isoLockEntry{}}

type isoLockEntry struct {
	token chan struct{} // holds one value while the path is free
	refs  int
}

// lockTestISO waits until no other build holds path, or ctx ends, and returns the
// function that releases the path.
func lockTestISO(ctx context.Context, path string) (func(), error) {
	return lockTestISOObserved(ctx, path, nil)
}

// lockTestISOObserving returns a lock that calls onContention each time it
// finds the path held, before it waits. A fixture requires that call before it
// ends a wait or releases the holder, so a wait that the held lock did not
// cause is not mistaken for one.
func lockTestISOObserving(onContention func()) isoLocker {
	return func(ctx context.Context, path string) (func(), error) {
		return lockTestISOObserved(ctx, path, onContention)
	}
}

func lockTestISOObserved(ctx context.Context, path string, onContention func()) (func(), error) {
	key := isoLockKey(path)
	isoLocks.Lock()
	e := isoLocks.m[key]
	if e == nil {
		e = &isoLockEntry{token: make(chan struct{}, 1)}
		e.token <- struct{}{}
		isoLocks.m[key] = e
	}
	e.refs++
	isoLocks.Unlock()

	forget := func() {
		isoLocks.Lock()
		if e.refs--; e.refs == 0 {
			delete(isoLocks.m, key)
		}
		isoLocks.Unlock()
	}
	release := func() {
		e.token <- struct{}{}
		forget()
	}
	// Take a free path even when ctx is done, so that the outcome does not
	// depend on the random choice of select; a done ctx fails the next step.
	select {
	case <-e.token:
		return release, nil
	default:
	}
	if onContention != nil {
		onContention()
	}
	select {
	case <-e.token:
		return release, nil
	case <-ctx.Done():
		forget()
		return nil, ctx.Err()
	}
}

func TestMountedISOFinalFailedDismountReleasesTheLock(t *testing.T) {
	host := &fakeISOHost{dismountErr: errors.New("detach failed")}
	ctx := context.Background()
	path := `C:\iso\final-failed-dismount.iso`
	m, err := mountTestISO(ctx, path, host.run)
	if err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	m.finish(slog.New(slog.NewTextHandler(&log, nil)))
	if !host.attached || host.count("dismount") != 1 || !strings.Contains(log.String(), "detach failed") {
		t.Fatalf("unexpected final detach result: attached=%v steps=%v log=%q", host.attached, host.steps, &log)
	}

	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	replacement, err := mountTestISO(ctx, path, host.run)
	if err != nil {
		t.Fatalf("the final detach attempt kept the lock: %v", err)
	}
	replacement.finish(slog.New(slog.NewTextHandler(&log, nil)))
}

// A directory or another nonregular --iso path and an unreadable path produce
// different messages, and the check runs without any mount.
func TestCheckWindowsISOFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "windows.iso")
	if err := os.WriteFile(file, []byte("iso"), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.iso")
	for _, tc := range []struct {
		name   string
		path   string
		want   string
		wantIs error
	}{
		{"regular file", file, "", nil},
		{"directory", dir, "--iso " + strconv.Quote(dir) + " must be a regular file", nil},
		{"missing file", missing, "cannot read the --iso file " + strconv.Quote(missing), fs.ErrNotExist},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkWindowsISOFile(tc.path)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("checkWindowsISOFile(%q) = %v, want nil", tc.path, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("checkWindowsISOFile(%q) = %v, want %q", tc.path, err, tc.want)
			}
			if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
				t.Errorf("error %v does not wrap %v", err, tc.wantIs)
			}
			if tc.wantIs == nil && strings.Contains(err.Error(), "cannot read") {
				t.Errorf("a directory reports a read failure: %v", err)
			}
		})
	}
}
