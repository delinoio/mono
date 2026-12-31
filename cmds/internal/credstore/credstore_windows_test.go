// SPDX-License-Identifier: Apache-2.0

//go:build windows

package credstore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/internal/atomicfile"
)

// holdWithoutDeleteShare opens path so that deleting it fails with a sharing
// violation, as an antivirus scanner does. The handle closes once.
func holdWithoutDeleteShare(t *testing.T, path string) (release func()) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatalf("hold the credential file: %v", err)
	}
	released := false
	release = func() {
		if !released {
			released = true
			_ = windows.CloseHandle(h)
		}
	}
	t.Cleanup(release)
	return release
}

// stalledReadFile is a lockedFile whose Read stays in flight until its read
// deadline passes or it is closed.
type stalledReadFile struct {
	started     chan struct{}
	startOnce   sync.Once
	release     chan struct{}
	releaseOnce sync.Once
	closed      chan struct{}
	closeOnce   sync.Once
	mu          sync.Mutex
	expired     bool
	timer       *time.Timer
}

func newStalledReadFile() *stalledReadFile {
	return &stalledReadFile{
		started: make(chan struct{}),
		release: make(chan struct{}),
		closed:  make(chan struct{}),
	}
}

func (f *stalledReadFile) releaseRead() {
	f.releaseOnce.Do(func() { close(f.release) })
}

func (f *stalledReadFile) Read([]byte) (int, error) {
	f.startOnce.Do(func() { close(f.started) })
	<-f.release
	f.mu.Lock()
	expired := f.expired
	f.mu.Unlock()
	if !expired {
		return 0, io.EOF
	}
	return 0, &os.PathError{Op: "read", Path: FileName, Err: os.ErrDeadlineExceeded}
}

func (f *stalledReadFile) SetReadDeadline(t time.Time) error {
	f.mu.Lock()
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
	if t.IsZero() {
		f.mu.Unlock()
		return nil
	}
	if remaining := time.Until(t); remaining <= 0 {
		f.expired = true
		f.mu.Unlock()
		f.releaseRead()
		return nil
	} else {
		var timer *time.Timer
		timer = time.AfterFunc(remaining, func() {
			f.mu.Lock()
			if f.timer == timer {
				f.expired = true
			}
			f.mu.Unlock()
			f.releaseRead()
		})
		f.timer = timer
	}
	f.mu.Unlock()
	return nil
}

func (f *stalledReadFile) Close() error {
	f.mu.Lock()
	if f.timer != nil {
		f.timer.Stop()
		f.timer = nil
	}
	f.mu.Unlock()
	f.closeOnce.Do(func() { close(f.closed) })
	f.releaseRead()
	return nil
}

// An in-flight Windows file read that stalls must end Update at the caller's
// deadline, close the file handle and release the store lock. This is separate
// from waiting on a held store lock: the lock is already held and the read is
// in progress.
func TestWindowsUpdateEndsAStalledRead(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openLockedFile.
	for _, tc := range []struct {
		name   string
		cancel bool
		want   error
	}{
		{"canceled", true, context.Canceled},
		{"deadline", false, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := savedStore(t)
			stalled := newStalledReadFile()
			previousOpen := openLockedFile
			openLockedFile = func(path string) (lockedFile, error) {
				if path != s.Path() {
					return previousOpen(path)
				}
				return stalled, nil
			}
			t.Cleanup(func() { openLockedFile = previousOpen })

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if tc.cancel {
				ctx, cancel = context.WithCancel(t.Context())
				defer cancel()
			}
			called := false
			done := make(chan error, 1)
			start := time.Now()
			go func() {
				done <- s.Update(ctx, time.Now().Add(5*time.Second), func([]byte, bool) ([]byte, bool, error) {
					called = true
					return []byte("new"), true, nil
				})
			}()
			select {
			case <-stalled.started:
			case <-time.After(5 * time.Second):
				t.Fatal("credential read did not start")
			}
			if tc.cancel {
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, tc.want) {
					t.Fatalf("Update error = %v, want %v", err, tc.want)
				}
				if elapsed := time.Since(start); elapsed > 2*time.Second {
					t.Fatalf("Update took %s", elapsed)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Update kept waiting for the stalled credential read")
			}
			if called {
				t.Fatal("Update ran its callback despite the read failure")
			}
			select {
			case <-stalled.closed:
			case <-time.After(time.Second):
				t.Fatal("stalled credential read handle stayed open after Update returned")
			}
			unlock, err := s.lock()
			if err != nil {
				t.Fatalf("store lock stayed held after a stalled read: %v", err)
			}
			unlock()
			got, err := os.ReadFile(s.Path())
			if err != nil || string(got) != "content" {
				t.Fatalf("stored credential = %q, error %v, want unchanged content", got, err)
			}
		})
	}
}

