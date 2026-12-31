// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const (
	driveLetterHolderEnv     = "OWNSAND_TEST_DRIVE_LETTER_LOCK_DIR"
	driveLetterHolderFailure = "OWNSAND_TEST_DISKPART_FAILURE"
	firstDrivePairMask       = 1<<('Z'-'A') | 1<<('Y'-'A')
)

func TestDriveLetterLockHolder(t *testing.T) { //nolint:paralleltest // Not parallel: replaces diskpartShutdownInterval.
	dir := os.Getenv(driveLetterHolderEnv)
	if dir == "" {
		t.Skip("subprocess helper")
	}
	scratch, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	diskpartShutdownInterval = time.Millisecond
	exitErr := errors.New("injected DiskPart failure")
	disk := &attachedDisk{number: 42}
	var release [1]byte
	err = disk.partitionWith(context.Background(), scratch, fixtureDriveLetterLocker(dir, nil), func() (uint32, error) {
		return 0, nil
	}, func(_ context.Context, tool string, args ...string) (string, bool, error) {
		script, err := os.ReadFile(args[1])
		if err != nil {
			return "", false, err
		}
		if tool != "diskpart.exe" || args[0] != "/s" || !bytes.Equal(script, []byte(diskpartScript(42, "Z", "Y"))) {
			return "", false, errors.New("unexpected first partition command")
		}
		if err := os.WriteFile("ready", nil, 0o600); err != nil {
			return "", false, err
		}
		if _, err := io.ReadFull(os.Stdin, release[:]); err != nil {
			return "", true, err
		}
		if os.Getenv(driveLetterHolderFailure) == "true" {
			return "injected tool output", true, exitErr
		}
		// Simulate DiskPart making the selected letters visible before exit.
		return "", true, os.WriteFile("assigned", nil, 0o600)
	})
	if os.Getenv(driveLetterHolderFailure) == "true" {
		if !errors.Is(err, exitErr) || !strings.Contains(err.Error(), "injected tool output") {
			t.Fatalf("partition error = %v, want injected DiskPart failure and output", err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	// Stay alive until the waiter finishes, so process exit cannot release
	// the lock on behalf of a partition call that failed to release it.
	if _, err := io.ReadFull(os.Stdin, release[:]); err != nil {
		t.Fatal(err)
	}
}

func setDiskpartShutdownInterval(t *testing.T, d time.Duration) {
	t.Helper()
	old := diskpartShutdownInterval
	diskpartShutdownInterval = d
	t.Cleanup(func() { diskpartShutdownInterval = old })
}

// diskpartStartTimeout bounds how long a fixture waits for the fake DiskPart
// callback of a partition call that holds the drive-letter lock.
const diskpartStartTimeout = 10 * time.Second

type diskpartStart int

const (
	diskpartStarted diskpartStart = iota
	diskpartReturnedEarly
	diskpartStartTimedOut
)

// awaitDiskpartStart waits until the fake DiskPart callback signals started,
// the partition call finishes without reaching it (a setup error such as a
// mask or script failure), or timeout passes. When the callback ran and the
// call has finished too, the callback wins, so the caller reads the result
// of the call only after finished is closed.
func awaitDiskpartStart(started, finished <-chan struct{}, timeout time.Duration) diskpartStart {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-started:
		return diskpartStarted
	case <-finished:
		select {
		case <-started:
			return diskpartStarted
		default:
			return diskpartReturnedEarly
		}
	case <-timer.C:
		return diskpartStartTimedOut
	}
}

func TestAwaitDiskpartStartReportsSetupErrorPromptly(t *testing.T) { //nolint:paralleltest // Not parallel: replaces diskpartShutdownInterval.
	setDiskpartShutdownInterval(t, time.Hour)
	lock := fixtureDriveLetterLocker(t.TempDir(), nil)
	readErr := errors.New("injected mask failure")
	started := make(chan struct{})
	finished := make(chan struct{})
	// TempDir calls Fatal on failure, which ends only the calling goroutine,
	// so the scratch directory is made before the worker starts.
	scratch := t.TempDir()
	var firstErr error
	go func() {
		defer close(finished)
		// The mask failure returns before the fake DiskPart callback exists
		// to be called, as every setup error before DiskPart does.
		firstErr = (&attachedDisk{number: 5}).partitionWith(context.Background(), scratch, lock,
			func() (uint32, error) { return 0, readErr },
			func(context.Context, string, ...string) (string, bool, error) {
				close(started)
				return "", false, nil
			})
	}()
	if got := awaitDiskpartStart(started, finished, diskpartStartTimeout); got != diskpartReturnedEarly {
		t.Fatalf("awaitDiskpartStart = %v, want %v", got, diskpartReturnedEarly)
	}
	if !errors.Is(firstErr, readErr) {
		t.Fatalf("partition error = %v, want %v", firstErr, readErr)
	}
}

func setDiskpartShutdownWait(t *testing.T, wait func(time.Duration)) {
	t.Helper()
	old := diskpartShutdownWait
	diskpartShutdownWait = wait
	t.Cleanup(func() { diskpartShutdownWait = old })
}

func TestPartitionHoldsLockAfterDiskpartReturns(t *testing.T) { //nolint:paralleltest // Not parallel: replaces diskpartShutdownInterval.
	for _, tc := range []struct {
		name    string
		runErr  error
		wantErr bool
	}{
		{name: "success"},
		{name: "failure", runErr: errors.New("injected DiskPart failure"), wantErr: true},
		{name: "cancellation", runErr: context.Canceled, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The shutdown interval is a gate the fixture controls, not real time:
			// the first operation stays inside it until the competing attempt has
			// finished, however long the scheduler delays that attempt.
			const interval = 400 * time.Millisecond
			setDiskpartShutdownInterval(t, interval)
			inInterval := make(chan time.Duration, 1)
			releaseInterval := make(chan struct{})
			setDiskpartShutdownWait(t, func(d time.Duration) {
				inInterval <- d
				<-releaseInterval
			})
			lock := fixtureDriveLetterLocker(t.TempDir(), nil)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			first := make(chan error, 1)
			go func() {
				d := &attachedDisk{number: 1}
				first <- d.partitionWith(ctx, t.TempDir(), lock, func() (uint32, error) { return 0, nil },
					func(context.Context, string, ...string) (string, bool, error) {
						return "", true, tc.runErr
					})
			}()
			// Release the gate on every exit path so a failed assertion cannot
			// leave the first operation holding the lock.
			var released atomic.Bool
			release := func() {
				if released.CompareAndSwap(false, true) {
					close(releaseInterval)
				}
			}
			defer release()

			// DiskPart has returned and the first operation waits for the
			// shutdown interval with the lock held.
			select {
			case got := <-inInterval:
				if got != interval {
					t.Fatalf("shutdown wait = %v, want the configured interval %v", got, interval)
				}
			case err := <-first:
				t.Fatalf("first partition returned %v before the shutdown interval", err)
			case <-ctx.Done():
				t.Fatal("first partition never reached the shutdown interval")
			}

			// A waiter canceled during the interval neither reads the mask nor runs
			// DiskPart. The first operation cannot leave the interval until the
			// fixture releases it, so the waiter always ends by its own deadline.
			waitCtx, stop := context.WithTimeout(ctx, 100*time.Millisecond)
			err := (&attachedDisk{number: 2}).partitionWith(waitCtx, t.TempDir(), lock, func() (uint32, error) {
				t.Error("canceled waiter read the drive mask")
				return 0, nil
			}, func(context.Context, string, ...string) (string, bool, error) {
				t.Error("canceled waiter started DiskPart")
				return "", false, nil
			})
			stop()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("canceled waiter error = %v, want deadline exceeded", err)
			}
			select {
			case err := <-first:
				t.Fatalf("first partition returned %v while the fixture still held the shutdown interval", err)
			default:
			}

			// After the interval the next operation takes the lock normally and
			// reads a fresh mask only then.
			release()
			var maskRead, diskpartRan bool
			err = (&attachedDisk{number: 3}).partitionWith(ctx, t.TempDir(), lock, func() (uint32, error) {
				if !released.Load() {
					t.Error("second mask read before the shutdown interval ended")
				}
				maskRead = true
				return 0, nil
			}, func(context.Context, string, ...string) (string, bool, error) {
				diskpartRan = true
				return "", true, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if !maskRead || !diskpartRan {
				t.Fatalf("second partition read the mask = %v and ran DiskPart = %v, want both", maskRead, diskpartRan)
			}
			// The second operation's own shutdown wait returned at once because the
			// gate is already open; drain its report so the channel stays unblocked.
			if firstErr := <-first; (firstErr != nil) != tc.wantErr {
				t.Fatalf("first partition error = %v, want error %v", firstErr, tc.wantErr)
			}
		})
	}
}

func TestPartitionSkipsShutdownWaitBeforeDiskpartStarts(t *testing.T) { //nolint:paralleltest // Not parallel: replaces diskpartShutdownInterval.
	readErr := errors.New("injected mask failure")
	startErr := errors.New("injected DiskPart start failure")
	for _, tc := range []struct {
		name string
		// readMask and run build the fixture; cancel ends the partition context.
		readMask func() (uint32, error)
		run      func(cancel context.CancelFunc) startedToolRunner
		wantErr  error
		wantOut  string
	}{
		{
			name:     "mask failure",
			readMask: func() (uint32, error) { return 0, readErr },
			run: func(context.CancelFunc) startedToolRunner {
				return func(context.Context, string, ...string) (string, bool, error) {
					t.Error("started DiskPart after a mask failure")
					return "", false, nil
				}
			},
			wantErr: readErr,
		},
		{
			name:     "start failure",
			readMask: func() (uint32, error) { return 0, nil },
			run: func(context.CancelFunc) startedToolRunner {
				return func(context.Context, string, ...string) (string, bool, error) {
					return "start diagnostic", false, startErr
				}
			},
			wantErr: startErr,
			wantOut: "start diagnostic",
		},
		{
			name:     "context canceled before the start",
			readMask: func() (uint32, error) { return 0, nil },
			run: func(cancel context.CancelFunc) startedToolRunner {
				return func(ctx context.Context, _ string, _ ...string) (string, bool, error) {
					// The context ends after the lock is held and before the
					// process starts, as exec.Cmd.Start reports it.
					cancel()
					return "", false, ctx.Err()
				}
			},
			wantErr: context.Canceled,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A one-hour interval makes any shutdown wait fail the fixture.
			setDiskpartShutdownInterval(t, time.Hour)
			lock := fixtureDriveLetterLocker(t.TempDir(), nil)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			scratch := t.TempDir()
			done := make(chan error, 1)
			go func() {
				done <- (&attachedDisk{number: 4}).partitionWith(ctx, scratch, lock, tc.readMask, tc.run(cancel))
			}()
			select {
			case err := <-done:
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("partition error = %v, want %v", err, tc.wantErr)
				}
				if tc.wantOut != "" && !strings.Contains(err.Error(), tc.wantOut) {
					t.Fatalf("partition error = %q, want the tool output %q", err, tc.wantOut)
				}
				if tc.name != "mask failure" && !strings.Contains(err.Error(), "imagebuild: partition the image disk") {
					t.Fatalf("partition error = %q, want the partition context", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("partition waited for DiskPart shutdown although DiskPart never started")
			}
			if _, err := os.Stat(filepath.Join(scratch, "diskpart.txt")); tc.name != "mask failure" && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("partition script after the failure: %v", err)
			}

			// The lock is free: the next build takes it and reads a fresh mask.
			var nextMask bool
			err := (&attachedDisk{number: 5}).partitionWith(t.Context(), t.TempDir(), lock, func() (uint32, error) {
				nextMask = true
				return 0, readErr
			}, func(context.Context, string, ...string) (string, bool, error) {
				t.Error("started DiskPart after a mask failure")
				return "", false, nil
			})
			if !errors.Is(err, readErr) || !nextMask {
				t.Fatalf("next partition error = %v after reading the mask = %v, want %v", err, nextMask, readErr)
			}
		})
	}
}

func TestRunToolStartedReportsProcessStart(t *testing.T) {
	t.Parallel()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name        string
		ctx         context.Context
		tool        string
		args        []string
		wantStarted bool
		check       func(error) bool
	}{
		{
			name: "context canceled before the start", ctx: canceled, tool: "cmd.exe", args: []string{"/c", "exit", "0"},
			check: func(err error) bool { return errors.Is(err, context.Canceled) },
		},
		{
			name: "missing executable", ctx: t.Context(), tool: "ownsand-missing-tool.exe",
			check: func(err error) bool { return errors.Is(err, os.ErrNotExist) },
		},
		{
			name: "success", ctx: t.Context(), tool: "cmd.exe", args: []string{"/c", "exit", "0"},
			wantStarted: true, check: func(err error) bool { return err == nil },
		},
		{
			name: "nonzero exit", ctx: t.Context(), tool: "cmd.exe", args: []string{"/c", "exit", "3"},
			wantStarted: true, check: func(err error) bool {
				exitErr, ok := errors.AsType[*exec.ExitError](err)
				return ok && exitErr.ExitCode() == 3
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, started, err := runToolStarted(tc.ctx, tc.tool, tc.args...)
			if started != tc.wantStarted || !tc.check(err) {
				t.Fatalf("runToolStarted = started %v, error %v; want started %v", started, err, tc.wantStarted)
			}
		})
	}
}

