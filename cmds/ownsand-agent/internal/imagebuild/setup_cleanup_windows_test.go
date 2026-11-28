// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestFinishWindowsBuildSetupCleanup(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name            string
		delayedSetup    bool
		blockedAnswer   string
		exitUnconfirmed bool
	}{
		{name: "delayed setup", delayedSetup: true},
		{name: "first answer file blocked", blockedAnswer: setupAnswerPaths[0]},
		{name: "second answer file blocked", blockedAnswer: setupAnswerPaths[1]},
		{name: "already absent"},
		{name: "unconfirmed exit", exitUnconfirmed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			win := filepath.Join(root, "Test Windows")
			setup := filepath.Join(win, setupCompletePath)
			answers := []string{filepath.Join(win, setupAnswerPaths[0]), filepath.Join(win, setupAnswerPaths[1])}
			current := filepath.Join(root, "installed-image")
			staged := filepath.Join(root, "staged-image")
			writeCleanupFixture(t, current, "previous")
			writeCleanupFixture(t, staged, "staged")
			if tc.delayedSetup {
				writeCleanupFixture(t, setup, "synthetic setup script")
				writeCleanupFixture(t, answers[0], "synthetic answer file")
			}
			if tc.blockedAnswer != "" {
				path := filepath.Join(win, tc.blockedAnswer)
				writeCleanupFixture(t, path, "synthetic answer file")
				name, err := windows.UTF16PtrFromString(path)
				if err != nil {
					t.Fatal(err)
				}
				handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ,
					nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = windows.CloseHandle(handle) })
			}

			var steps []string
			var pendingSetupProbes int
			var cleanupDeadline time.Time
			run := func(ctx context.Context, command []string) (int64, error) {
				if slices.Equal(command, shutdownCommand) {
					for _, path := range append([]string{setup}, answers...) {
						if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
							t.Errorf("shutdown before confirming absence of %s: %v", path, err)
						}
					}
					steps = append(steps, "shutdown")
					return 0, nil
				}
				deadline, ok := ctx.Deadline()
				if !ok {
					t.Fatal("setup cleanup command has no deadline")
				}
				if cleanupDeadline.IsZero() {
					cleanupDeadline = deadline
				} else if !deadline.Equal(cleanupDeadline) {
					t.Errorf("cleanup deadline changed from %v to %v", cleanupDeadline, deadline)
				}
				// Run the same PowerShell arguments as the guest helper with
				// a synthetic Windows directory, independent of the host OS files.
				ps := filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`)
				cmd := exec.CommandContext(ctx, ps, command[1:]...)
				cmd.Env = append(os.Environ(), "WINDIR="+win)
				output, err := cmd.CombinedOutput()
				if len(output) != 0 {
					t.Errorf("unexpected setup cleanup script output: %q", output)
				}
				if err == nil {
					return 0, nil
				}
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatalf("run setup cleanup fixture: %v", err)
				}
				if exit.ExitCode() == setupPathPresent && strings.Contains(command[len(command)-1], setupCompletePath) {
					pendingSetupProbes++
					if err := os.Remove(setup); err != nil {
						t.Fatal(err)
					}
					if _, err := os.Stat(answers[0]); err != nil {
						t.Fatalf("answer file should stay until the setup script disappears: %v", err)
					}
				}
				return int64(exit.ExitCode()), nil
			}
			exitErr := errors.New("exit unconfirmed")
			waitExit := func(context.Context, time.Duration) error {
				steps = append(steps, "confirm exit")
				if tc.exitUnconfirmed {
					return exitErr
				}
				return nil
			}
			publish := func() error {
				steps = append(steps, "publish")
				return os.WriteFile(current, []byte("replacement"), 0o600)
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			err := finishWindowsBuild(t.Context(), logger, run, waitExit, publish)

			wantSteps := []string{"shutdown", "confirm exit", "publish"}
			wantImage := "replacement"
			switch {
			case tc.blockedAnswer != "":
				if err == nil || !strings.Contains(err.Error(), `Windows setup cleanup: remove and verify %WINDIR%\`+tc.blockedAnswer) ||
					!strings.Contains(err.Error(), "path remains after removal attempt") {
					t.Fatalf("expected cleanup failure for the locked answer file, got %v", err)
				}
				wantSteps = nil
				wantImage = "previous"
			case tc.exitUnconfirmed:
				if !errors.Is(err, exitErr) {
					t.Fatalf("expected unconfirmed exit, got %v", err)
				}
				wantSteps = wantSteps[:2]
				wantImage = "previous"
			case err != nil:
				t.Fatalf("expected a successful cleanup and publication, got %v", err)
			}
			if !slices.Equal(steps, wantSteps) {
				t.Errorf("build steps = %v, want %v", steps, wantSteps)
			}
			got, err := os.ReadFile(current)
			if err != nil || string(got) != wantImage {
				t.Errorf("installed image marker = %q, error = %v, want %q", got, err, wantImage)
			}
			if tc.blockedAnswer != "" {
				got, err := os.ReadFile(staged)
				if err != nil || string(got) != "staged" {
					t.Errorf("failed staging marker = %q, error = %v", got, err)
				}
			}
			if tc.delayedSetup && pendingSetupProbes != 1 {
				t.Errorf("probes that observed setup still present = %d, want 1", pendingSetupProbes)
			}
		})
	}
}

func TestFinishWindowsBuildSetupCleanupInterrupted(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		code int64
		err  error
	}{
		{name: "canceled", code: setupPathPresent, err: context.Canceled},
		{name: "setup never disappears", code: setupPathPresent, err: context.DeadlineExceeded},
		{name: "lookup failed", code: setupPathLookupFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.err == context.DeadlineExceeded {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, 50*time.Millisecond)
				defer stop()
			}

			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			err := finishWindowsBuild(ctx, logger, func(ctx context.Context, command []string) (int64, error) {
				if !strings.Contains(command[len(command)-1], setupCompletePath) {
					t.Fatalf("ran another command before setup cleanup finished: %v", command[0])
				}
				if tc.err == context.Canceled {
					cancel()
					<-ctx.Done()
				}
				return tc.code, nil
			}, func(context.Context, time.Duration) error {
				t.Fatal("waited for VM exit after failed setup cleanup")
				return nil
			}, func() error {
				t.Fatal("published the image after failed setup cleanup")
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), `Windows setup cleanup: wait for %WINDIR%\`+setupCompletePath) {
				t.Fatalf("expected setup script cleanup failure, got %v", err)
			}
			if tc.err != nil && !errors.Is(err, tc.err) {
				t.Errorf("expected %v, got %v", tc.err, err)
			}
			if tc.code == setupPathLookupFailed && !strings.Contains(err.Error(), "path lookup failed") {
				t.Errorf("expected lookup failure, got %v", err)
			}
		})
	}
}

func writeCleanupFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}