// delayedReadFile is a lockedFile whose read does not finish when its deadline
// is set: cancellation completion stays blocked until the test releases it.
type delayedReadFile struct {
	started     chan struct{}
	startOnce   sync.Once
	release     chan struct{}
	releaseOnce sync.Once
	closed      chan struct{}
	closeOnce   sync.Once
	mu          sync.Mutex
	expired     bool
}

func newDelayedReadFile() *delayedReadFile {
	return &delayedReadFile{
		started: make(chan struct{}),
		release: make(chan struct{}),
		closed:  make(chan struct{}),
	}
}

func (f *delayedReadFile) releaseRead() {
	f.releaseOnce.Do(func() { close(f.release) })
}

func (f *delayedReadFile) Read([]byte) (int, error) {
	f.startOnce.Do(func() { close(f.started) })
	<-f.release
	f.mu.Lock()
	expired := f.expired
	f.mu.Unlock()
	if !expired {
		return 0, io.EOF
	}
	return 0, &os.PathError{Op: "read", Path: FileName, Err: os.ErrDeadlineExceeded}
}

func (f *delayedReadFile) SetReadDeadline(t time.Time) error {
	f.mu.Lock()
	if !t.IsZero() {
		f.expired = true
	}
	f.mu.Unlock()
	return nil
}

func (f *delayedReadFile) Close() error {
	f.closeOnce.Do(func() { close(f.closed) })
	f.releaseRead()
	return nil
}

// A read whose driver delays cancellation completion must not keep Update
// waiting past its deadline or hold the store lock. The read goroutine keeps
// the handle until it returns and closes it then.
func TestWindowsUpdateBoundsDelayedReadCancellation(t *testing.T) { //nolint:paralleltest // Not parallel: replaces openLockedFile.
	s := savedStore(t)
	stalled := newDelayedReadFile()
	previousOpen := openLockedFile
	openLockedFile = func(path string) (lockedFile, error) {
		if path != s.Path() {
			return previousOpen(path)
		}
		return stalled, nil
	}
	t.Cleanup(func() { openLockedFile = previousOpen })
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	called := false
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		done <- s.Update(ctx, time.Now().Add(5*time.Second), func([]byte, bool) ([]byte, bool, error) {
			called = true
			return []byte("new"), true, nil
		})
	}()
	select {
	case <-stalled.started:
	case <-time.After(5 * time.Second):
		t.Fatal("credential read did not start")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Update error = %v, want context deadline exceeded", err)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("Update took %s, want it to end near the deadline", elapsed)
		}
	case <-time.After(time.Second):
		stalled.releaseRead()
		t.Fatal("Update kept waiting for delayed read cancellation completion")
	}
	if called {
		t.Fatal("Update ran its callback despite the read failure")
	}
	select {
	case <-stalled.closed:
		t.Fatal("stalled handle closed while its read was still in flight")
	default:
	}
	unlock, err := s.lock()
	if err != nil {
		stalled.releaseRead()
		t.Fatalf("store lock stayed held after a stalled read: %v", err)
	}
	unlock()
	got, err := os.ReadFile(s.Path())
	if err != nil || string(got) != "content" {
		stalled.releaseRead()
		t.Fatalf("stored credential = %q, error %v, want unchanged content", got, err)
	}
	stalled.releaseRead()
	select {
	case <-stalled.closed:
	case <-time.After(time.Second):
		t.Fatal("stalled credential read handle did not close after the read returned")
	}
}