// fixtureDriveLetterLocker uses an ordinary temporary directory so Windows
// tests can exercise real file contention without elevation.
func fixtureDriveLetterLocker(dir string, onContention func()) func(context.Context) (func() error, error) {
	return func(ctx context.Context) (func() error, error) {
		handle, err := openPathLockFile(filepath.Join(dir, driveLetterLockFile))
		if err != nil {
			return nil, err
		}
		return lockWindowsFile(ctx, handle, onContention)
	}
}

func TestPartitionRejectsInsecureDriveLetterLockDirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), diskpartStartTimeout)
	defer cancel()
	lock := func(ctx context.Context) (func() error, error) {
		return lockDriveLetters(ctx, dir, discardLogger())
	}
	err := (&attachedDisk{number: 42}).partitionWith(ctx, t.TempDir(), lock, func() (uint32, error) {
		t.Fatal("read the drive mask with an insecure lock directory")
		return 0, nil
	}, func(context.Context, string, ...string) (string, bool, error) {
		t.Fatal("ran DiskPart with an insecure lock directory")
		return "", false, nil
	})
	if err == nil || !strings.Contains(err.Error(), "the image build lock directory must be owned by Administrators") {
		t.Fatalf("partition error = %v, want the lock directory ACL error", err)
	}
}

