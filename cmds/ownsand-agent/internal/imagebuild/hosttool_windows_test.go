// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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
					mutex := `Local\Delino.OwnSand.Test.HostTool.` + filepath.Base(t.TempDir()) + tc.name
					err = disk.partitionWith(ctx, scratch, mutex, func() (uint32, error) {
						return 0, nil
					}, func(ctx context.Context, _ string, _ ...string) (string, error) {
						return runTool(ctx, `WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-NonInteractive", "-Command", script)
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

func TestRunWindowsCommandReportsWhetherTheToolStarted(t *testing.T) {
	t.Parallel()
	system32 := filepath.Join(os.Getenv("SystemRoot"), "System32")
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name        string
		ctx         context.Context
		exe         string
		args        []string
		wantStarted bool
		wantErr     error
	}{
		{name: "success", ctx: t.Context(), exe: filepath.Join(system32, "cmd.exe"), args: []string{"/c", "exit 0"}, wantStarted: true},
		{name: "exit failure", ctx: t.Context(), exe: filepath.Join(system32, "cmd.exe"), args: []string{"/c", "exit 23"}, wantStarted: true},
		{name: "canceled before start", ctx: canceled, exe: filepath.Join(system32, "cmd.exe"), args: []string{"/c", "exit 0"}, wantErr: context.Canceled},
		{name: "launch failure", ctx: t.Context(), exe: filepath.Join(t.TempDir(), "missing.exe")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := runWindowsCommand(tc.ctx, exec.CommandContext(tc.ctx, tc.exe, tc.args...))
			if got := toolStarted(err); got != tc.wantStarted {
				t.Fatalf("toolStarted(%v) = %v, want %v", err, got, tc.wantStarted)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want it to wrap %v", err, tc.wantErr)
			}
			if tc.name == "launch failure" && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("error = %v, want it to wrap the launch error", err)
			}
			if tc.name == "exit failure" {
				if _, ok := errors.AsType[*exec.ExitError](err); !ok {
					t.Fatalf("error = %v, want an exit error", err)
				}
			}
		})
	}
}