func TestWindowsCredentialReadSerializesReplacement(t *testing.T) { //nolint:paralleltest // Not parallel: replaces tryLockFileFn.
	s := Store{Dir: t.TempDir()}
	old, next := []byte("old credentials"), []byte("new credentials")
	if err := s.Save(old); err != nil {
		t.Fatal(err)
	}

	opened := make(chan struct{})
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	type loadResult struct {
		credentials []byte
		err         error
	}
	loaded := make(chan loadResult, 1)
	loadedDone := make(chan struct{})
	go func() {
		defer close(loadedDone)
		c, err := s.readWithLockUntil(t.Context(), time.Now().Add(lockTimeout), func(path string) ([]byte, error) {
			// Use the same Windows sharing mode as os.ReadFile. Hold the
			// handle past the replacement retry window before reading it.
			f, err := os.Open(path)
			if err != nil {
				return nil, err
			}
			defer f.Close()
			close(opened)
			<-resume
			return io.ReadAll(f)
		})
		loaded <- loadResult{credentials: c, err: err}
	}()
	// The reader holds the credential file and the store lock until it
	// returns, and Windows cannot remove open files. Wait for it, so a failed
	// assertion does not race the removal of the temporary directory.
	t.Cleanup(func() {
		release()
		<-loadedDone
	})
	select {
	case <-opened:
	case res := <-loaded:
		t.Fatalf("load returned before opening the credential file: %v", res.err)
	}

	// The reader holds the store lock while it reads. Observe the lock
	// attempts of the refresh publication before it starts.
	contention := observeLockContention(t)
	saved := make(chan error, 1)
	savedDone := make(chan struct{})
	go func() {
		defer close(savedDone)
		saved <- s.Save(next)
	}()
	// Release the reader and wait for the publication, so a failed assertion
	// leaves no publication blocked on the lock. This cleanup runs before the
	// wrapper is restored.
	t.Cleanup(func() {
		release()
		<-savedDone
	})
	// The publication must have made a failed lock attempt on the lock that
	// the reader holds before the reader is released.
	contention.waitContended(t, savedDone)
	select {
	case err := <-saved:
		t.Fatalf("refresh publication returned while the reader still held the file open: %v", err)
	default:
	}
	release()
	if res := <-loaded; res.err != nil || !bytes.Equal(res.credentials, old) {
		t.Fatalf("reader did not get the complete old credentials: %v", res.err)
	}
	if err := <-saved; err != nil {
		t.Fatalf("publish rotation after the read: %v", err)
	}
	if got, err := loadNow(t, s); err != nil || !bytes.Equal(got, next) {
		t.Fatalf("reader did not get the complete new credentials: %v", err)
	}
	assertUserOnlyDACL(t, s.Dir)
	assertUserOnlyDACL(t, s.Path())
}

func TestWindowsLoadWaitsForStoreLock(t *testing.T) { //nolint:paralleltest // Not parallel: replaces tryLockFileFn.
	s := savedStore(t)
	unlock, err := s.lock()
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(unlock)
	defer release()

	contention := observeLockContention(t)
	loaded := make(chan error, 1)
	loadedDone := make(chan struct{})
	go func() {
		defer close(loadedDone)
		_, err := loadNow(t, s)
		loaded <- err
	}()
	t.Cleanup(func() {
		release()
		<-loadedDone
	})
	// Load must have made a failed lock attempt on the held lock before the
	// release. Running Load only after the release cannot reach this point.
	contention.waitContended(t, loadedDone)
	select {
	case err := <-loaded:
		t.Fatalf("Load returned while the store lock was held: %v", err)
	default:
	}
	release()
	if err := <-loaded; err != nil {
		t.Fatalf("load after unlocking: %v", err)
	}
}