func protectedDriveLetterLockFixture(t *testing.T) string {
	t.Helper()
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("creating an administrator-owned lock directory requires elevation")
	}
	return filepath.Join(t.TempDir(), "locks")
}

func TestPartitionWithUnavailableTestMutex(t *testing.T) { //nolint:paralleltest // Not parallel: replaces diskpartShutdownInterval.
	dir := protectedDriveLetterLockFixture(t)
	scratch := t.TempDir()
	setDiskpartShutdownInterval(t, time.Millisecond)
	name, err := windows.UTF16PtrFromString(`Local\OwnSand-DriveLetterLock-Test-` + rand.Text())
	if err != nil {
		t.Fatal(err)
	}
	// Keep ownership on this thread while the partition fixture runs on a
	// different thread. The random name confines the mutex to this test.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mutex, err := windows.CreateMutex(nil, true, name)
	if err != nil {
		if mutex != 0 {
			_ = windows.CloseHandle(mutex)
		}
		t.Fatal(err)
	}
	defer windows.CloseHandle(mutex)
	defer windows.ReleaseMutex(mutex)

	ctx, cancel := context.WithTimeout(t.Context(), diskpartStartTimeout)
	defer cancel()
	lock := func(ctx context.Context) (func() error, error) {
		return lockDriveLetters(ctx, dir, discardLogger())
	}
	done := make(chan error, 1)
	diskpartRan := false
	go func() {
		done <- (&attachedDisk{number: 42}).partitionWith(ctx, scratch, lock, func() (uint32, error) {
			return 0, nil
		}, func(_ context.Context, tool string, _ ...string) (string, bool, error) {
			diskpartRan = tool == "diskpart.exe"
			return "", true, nil
		})
	}()
	if err := <-done; err != nil || !diskpartRan {
		t.Fatalf("partition error = %v, ran fake DiskPart = %v", err, diskpartRan)
	}
}

