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
			defer cancel()
			var returned time.Time
			first := make(chan error, 1)
			started := make(chan struct{})
			go func() {
				d := &attachedDisk{number: 1}
				first <- d.partitionWith(ctx, t.TempDir(), name, func() (uint32, error) { return 0, nil },
					func(context.Context, string, ...string) (string, error) {
						close(started)
						returned = time.Now()
						return "", tc.runErr
					})
			}()
			<-started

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
			if firstErr := <-first; (firstErr != nil) != tc.wantErr {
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

func TestPartitionSkipsShutdownWaitWhenDiskpartDoesNotStart(t *testing.T) {
	setDiskpartShutdownInterval(t, time.Hour)
	launchErr := errors.New("injected launch failure")
	for _, tc := range []struct {
		name string
		run  func(ctx context.Context, cancel context.CancelFunc) (string, error)
		want error
	}{
		{
			name: "launch failure",
			run: func(context.Context, context.CancelFunc) (string, error) {
				return "", &toolNotStartedError{err: launchErr}
			},
			want: launchErr,
		},
		{
			name: "canceled before start",
			run: func(ctx context.Context, cancel context.CancelFunc) (string, error) {
				cancel()
				// The real runner: CommandContext refuses to start a process
				// when the context has already ended.
				return runTool(ctx, `WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-NonInteractive", "-Command", "exit 0")
			},
			want: context.Canceled,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			name := fmt.Sprintf(`Local\Delino.OwnSand.Test.DriveLetters.%d.%d`, os.Getpid(), time.Now().UnixNano())
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- (&attachedDisk{number: 5}).partitionWith(ctx, t.TempDir(), name, func() (uint32, error) { return 0, nil },
					func(ctx context.Context, _ string, _ ...string) (string, error) { return tc.run(ctx, cancel) })
			}()
			select {
			case err := <-done:
				if !errors.Is(err, tc.want) {
					t.Fatalf("partition error = %v, want %v", err, tc.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("partition waited for DiskPart shutdown although DiskPart never started")
			}
			// The mutex is free again: a later build takes it at once.
			again := make(chan error, 1)
			go func() {
				again <- (&attachedDisk{number: 6}).partitionWith(context.Background(), t.TempDir(), name,
					func() (uint32, error) { return 0, errors.New("mask read reached") },
					func(context.Context, string, ...string) (string, error) { return "", nil })
			}()
			select {
			case err := <-again:
				if err == nil || err.Error() != "mask read reached" {
					t.Fatalf("second partition error = %v, want the mask read", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the drive-letter mutex stayed held after DiskPart did not start")
			}
		})
	}
}

func TestPartitionKeepsShutdownWaitAfterStartedDiskpartIsCanceled(t *testing.T) {
	const interval = 300 * time.Millisecond
	setDiskpartShutdownInterval(t, interval)
	name := fmt.Sprintf(`Local\Delino.OwnSand.Test.DriveLetters.%d.%d`, os.Getpid(), time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var returned time.Time
	err := (&attachedDisk{number: 7}).partitionWith(ctx, t.TempDir(), name, func() (uint32, error) { return 0, nil },
		func(context.Context, string, ...string) (string, error) {
			// DiskPart started, then the context ended and killed it.
			cancel()
			returned = time.Now()
			return "", context.Canceled
		})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("partition error = %v, want canceled", err)
	}
	if wait := time.Since(returned); wait < interval {
		t.Fatalf("partition returned %v after DiskPart, want at least %v", wait, interval)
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
