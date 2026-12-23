// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	lockHelperDirEnv   = "OWNSAND_STORE_LOCK_HELPER_DIR"
	lockHelperBuildEnv = "OWNSAND_STORE_LOCK_HELPER_BUILD"
)

// openStore returns a Store on dir without Open: the lock needs only the
// directory, and on Windows Open fails in a process that is not an elevated
// administrator (it restricts the directory to SYSTEM and Administrators), so
// these tests run in any Windows session.
func openStore(t *testing.T, dir string) *Store {
	t.Helper()
	return &Store{dir: dir}
}

// expiringContext ends with context.DeadlineExceeded when expire is called, so
// a test chooses the moment at which a lock attempt runs out of time.
type expiringContext struct {
	context.Context
	expired chan struct{}
	once    sync.Once
}

func newExpiringContext(parent context.Context) *expiringContext {
	return &expiringContext{Context: parent, expired: make(chan struct{})}
}

func (c *expiringContext) expire() { c.once.Do(func() { close(c.expired) }) }

func (c *expiringContext) Done() <-chan struct{} { return c.expired }

func (c *expiringContext) Err() error {
	select {
	case <-c.expired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// requireBusy checks that the enrollment lock of s is held elsewhere. The
// contender attempts the lock while it still has time left, and its context
// expires only after the attempt has observed the held lock. A lock attempt
// that starts with an ended context therefore cannot satisfy it. The attempt
// then fails with ErrEnrollmentBusy and the deadline error.
func requireBusy(t *testing.T, s *Store) {
	t.Helper()
	expiring := newExpiringContext(t.Context())
	observed := false
	ctx := WithEnrollmentLockBusyObserver(expiring, func() {
		observed = true
		expiring.expire()
	})
	unlock, err := s.LockEnrollment(ctx)
	if err == nil {
		unlock()
		t.Fatal("the enrollment lock was free; want it held")
	}
	if !observed {
		t.Fatalf("the lock attempt ended before it observed the held lock: %v", err)
	}
	if !errors.Is(err, ErrEnrollmentBusy) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("busy error = %v, want ErrEnrollmentBusy and DeadlineExceeded", err)
	}
}

func lockEnrollment(t *testing.T, s *Store) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	unlock, err := s.LockEnrollment(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return unlock
}

func TestEnrollmentLockRejectsEndedContext(t *testing.T) {
	s := openStore(t, t.TempDir())
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	expired, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	for _, ctx := range []context.Context{canceled, expired} {
		t.Run(ctx.Err().Error(), func(t *testing.T) {
			unlock, err := s.LockEnrollment(ctx)
			if unlock != nil {
				unlock()
				t.Fatal("acquired the lock with an ended context")
			}
			if !errors.Is(err, ErrEnrollmentBusy) || !errors.Is(err, ctx.Err()) {
				t.Fatalf("lock error = %v, want ErrEnrollmentBusy and %v", err, ctx.Err())
			}
			lockEnrollment(t, s)()
		})
	}
}

// TestEnrollmentLockEndedContextSkipsBusyObserver is the control for
// requireBusy: an attempt with an ended context fails before it tries the
// held lock, so the busy observer never runs and requireBusy cannot pass on it.
func TestEnrollmentLockEndedContextSkipsBusyObserver(t *testing.T) {
	s := openStore(t, t.TempDir())
	defer lockEnrollment(t, s)()
	expiring := newExpiringContext(t.Context())
	expiring.expire()
	observed := false
	ctx := WithEnrollmentLockBusyObserver(expiring, func() { observed = true })
	unlock, err := openStore(t, s.Dir()).LockEnrollment(ctx)
	if unlock != nil {
		unlock()
		t.Fatal("acquired the held lock with an ended context")
	}
	if !errors.Is(err, ErrEnrollmentBusy) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lock error = %v, want ErrEnrollmentBusy and DeadlineExceeded", err)
	}
	if observed {
		t.Fatal("an ended context observed the held lock")
	}
}

func TestEnrollmentLockReleasesAcquisitionAfterCancellation(t *testing.T) {
	s := openStore(t, t.TempDir())
	releaseHolder := lockEnrollment(t, s)
	defer releaseHolder()
	f, err := openEnrollmentLock(s.Dir())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	attempts := 0
	err = waitEnrollmentLock(ctx, f, enrollmentExclusive, func(f *os.File, mode enrollmentLockAccess) (bool, error) {
		ok, err := tryLockFile(f, mode)
		attempts++
		if attempts == 1 {
			if ok || err != nil {
				t.Fatalf("first attempt = (%t, %v), want contention", ok, err)
			}
			releaseHolder()
		} else {
			if !ok || err != nil {
				t.Fatalf("retry = (%t, %v), want acquisition", ok, err)
			}
			cancel()
		}
		return ok, err
	})
	if attempts != 2 || !errors.Is(err, ErrEnrollmentBusy) || !errors.Is(err, context.Canceled) {
		t.Fatalf("lock after %d attempts = %v, want ErrEnrollmentBusy and Canceled after two attempts", attempts, err)
	}
	// The descriptor is still open, so this also verifies the explicit unlock.
	lockEnrollment(t, s)()
}