func TestPartitionRejectsDriveLetterLockFileWithIncorrectACL(t *testing.T) {
	t.Parallel()
	dir := protectedDriveLetterLockFixture(t)
	directory, err := openISOLockDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(directory)

	// Create a file with the default inherited ACL and keep it locked so
	// attempting acquisition before validation would enter the wait path.
	release, err := fixtureDriveLetterLocker(dir, nil)(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := release(); err != nil {
			t.Errorf("release the fixture lock: %v", err)
		}
	})
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	lock := func(ctx context.Context) (func() error, error) {
		return lockDriveLetters(ctx, dir, logger)
	}
	ctx, cancel := context.WithTimeout(t.Context(), diskpartStartTimeout)
	defer cancel()
	err = (&attachedDisk{number: 42}).partitionWith(ctx, t.TempDir(), lock, func() (uint32, error) {
		t.Fatal("read the drive mask with an incorrect lock file ACL")
		return 0, nil
	}, func(context.Context, string, ...string) (string, bool, error) {
		t.Fatal("ran DiskPart with an incorrect lock file ACL")
		return "", false, nil
	})
	if err == nil || !strings.Contains(err.Error(), "the drive-letter lock file must be owned by Administrators") {
		t.Fatalf("partition error = %v, want the lock file ACL error", err)
	}
	if logs.Len() != 0 {
		t.Fatalf("partition waited for the lock before checking its ACL: %s", &logs)
	}
}