func assertUserOnlyDACL(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatalf("credential store DACL is not protected: %v", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil {
		t.Fatalf("credential store must have a DACL: %v", err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	// A directory can have separate grants for itself and its children.
	hasDirectGrant := false
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Fatalf("credential store DACL entry %d must be an allow entry", i)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(user.User.Sid) {
			t.Fatalf("credential store DACL entry %d grants access to a different principal", i)
		}
		if ace.Mask != 0 && ace.Header.AceFlags&windows.INHERIT_ONLY_ACE == 0 {
			hasDirectGrant = true
		}
	}
	if !hasDirectGrant {
		t.Fatal("credential store DACL must grant the current user access to this object")
	}
}

func TestReadFileRetriesSharingViolation(t *testing.T) {
	t.Parallel()
	s := savedStore(t)
	attempts := 0
	got, err := readFileRetry(context.Background(), time.Time{}, s.Path(), func(path string) ([]byte, error) {
		attempts++
		if attempts == 1 {
			return nil, &os.PathError{Op: "open", Path: path, Err: windows.ERROR_SHARING_VIOLATION}
		}
		return os.ReadFile(path)
	})
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	want, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) || attempts != 2 {
		t.Fatalf("want the saved credentials after two reads, got %d reads", attempts)
	}
}

func TestReadFileRetryStopsAtFirstLimit(t *testing.T) {
	t.Parallel()
	sharingErr := &os.PathError{Op: "open", Path: FileName, Err: windows.ERROR_SHARING_VIOLATION}
	for _, tc := range []struct {
		name           string
		callerDeadline time.Duration
		cancelCaller   bool
		adoptionBudget time.Duration
		wantElapsed    time.Duration
		wantErr        error
	}{
		{"cancel", 0, true, time.Minute, time.Millisecond, context.Canceled},
		{"caller deadline", time.Millisecond, false, time.Minute, time.Millisecond, context.DeadlineExceeded},
		{"adoption deadline", 0, false, time.Millisecond, time.Millisecond, sharingErr},
		{"read limit", 0, false, time.Minute, replaceRetryTimeout, sharingErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.callerDeadline != 0 {
					var cancelDeadline context.CancelFunc
					ctx, cancelDeadline = context.WithTimeout(ctx, tc.callerDeadline)
					defer cancelDeadline()
				}
				start := time.Now()
				attempts := 0
				_, err := readFileRetry(ctx, start.Add(tc.adoptionBudget), FileName, func(string) ([]byte, error) {
					attempts++
					if !time.Now().Before(start.Add(tc.wantElapsed)) {
						t.Fatal("started a read at or after the retry limit")
					}
					if tc.cancelCaller && attempts == 1 {
						time.AfterFunc(time.Millisecond, cancel)
					}
					return nil, sharingErr
				})
				if err != tc.wantErr || time.Since(start) != tc.wantElapsed || attempts == 0 {
					t.Fatalf("read error = %v, elapsed = %v, attempts = %d", err, time.Since(start), attempts)
				}
			})
		})
	}
}

func TestReadFileRetryKeepsSharingErrorWhenResultIsLate(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		sharingErr := &os.PathError{Op: "open", Path: FileName, Err: windows.ERROR_SHARING_VIOLATION}
		deadline := time.Now().Add(2 * replaceRetryInterval)
		attempts := 0
		data, err := readFileRetry(t.Context(), deadline, FileName, func(string) ([]byte, error) {
			attempts++
			if attempts == 1 {
				return nil, sharingErr
			}
			time.Sleep(time.Until(deadline))
			return []byte("late result"), nil
		})
		if data != nil || err != sharingErr || attempts != 2 {
			t.Fatalf("data = %q, error = %v, attempts = %d", data, err, attempts)
		}
	})
}