// TestEnrollmentLockErrorsAfterContextEnds covers the error branches of the
// open and try-lock operations: a filesystem error that arrives after the
// context ended keeps both promised identities and the filesystem error, and
// the same error with an active context stays a plain filesystem failure.
func TestEnrollmentLockErrorsAfterContextEnds(t *testing.T) {
	errFS := errors.New("filesystem failure")
	tryFails := func(end func()) func(*os.File, enrollmentLockAccess) (bool, error) {
		return func(*os.File, enrollmentLockAccess) (bool, error) {
			end()
			return false, errFS
		}
	}
	openFails := func(end func()) func(string) (*os.File, error) {
		return func(string) (*os.File, error) {
			end()
			return nil, errFS
		}
	}
	tests := []struct {
		name string
		run  func(ctx context.Context, dir string, end func()) error
	}{
		{"try-lock", func(ctx context.Context, dir string, end func()) error {
			f, err := openEnrollmentLock(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			return waitEnrollmentLock(ctx, f, enrollmentExclusive, tryFails(end))
		}},
		{"open", func(ctx context.Context, dir string, end func()) error {
			unlock, err := acquireEnrollmentLockWith(ctx, dir, enrollmentExclusive, openFails(end), tryLockFile)
			if unlock != nil {
				unlock()
				t.Fatal("acquired the lock after the open failed")
			}
			return err
		}},
		{"acquire try-lock", func(ctx context.Context, dir string, end func()) error {
			unlock, err := acquireEnrollmentLockWith(ctx, dir, enrollmentExclusive, openEnrollmentLock, tryFails(end))
			if unlock != nil {
				unlock()
				t.Fatal("acquired the lock after the try-lock failed")
			}
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name+"/canceled", func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			err := tt.run(ctx, t.TempDir(), cancel)
			if !errors.Is(err, ErrEnrollmentBusy) || !errors.Is(err, context.Canceled) || !errors.Is(err, errFS) {
				t.Fatalf("error = %v, want ErrEnrollmentBusy, Canceled and the filesystem error", err)
			}
		})
		t.Run(tt.name+"/expired", func(t *testing.T) {
			expiring := newExpiringContext(t.Context())
			err := tt.run(expiring, t.TempDir(), expiring.expire)
			if !errors.Is(err, ErrEnrollmentBusy) || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, errFS) {
				t.Fatalf("error = %v, want ErrEnrollmentBusy, DeadlineExceeded and the filesystem error", err)
			}
		})
		t.Run(tt.name+"/active", func(t *testing.T) {
			err := tt.run(t.Context(), t.TempDir(), func() {})
			if !errors.Is(err, errFS) {
				t.Fatalf("error = %v, want the filesystem error", err)
			}
			if errors.Is(err, ErrEnrollmentBusy) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("error = %v, want no busy or context identity while the context is active", err)
			}
		})
	}
}

// deadlineBeforeSignal models a context whose timer has not reported expiry yet.
type deadlineBeforeSignal struct {
	context.Context
	deadline time.Time
}

func (c deadlineBeforeSignal) Deadline() (time.Time, bool) { return c.deadline, true }

func TestEnrollmentLockChecksDeadlineBeforeRetry(t *testing.T) {
	s := openStore(t, t.TempDir())
	releaseHolder := lockEnrollment(t, s)
	defer releaseHolder()
	f, err := openEnrollmentLock(s.Dir())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	synctest.Test(t, func(t *testing.T) {
		ctx := deadlineBeforeSignal{t.Context(), time.Now().Add(enrollmentLockPoll / 2)}
		attempts := 0
		err := waitEnrollmentLock(ctx, f, enrollmentExclusive, func(f *os.File, mode enrollmentLockAccess) (bool, error) {
			attempts++
			if attempts != 1 {
				t.Fatal("retried after the deadline")
			}
			ok, err := tryLockFile(f, mode)
			releaseHolder()
			return ok, err
		})
		if attempts != 1 || !errors.Is(err, ErrEnrollmentBusy) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("lock after %d attempts = %v, want ErrEnrollmentBusy and DeadlineExceeded after one attempt", attempts, err)
		}
	})
}

// TestEnrollmentLockExcludesOtherStores checks that the lock excludes
// another Store value on the same directory until it is released, that
// unlock is idempotent, and that another directory is independent.
func TestEnrollmentLockExcludesOtherStores(t *testing.T) {
	dir := t.TempDir()
	first, second := openStore(t, dir), openStore(t, dir)
	other := openStore(t, t.TempDir())

	unlock := lockEnrollment(t, first)
	// Release the holder on a fatal assertion too: on Windows an open lock
	// handle blocks the removal of the temporary directory. unlock is
	// idempotent, so the explicit releases below stay valid.
	defer unlock()
	requireBusy(t, second)
	// An unrelated state directory is not affected.
	lockEnrollment(t, other)()

	unlock()
	unlock() // a second call changes nothing
	lockEnrollment(t, second)()
}