func TestDriveLetterLockLogsContentionOnce(t *testing.T) {
	t.Parallel()
	dir := protectedDriveLetterLockFixture(t)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	release, err := lockDriveLetters(t.Context(), dir, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := release(); err != nil {
			t.Errorf("release the drive-letter lock: %v", err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	releaseWaiter, err := lockDriveLetters(ctx, dir, logger)
	if releaseWaiter != nil {
		_ = releaseWaiter()
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for the drive-letter lock: got %v, want deadline exceeded", err)
	}
	if got := strings.Count(logs.String(), "waiting for the Windows image build drive-letter lock"); got != 1 {
		t.Fatalf("got %d contention logs, want 1; logs: %s", got, &logs)
	}
}

func TestPartitionWaitsForDriveLetterAssignments(t *testing.T) { //nolint:paralleltest // Not parallel: replaces diskpartShutdownInterval.
	setDiskpartShutdownInterval(t, time.Millisecond)
	for _, tc := range []struct {
		name       string
		failHolder bool
		system     string
		windows    string
	}{
		{name: "fresh mask", system: "X", windows: "W"},
		{name: "holder failure", failHolder: true, system: "Z", windows: "Y"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			holderScratch, waiterScratch, lockDir := t.TempDir(), t.TempDir(), t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			// os.Args[0] can be relative to the directory of the parent, and
			// Windows resolves a relative path against cmd.Dir.
			executable, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestDriveLetterLockHolder$", "-test.v")
			cmd.Dir = holderScratch
			cmd.Env = append(os.Environ(), driveLetterHolderEnv+"="+lockDir,
				driveLetterHolderFailure+"="+strconv.FormatBool(tc.failHolder))
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			holderDone := make(chan struct{})
			var holderErr error
			go func() {
				holderErr = cmd.Wait()
				close(holderDone)
			}()
			defer func() {
				cancel()
				<-holderDone
			}()
			ready := filepath.Join(holderScratch, "ready")
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				select {
				case <-holderDone:
					t.Fatalf("holder exited before assigning drive letters: %v\n%s", holderErr, &output)
				case <-ctx.Done():
					t.Fatal("holder did not reach DiskPart")
				case <-time.After(10 * time.Millisecond):
				}
			}

			// Cancel the first waiter only after it found the lock held, so
			// its context cannot end before the attempt.
			waiter := &attachedDisk{number: 43}
			waitCtx, stop := context.WithCancel(ctx)
			defer stop()
			var canceledContended atomic.Bool
			cancelLock := fixtureDriveLetterLocker(lockDir, func() {
				canceledContended.Store(true)
				stop()
			})
			err = waiter.partitionWith(waitCtx, waiterScratch, cancelLock, func() (uint32, error) {
				t.Error("canceled waiter read the drive mask")
				return 0, nil
			}, func(context.Context, string, ...string) (string, bool, error) {
				t.Error("canceled waiter started DiskPart")
				return "", false, nil
			})
			if !canceledContended.Load() {
				t.Fatalf("canceled waiter returned %v without finding the lock held", err)
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled waiter error = %v, want canceled", err)
			}

			contended := make(chan struct{})
			waitLock := fixtureDriveLetterLocker(lockDir, func() {
				select {
				case <-contended:
				default:
					close(contended)
				}
			})
			var released atomic.Bool
			waiterDone := make(chan struct{})
			var waiterErr error
			go func() {
				defer close(waiterDone)
				waiterErr = waiter.partitionWith(ctx, waiterScratch, waitLock, func() (uint32, error) {
					if !released.Load() {
						t.Error("waiter read the drive mask before the holder was released")
					}
					_, err := os.Stat(filepath.Join(holderScratch, "assigned"))
					if errors.Is(err, os.ErrNotExist) {
						return 0, nil
					}
					return firstDrivePairMask, err
				}, func(_ context.Context, tool string, args ...string) (string, bool, error) {
					script, err := os.ReadFile(args[1])
					if err == nil && (tool != "diskpart.exe" || args[0] != "/s" ||
						!bytes.Equal(script, []byte(diskpartScript(43, tc.system, tc.windows)))) {
						err = fmt.Errorf("unexpected second partition script: %s", script)
					}
					return "", true, err
				})
			}()
			defer func() {
				cancel()
				<-waiterDone
			}()
			const contentionTimeout = 10 * time.Second
			select {
			case <-contended:
			case <-waiterDone:
				t.Fatalf("waiter returned while the holder was still in DiskPart: %v", waiterErr)
			case <-time.After(contentionTimeout):
				t.Fatalf("waiter did not find the lock held within %v", contentionTimeout)
			}
			released.Store(true)
			if _, err := stdin.Write([]byte{1}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-waiterDone:
				if waiterErr != nil {
					t.Fatal(waiterErr)
				}
			case <-holderDone:
				t.Fatalf("holder exited before the waiter completed: %v\n%s", holderErr, &output)
			}
			if waiter.System != tc.system+":" || waiter.Windows != tc.windows+":" {
				t.Fatalf("waiter selected %s and %s", waiter.System, waiter.Windows)
			}
			if _, err := stdin.Write([]byte{1}); err != nil {
				t.Fatal(err)
			}
			<-holderDone
			if holderErr != nil {
				t.Fatalf("holder failed: %v\n%s", holderErr, &output)
			}
		})
	}
}

func TestPartitionRequiresTwoFreeDriveLetters(t *testing.T) { //nolint:paralleltest // Not parallel: replaces diskpartShutdownInterval.
	setDiskpartShutdownInterval(t, time.Hour)
	lock := fixtureDriveLetterLocker(t.TempDir(), nil)
	disk := &attachedDisk{number: 42}
	err := disk.partitionWith(context.Background(), t.TempDir(), lock, func() (uint32, error) {
		return ^uint32(1 << ('Z' - 'A')), nil
	}, func(context.Context, string, ...string) (string, bool, error) {
		t.Fatal("started DiskPart with only one free letter")
		return "", false, nil
	})
	if err == nil || err.Error() != "imagebuild: no free drive letters for the image partitions" {
		t.Fatalf("partition error = %v, want insufficient drive letters", err)
	}
}