func TestWindowsLoadContextSingleAttempt(t *testing.T) {
	t.Parallel()
	s := savedStore(t)
	path, err := windows.UTF16PtrFromString(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_READ, 0, nil,
		windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(handle) }()

	// The hosted Windows runner allowed a credential read with this handle
	// open. Probe with the same open as os.ReadFile so the assertion runs
	// only when the fixture creates a sharing violation. Remove this guard
	// when all supported Windows test environments enforce the fixture.
	probe, err := os.Open(s.Path())
	switch {
	case err == nil:
		if err := probe.Close(); err != nil {
			t.Fatalf("close the credential file probe: %v", err)
		}
		t.Skip("share mode 0 did not block os.Open on the Windows test volume")
	case !errors.Is(err, windows.ERROR_SHARING_VIOLATION):
		t.Fatalf("probe the credential file under the exclusive handle: %v", err)
	}

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), replaceRetryTimeout)
		defer cancel()
		start := time.Now()
		_, err := s.Load(ctx, time.Time{})
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("single attempt waited %v", elapsed)
		}
		var readErr *os.PathError
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || !errors.As(err, &readErr) ||
			err == readErr || readErr.Path != s.Path() {
			t.Fatalf("want a wrapped sharing violation for the credential file, got %v", err)
		}
	})
}

func TestWindowsLoadContextBoundsLockWait(t *testing.T) {
	t.Parallel()
	s := savedStore(t)
	unlock, err := s.lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	t.Run("zero deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			start := time.Now()
			_, err := s.Load(ctx, time.Time{})
			if elapsed := time.Since(start); !errors.Is(err, ErrLockTimeout) || elapsed != 0 {
				t.Fatalf("want an immediate lock timeout, got %v after %v", err, elapsed)
			}
		})
	})

	_, err = s.Load(t.Context(), time.Now().Add(2*lockPollInterval))
	if !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("want lock timeout, got %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*lockPollInterval)
	defer cancel()
	_, err = s.Load(ctx, time.Now().Add(time.Second))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want caller deadline, got %v", err)
	}
}

// stubRemoveRetry replaces the retry seams for one test. sleep runs instead of
// a real pause, so the tests do not depend on timer granularity.
func stubRemoveRetry(t *testing.T, timeout time.Duration, sleep func(time.Duration)) {
	t.Helper()
	oldTimeout, oldSleep := removeRetryTimeout, removeRetrySleep
	removeRetryTimeout, removeRetrySleep = timeout, sleep
	t.Cleanup(func() { removeRetryTimeout, removeRetrySleep = oldTimeout, oldSleep })
}

