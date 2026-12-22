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

// expiringContext is a context whose deadline passes only when the test closes
// expire. The timer of context.WithTimeout starts before the host tool process,
// so a slow process start could use the whole budget before the child is ready.
type expiringContext struct {
	// Context supplies values only. Done and Err are this context's own: if
	// Done returned the embedded channel, a derived context would copy the
	// embedded context's error instead of context.DeadlineExceeded.
	context.Context
	expire chan struct{}
}

func (c expiringContext) Done() <-chan struct{} { return c.expire }

func (c expiringContext) Err() error {
	select {
	case <-c.expire:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func TestWindowsHostToolInterruption(t *testing.T) {
	t.Parallel()
	const (
		// readinessTimeout bounds only the start of the synthetic child.
		readinessTimeout = time.Minute
		// returnTimeout bounds the return of the adapter after the child is
		// ready. It covers the DiskPart shutdown wait of the disk tool, and it
		// is shorter than the child's sleep, so a child that the interruption
		// does not end fails the test.
		returnTimeout = 45 * time.Second
	)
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

				base := expiringContext{Context: t.Context(), expire: make(chan struct{})}
				ctx, cancel := context.WithCancelCause(base)
				interrupt := errors.New("test interrupt after readiness")

				run := func() error {
					if adapter == "PowerShell" {
						_, err := powershell(ctx, script)
						return err
					}
					disk := &attachedDisk{number: 42}
					// The named mutex is machine-wide, but t.TempDir() base names are
					// per-process sequence numbers that repeat across test processes.
					// The process ID separates concurrent test processes and tc.name
					// separates the parallel subtests of one process.
					mutex := `Local\Delino.OwnSand.Test.HostTool.` + strconv.Itoa(os.Getpid()) + "." + tc.name
					return disk.partitionWith(ctx, scratch, mutex, func() (uint32, error) {
						return 0, nil
					}, func(ctx context.Context, _ string, _ ...string) (string, bool, error) {
						return runToolStarted(ctx, `WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-NonInteractive", "-Command", script)
					})
				}
				var err error
				returned := make(chan struct{})
				go func() {
					defer close(returned)
					err = run()
				}()
				// A failed wait must not leave the child running in scratch.
				t.Cleanup(func() {
					cancel(nil)
					<-returned
				})

				startup := time.NewTimer(readinessTimeout)
				defer startup.Stop()
				poll := time.NewTicker(10 * time.Millisecond)
				defer poll.Stop()
				for waiting := true; waiting; {
					select {
					case <-returned:
						waiting = false
					case <-poll.C:
						_, statErr := os.Stat(ready)
						waiting = statErr != nil
					case <-startup.C:
						t.Fatalf("startup: host tool did not signal readiness within %v", readinessTimeout)
					}
				}
				// A child that exits can return before a poll sees its marker.
				if _, statErr := os.Stat(ready); statErr != nil {
					<-returned
					t.Fatalf("startup: host tool returned without signaling readiness: %v (tool error: %v)", statErr, err)
				}

				switch tc.wantErr {
				case context.Canceled:
					cancel(interrupt)
				case context.DeadlineExceeded:
					close(base.expire)
				}
				select {
				case <-returned:
				case <-time.After(returnTimeout):
					t.Fatalf("interruption: host tool did not return within %v after readiness (want %v)", returnTimeout, tc.wantErr)
				}
				if adapter == "disk tool" {
					if _, statErr := os.Stat(filepath.Join(scratch, "diskpart.txt")); !errors.Is(statErr, os.ErrNotExist) {
						t.Errorf("check partition script cleanup: %v", statErr)
					}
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
