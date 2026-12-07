// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWindowsHostToolInterruption(t *testing.T) {
	t.Parallel()
	for _, adapter := range []string{"PowerShell", "disk tool"} {
		for _, tc := range []struct {
			name    string
			wantErr error
		}{
			{name: "cancel", wantErr: context.Canceled},
			{name: "deadline", wantErr: context.DeadlineExceeded},
			{name: "nonzero exit"},
		} {
			t.Run(adapter+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				scratch := t.TempDir()
				ready := filepath.Join(scratch, "ready")
				const diagnostic = "host-tool diagnostic"
				script := "[Console]::Error.WriteLine('" + diagnostic + "'); " +
					"[Console]::Error.Flush(); [IO.File]::WriteAllText(" + psText(ready) + ", 'ready'); "
				if tc.wantErr == nil {
					script += "exit 23"
				} else {
					script += "Start-Sleep -Seconds 60"
				}

				timeout := 30 * time.Second
				if tc.wantErr == context.DeadlineExceeded {
					timeout = 10 * time.Second
				}
				deadlineCtx, stop := context.WithTimeout(t.Context(), timeout)
				defer stop()
				ctx, cancel := context.WithCancelCause(deadlineCtx)
				defer cancel(nil)
				interrupt := errors.New("test interrupt after readiness")
				if tc.wantErr == context.Canceled {
					go func() {
						ticker := time.NewTicker(10 * time.Millisecond)
						defer ticker.Stop()
						for {
							select {
							case <-ctx.Done():
								return
							case <-ticker.C:
								if _, err := os.Stat(ready); err == nil {
									cancel(interrupt)
									return
								}
							}
						}
					}()
				}

				var err error
				if adapter == "PowerShell" {
					_, err = powershell(ctx, script)
				} else {
					disk := &attachedDisk{number: 42}
					// The named mutex is machine-wide, but t.TempDir() base names are
					// per-process sequence numbers that repeat across test processes.
					// The process ID separates concurrent test processes and tc.name
					// separates the parallel subtests of one process.
					mutex := `Local\Delino.OwnSand.Test.HostTool.` + strconv.Itoa(os.Getpid()) + "." + tc.name
					err = disk.partitionWith(ctx, scratch, mutex, func() (uint32, error) {
						return 0, nil
					}, func(ctx context.Context, _ string, _ ...string) (string, bool, error) {
						return runToolStarted(ctx, `WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-NonInteractive", "-Command", script)
					})
					if _, statErr := os.Stat(filepath.Join(scratch, "diskpart.txt")); !errors.Is(statErr, os.ErrNotExist) {
						t.Errorf("check partition script cleanup: %v", statErr)
					}
				}
				if _, statErr := os.Stat(ready); statErr != nil {
					t.Fatalf("host tool did not signal readiness: %v (tool error: %v)", statErr, err)
				}
				exitErr, ok := errors.AsType[*exec.ExitError](err)
				if !ok || !strings.Contains(err.Error(), diagnostic) {
					t.Fatalf("expected the exit error and diagnostic, got %v", err)
				}
				if tc.wantErr == nil {
					if exitErr.ExitCode() != 23 || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("expected ordinary exit 23, got %v", err)
					}
				} else if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected %v, got %v", tc.wantErr, err)
				}
				if tc.wantErr == context.Canceled && !errors.Is(err, interrupt) {
					t.Fatalf("expected the interrupt cause, got %v", err)
				}
			})
		}
	}
}
