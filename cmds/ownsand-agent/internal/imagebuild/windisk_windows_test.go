// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	driveLetterHolderEnv     = "OWNSAND_TEST_DRIVE_LETTER_MUTEX"
	driveLetterHolderFailure = "OWNSAND_TEST_DISKPART_FAILURE"
	firstDrivePairMask       = 1<<('Z'-'A') | 1<<('Y'-'A')
)

func TestDriveLetterMutexHolder(t *testing.T) {
	name := os.Getenv(driveLetterHolderEnv)
	if name == "" {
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
	err = disk.partitionWith(context.Background(), scratch, name, func() (uint32, error) {
		return 0, nil
	}, func(_ context.Context, tool string, args ...string) (string, error) {
		script, err := os.ReadFile(args[1])
		if err != nil {
			return "", err
		}
		if tool != "diskpart.exe" || args[0] != "/s" || !bytes.Equal(script, []byte(diskpartScript(42, "Z", "Y"))) {
			return "", errors.New("unexpected first partition command")
		}
		if err := os.WriteFile("ready", nil, 0o600); err != nil {
			return "", err
		}
		if _, err := io.ReadFull(os.Stdin, release[:]); err != nil {
			return "", err
		}
		if os.Getenv(driveLetterHolderFailure) == "true" {
			return "injected tool output", exitErr
		}
		// Simulate DiskPart making the selected letters visible before exit.
		return "", os.WriteFile("assigned", nil, 0o600)
	})
	if os.Getenv(driveLetterHolderFailure) == "true" {
		if !errors.Is(err, exitErr) || !strings.Contains(err.Error(), "injected tool output") {
			t.Fatalf("partition error = %v, want injected DiskPart failure and output", err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	// Stay alive until the waiter finishes, so process exit cannot release
	// the mutex on behalf of a partition call that failed to release it.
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

func TestDiskpartShutdownIntervalDefault(t *testing.T) {
	if diskpartShutdownInterval != 15*time.Second {
		t.Fatalf("diskpartShutdownInterval = %v, want 15s", diskpartShutdownInterval)
	}
}

// diskpartStartTimeout bounds how long a fixture waits for the fake DiskPart
// callback of a partition call that holds the drive-letter mutex.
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

func TestAwaitDiskpartStart(t *testing.T) {
	const short = 50 * time.Millisecond
	closed := func() chan struct{} {
		c := make(chan struct{})
		close(c)
		return c
	}
	for _, tc := range []struct {
		name              string
		started, finished <-chan struct{}
		want              diskpartStart
	}{
		{name: "started", started: closed(), finished: make(chan struct{}), want: diskpartStarted},
		{name: "started and finished", started: closed(), finished: closed(), want: diskpartStarted},
		{name: "finished without starting", started: make(chan struct{}), finished: closed(), want: diskpartReturnedEarly},
		{name: "never ready", started: make(chan struct{}), finished: make(chan struct{}), want: diskpartStartTimedOut},
	} {
		t.Run(tc.name, func(t *testing.T) {
			begin := time.Now()
			if got := awaitDiskpartStart(tc.started, tc.finished, short); got != tc.want {
				t.Fatalf("awaitDiskpartStart = %v, want %v", got, tc.want)
			}
			if tc.want != diskpartStartTimedOut {
				if elapsed := time.Since(begin); elapsed >= short {
					t.Fatalf("awaitDiskpartStart took %v, want a prompt result before the %v timeout", elapsed, short)
				}
			}
		})
	}
}

func TestAwaitDiskpartStartReportsSetupErrorPromptly(t *testing.T) {
	setDiskpartShutdownInterval(t, time.Hour)
	name := fmt.Sprintf(`Local\Delino.OwnSand.Test.DriveLetters.%d.%d`, os.Getpid(), time.Now().UnixNano())
	readErr := errors.New("injected mask failure")
	started := make(chan struct{})
	finished := make(chan struct{})
	var firstErr error
	go func() {
		defer close(finished)
		// The mask failure returns before the fake DiskPart callback exists
		// to be called, as every setup error before DiskPart does.
		firstErr = (&attachedDisk{number: 5}).partitionWith(context.Background(), t.TempDir(), name,
			func() (uint32, error) { return 0, readErr },
			func(context.Context, string, ...string) (string, error) {
				close(started)
				return "", nil
			})
	}()
	if got := awaitDiskpartStart(started, finished, diskpartStartTimeout); got != diskpartReturnedEarly {
		t.Fatalf("awaitDiskpartStart = %v, want %v", got, diskpartReturnedEarly)
	}
	if !errors.Is(firstErr, readErr) {
		t.Fatalf("partition error = %v, want %v", firstErr, readErr)
	}
}

func TestPartitionHoldsMutexAfterDiskpartReturns(t *testing.T) {
	for _, tc := range []struct {
		name    string
		runErr  error
		wantErr bool
	}{
		{name: "success"},
		{name: "failure", runErr: errors.New("injected DiskPart failure"), wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const interval = 400 * time.Millisecond
			setDiskpartShutdownInterval(t, interval)
			name := fmt.Sprintf(`Local\Delino.OwnSand.Test.DriveLetters.%d.%d`, os.Getpid(), time.Now().UnixNano())
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			var returned time.Time
			var firstErr error
			started := make(chan struct{})
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				d := &attachedDisk{number: 1}
				firstErr = d.partitionWith(ctx, t.TempDir(), name, func() (uint32, error) { return 0, nil },
					func(context.Context, string, ...string) (string, error) {
						close(started)
						returned = time.Now()
						return "", tc.runErr
					})
			}()
			// Join the first call before the temporary directories go away,
			// also when a check below fails. The call ends after the interval.
			defer func() {
				cancel()
				<-finished
			}()
			switch awaitDiskpartStart(started, finished, diskpartStartTimeout) {
			case diskpartStarted:
			case diskpartReturnedEarly:
				t.Fatalf("first partition returned before DiskPart started: %v", firstErr)
			case diskpartStartTimedOut:
				t.Fatalf("first partition did not start DiskPart within %v", diskpartStartTimeout)
			}

			// A waiter canceled during the interval neither reads the mask nor runs DiskPart.
			waitCtx, stop := context.WithTimeout(ctx, 100*time.Millisecond)
			err := (&attachedDisk{number: 2}).partitionWith(waitCtx, t.TempDir(), name, func() (uint32, error) {
				t.Error("canceled waiter read the drive mask")
				return 0, nil
			}, func(context.Context, string, ...string) (string, error) {
				t.Error("canceled waiter started DiskPart")
				return "", nil
			})
			stop()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("canceled waiter error = %v, want deadline exceeded", err)
			}

			var secondStart time.Time
			var maskReadAt time.Time
			err = (&attachedDisk{number: 3}).partitionWith(ctx, t.TempDir(), name, func() (uint32, error) {
				maskReadAt = time.Now()
				return 0, nil
			}, func(context.Context, string, ...string) (string, error) {
				secondStart = time.Now()
				return "", nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if gap := secondStart.Sub(returned); gap < interval {
				t.Fatalf("second DiskPart started %v after the first returned, want at least %v", gap, interval)
			}
			if gap := maskReadAt.Sub(returned); gap < interval {
				t.Fatalf("second mask read %v after the first DiskPart returned, want at least %v", gap, interval)
			}
			<-finished
			if (firstErr != nil) != tc.wantErr {
				t.Fatalf("first partition error = %v, want error %v", firstErr, tc.wantErr)
			}
		})
	}
}

func TestPartitionSkipsShutdownWaitBeforeDiskpartStarts(t *testing.T) {
	setDiskpartShutdownInterval(t, time.Hour)
	name := fmt.Sprintf(`Local\Delino.OwnSand.Test.DriveLetters.%d.%d`, os.Getpid(), time.Now().UnixNano())
	readErr := errors.New("injected mask failure")
	done := make(chan error, 1)
	go func() {
		done <- (&attachedDisk{number: 4}).partitionWith(context.Background(), t.TempDir(), name,
			func() (uint32, error) { return 0, readErr },
			func(context.Context, string, ...string) (string, error) {
				t.Error("started DiskPart after a mask failure")
				return "", nil
			})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, readErr) {
			t.Fatalf("partition error = %v, want %v", err, readErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("partition waited for DiskPart shutdown although DiskPart never started")
	}
}

func TestPartitionWaitsForDriveLetterAssignments(t *testing.T) {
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
			holderScratch, waiterScratch := t.TempDir(), t.TempDir()
			name := fmt.Sprintf(`Local\Delino.OwnSand.Test.DriveLetters.%d.%d`, os.Getpid(), time.Now().UnixNano())
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDriveLetterMutexHolder$", "-test.v")
			cmd.Dir = holderScratch
			cmd.Env = append(os.Environ(), driveLetterHolderEnv+"="+name,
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

			waiter := &attachedDisk{number: 43}
			waitCtx, stop := context.WithTimeout(ctx, 150*time.Millisecond)
			err = waiter.partitionWith(waitCtx, waiterScratch, name, func() (uint32, error) {
				t.Error("canceled waiter read the drive mask")
				return 0, nil
			}, func(context.Context, string, ...string) (string, error) {
				t.Error("canceled waiter started DiskPart")
				return "", nil
			})
			stop()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("canceled waiter error = %v, want deadline exceeded", err)
			}

			waiterDone := make(chan struct{})
			var waiterErr error
			go func() {
				defer close(waiterDone)
				waiterErr = waiter.partitionWith(ctx, waiterScratch, name, func() (uint32, error) {
					_, err := os.Stat(filepath.Join(holderScratch, "assigned"))
					if errors.Is(err, os.ErrNotExist) {
						return 0, nil
					}
					return firstDrivePairMask, err
				}, func(_ context.Context, tool string, args ...string) (string, error) {
					script, err := os.ReadFile(args[1])
					if err == nil && (tool != "diskpart.exe" || args[0] != "/s" ||
						!bytes.Equal(script, []byte(diskpartScript(43, tc.system, tc.windows)))) {
						err = fmt.Errorf("unexpected second partition script: %s", script)
					}
					return "", err
				})
			}()
			defer func() {
				cancel()
				<-waiterDone
			}()
			select {
			case <-waiterDone:
				t.Fatalf("waiter returned while the holder was still in DiskPart: %v", waiterErr)
			case <-time.After(150 * time.Millisecond):
			}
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

func TestPartitionRequiresTwoFreeDriveLetters(t *testing.T) {
	setDiskpartShutdownInterval(t, time.Hour)
	name := fmt.Sprintf(`Local\Delino.OwnSand.Test.DriveLetters.%d.%d`, os.Getpid(), time.Now().UnixNano())
	disk := &attachedDisk{number: 42}
	err := disk.partitionWith(context.Background(), t.TempDir(), name, func() (uint32, error) {
		return ^uint32(1 << ('Z' - 'A')), nil
	}, func(context.Context, string, ...string) (string, error) {
		t.Fatal("started DiskPart with only one free letter")
		return "", nil
	})
	if err == nil || err.Error() != "imagebuild: no free drive letters for the image partitions" {
		t.Fatalf("partition error = %v, want insufficient drive letters", err)
	}
}