func savedStore(t *testing.T) Store {
	t.Helper()
	s := Store{Dir: t.TempDir()}
	if err := s.Save([]byte("content")); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDeleteRetriesUntilHandleIsReleased(t *testing.T) { //nolint:paralleltest // Not parallel: replaces removeRetryTimeout.
	s := savedStore(t)
	release := holdWithoutDeleteShare(t, s.Path())
	sleeps := 0
	// The first attempt fails while the handle is open; the handle closes
	// during the first pause, so the next attempt succeeds.
	stubRemoveRetry(t, time.Hour, func(time.Duration) {
		sleeps++
		release()
	})
	if err := s.Delete(); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if sleeps != 1 {
		t.Fatalf("want one retry pause, got %d", sleeps)
	}
	if _, err := os.Stat(s.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("credential file must be gone, stat error: %v", err)
	}
}

func TestDeleteReturnsLastErrorAfterTimeout(t *testing.T) { //nolint:paralleltest // Not parallel: replaces removeRetryTimeout.
	s := savedStore(t)
	holdWithoutDeleteShare(t, s.Path())
	stubRemoveRetry(t, 20*time.Millisecond, func(time.Duration) {})
	err := s.Delete()
	if err == nil {
		t.Fatal("delete must fail while the file stays open")
	}
	if !atomicfile.IsTransientReplaceError(err) {
		t.Fatalf("delete must return the last removal error, got a different error type")
	}
	if _, err := os.Stat(s.Path()); err != nil {
		t.Fatalf("credentials must stay when the delete fails: %v", err)
	}
	// The lock is released: another holder can take it.
	unlock, err := s.lock()
	if err != nil {
		t.Fatalf("lock must be free after a failed delete: %v", err)
	}
	unlock()
}

func TestRemoveFileMissingFileIsSuccess(t *testing.T) { //nolint:paralleltest // Not parallel: replaces removeRetryTimeout.
	stubRemoveRetry(t, time.Hour, func(time.Duration) { t.Error("must not pause") })
	if err := removeFile(t.TempDir() + `\absent.json`); err != nil {
		t.Fatalf("a missing file is success: %v", err)
	}
}

func TestRemoveFileOtherErrorReturnsImmediately(t *testing.T) { //nolint:paralleltest // Not parallel: replaces removeRetryTimeout.
	stubRemoveRetry(t, time.Hour, func(time.Duration) { t.Error("must not pause") })
	// A path with an invalid character fails with an error that is neither
	// transient nor not-exist.
	err := removeFile(t.TempDir() + "\\bad\x00name")
	if err == nil {
		t.Fatal("want an error")
	}
	if atomicfile.IsTransientReplaceError(err) || errors.Is(err, os.ErrNotExist) {
		t.Fatal("the error must be neither transient nor not-exist")
	}
}

// transientAfter returns an op that fails with a transient error and records
// the elapsed fake time of each call.
func transientAfter(start time.Time, calls *[]time.Duration, succeedOn int) func() error {
	return func() error {
		*calls = append(*calls, time.Since(start))
		if succeedOn > 0 && len(*calls) >= succeedOn {
			return nil
		}
		return windows.ERROR_SHARING_VIOLATION
	}
}

func TestRetryTransientStopsAtDeadline(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		firstCall time.Duration // elapsed time when the first attempt fails
		wantCalls int
	}{
		{"error 5ms before deadline retries no further", replaceRetryTimeout - 5*time.Millisecond, 1},
		{"error 10ms before deadline starts no call at deadline", replaceRetryTimeout - replaceRetryInterval, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				calls := 0
				err := retryTransient(replaceRetryTimeout, time.Sleep, func() error {
					calls++
					if calls == 1 {
						time.Sleep(tc.firstCall)
					}
					return windows.ERROR_SHARING_VIOLATION
				})
				if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
					t.Fatalf("want the last transient error, got %v", err)
				}
				if calls != tc.wantCalls {
					t.Fatalf("want %d calls, got %d", tc.wantCalls, calls)
				}
				if got := time.Since(start); got > replaceRetryTimeout {
					t.Fatalf("returned after the deadline: %v", got)
				}
			})
		})
	}
}

func TestRetryTransientCapsWaitAtRemainingBudget(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var pauses []time.Duration
		sleep := func(d time.Duration) {
			pauses = append(pauses, d)
			time.Sleep(d)
		}
		err := retryTransient(25*time.Millisecond, sleep, func() error {
			return windows.ERROR_ACCESS_DENIED
		})
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Fatalf("want access denied, got %v", err)
		}
		want := []time.Duration{10 * time.Millisecond, 10 * time.Millisecond, 5 * time.Millisecond}
		if len(pauses) != len(want) {
			t.Fatalf("pauses %v, want %v", pauses, want)
		}
		for i := range want {
			if pauses[i] != want[i] {
				t.Fatalf("pauses %v, want %v", pauses, want)
			}
		}
	})
}

func TestRetryTransientRetriesWithTimeLeft(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var calls []time.Duration
		err := retryTransient(replaceRetryTimeout, time.Sleep, transientAfter(time.Now(), &calls, 3))
		if err != nil {
			t.Fatalf("want success, got %v", err)
		}
		if len(calls) != 3 {
			t.Fatalf("want 3 calls, got %v", calls)
		}
	})
}

func TestRetryTransientNonTransientErrorReturnsAtOnce(t *testing.T) {
	t.Parallel()
	want := errors.New("other")
	calls := 0
	err := retryTransient(time.Hour, func(time.Duration) { t.Error("must not pause") }, func() error {
		calls++
		return want
	})
	if err != want || calls != 1 {
		t.Fatalf("got %v after %d calls", err, calls)
	}
}