// enrollmentWaitContext observes the Done call in the polling wait.
// LockEnrollment reaches that call only after the file lock reports contention.
type enrollmentWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *enrollmentWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

// TestEnrollmentLockWaitsForRelease checks that a waiting attempt takes the
// lock once the holder releases it.
func TestEnrollmentLockWaitsForRelease(t *testing.T) {
	dir := t.TempDir()
	first, second := openStore(t, dir), openStore(t, dir)
	releaseHolder := lockEnrollment(t, first)
	defer releaseHolder()

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	waitCtx := &enrollmentWaitContext{Context: ctx, waiting: make(chan struct{})}
	got := make(chan error, 1)
	go func() {
		release, err := second.LockEnrollment(waitCtx)
		if err == nil {
			release()
		}
		got <- err
	}()
	select {
	case <-waitCtx.waiting:
	case err := <-got:
		t.Fatalf("contender returned before reaching the polling wait: %v", err)
	case <-ctx.Done():
		t.Fatal("contender did not reach the polling wait before the deadline")
	}
	releaseHolder()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("contender failed to acquire the lock after release: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("contender did not acquire and release the lock before the deadline")
	}
}

// TestEnrollmentLockFileMode checks that the lock file is private where the
// platform has file modes.
func TestEnrollmentLockFileMode(t *testing.T) {
	s := openStore(t, t.TempDir())
	defer lockEnrollment(t, s)()
	info, err := os.Stat(s.Path(EnrollmentLockFile))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("lock file mode = %v, want 0600", info.Mode().Perm())
	}
}

// TestEnrollmentLockHelperProcess takes the enrollment or image build lock
// of the directory in lockHelperDirEnv, prints "locked", and holds it until
// its standard input closes.
func TestEnrollmentLockHelperProcess(t *testing.T) {
	dir := os.Getenv(lockHelperDirEnv)
	if dir == "" {
		t.Skip("helper process of TestEnrollmentLockAcrossProcesses")
	}
	s := &Store{dir: dir}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lock := s.LockEnrollment
	if os.Getenv(lockHelperBuildEnv) == "yes" {
		lock = s.LockImageBuild
	}
	unlock, err := lock(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	os.Stdout.WriteString("locked\n")
	io.Copy(io.Discard, os.Stdin)
}

// TestEnrollmentLockAcrossProcesses checks the lock between two processes:
// a child process (this test binary) holds the lock, the parent cannot take
// it, and the parent takes it after the child exits. It runs on every
// platform, so it covers LockFileEx on Windows.
func TestEnrollmentLockAcrossProcesses(t *testing.T) {
	dir := t.TempDir()
	s := openStore(t, dir)

	release := holdEnrollmentInChild(t, dir, "no")
	requireBusy(t, s)
	release()
	lockEnrollment(t, s)()
}

func TestImageBuildLockAcrossProcesses(t *testing.T) {
	requireTrustedProcess(t)
	dir := filepath.Join(t.TempDir(), "fresh")
	release := holdEnrollmentInChild(t, dir, "yes")
	s := openStore(t, dir)
	second, err := s.LockImageBuild(t.Context())
	if err != nil {
		t.Fatalf("second shared lock: %v", err)
	}
	second()
	independent, err := openStore(t, t.TempDir()).LockImageBuild(t.Context())
	if err != nil {
		t.Fatalf("shared lock for an independent state directory: %v", err)
	}
	independent()

	stage := s.Path(ImagesDir, "macos.build")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := ResetDirContext(ctx, dir); !errors.Is(err, ErrEnrollmentBusy) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("reset with an active build: %v, want ErrEnrollmentBusy and DeadlineExceeded", err)
	}
	if _, err := os.Stat(stage); err != nil {
		t.Fatalf("reset removed active staging: %v", err)
	}
	release()
	if err := ResetDir(dir); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != EnrollmentLockFile {
		t.Fatalf("reset left entries %v, error %v", entries, err)
	}
}

func holdEnrollmentInChild(t *testing.T, dir, build string) (release func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestEnrollmentLockHelperProcess$", "-test.v")
	cmd.Env = append(os.Environ(), lockHelperDirEnv+"="+dir, lockHelperBuildEnv+"="+build)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Kill and reap the child on every path, so a failed test leaves no
	// helper behind. Killing it also unblocks the read below.
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
	})
	watchdog := time.AfterFunc(20*time.Second, func() { cmd.Process.Kill() })
	t.Cleanup(func() { watchdog.Stop() })

	lines := bufio.NewScanner(stdout)
	for {
		if !lines.Scan() {
			t.Fatalf("the helper process ended before it took the lock: %v", lines.Err())
		}
		if lines.Text() == "locked" {
			break
		}
	}
	return func() {
		stdin.Close()
		// Drain the output so the child can exit, then wait for it.
		io.Copy(io.Discard, stdout)
		if err := cmd.Wait(); err != nil {
			t.Fatalf("helper process: %v", err)
		}
	}
}
