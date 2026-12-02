// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// fakeGuest simulates the guest file system for the cmd.exe commands of
// cleanupSetupFiles. It parses the exact commands the builder sends.
type fakeGuest struct {
	// present holds the paths that exist.
	present map[string]bool
	// probesUntilGone makes a path disappear after that many probes of it,
	// like a SetupComplete.cmd that deletes itself later.
	probesUntilGone map[string]int
	// undeletable lists paths that a delete leaves in place.
	undeletable map[string]bool
	// deleteExit is the exit code of every delete command.
	deleteExit int64
	// probeErr and probeExit make the probe of one path fail.
	probeErr  map[string]error
	probeExit map[string]int64
	// calls records "probe <path>" and "delete <path>" in order.
	calls []string
}

func (g *fakeGuest) run(_ context.Context, command []string) (int64, error) {
	if len(command) != 3 || command[0] != `C:\Windows\System32\cmd.exe` || command[1] != "/c" {
		return 0, fmt.Errorf("unexpected guest command %q", command)
	}
	switch line := command[2]; {
	case strings.HasPrefix(line, "if exist "):
		path, _, _ := strings.Cut(strings.TrimPrefix(line, "if exist "), " ")
		g.calls = append(g.calls, "probe "+path)
		if err := g.probeErr[path]; err != nil {
			return 0, err
		}
		if code, ok := g.probeExit[path]; ok {
			return code, nil
		}
		if n, ok := g.probesUntilGone[path]; ok {
			if n <= 0 {
				delete(g.present, path)
			}
			g.probesUntilGone[path] = n - 1
		}
		if g.present[path] {
			return setupProbePresent, nil
		}
		return setupProbeAbsent, nil
	case strings.HasPrefix(line, "del /f /q "):
		path, _, _ := strings.Cut(strings.TrimPrefix(line, "del /f /q "), " ")
		g.calls = append(g.calls, "delete "+path)
		if !g.undeletable[path] {
			delete(g.present, path)
		}
		return g.deleteExit, nil
	}
	return 0, fmt.Errorf("unexpected guest command %q", command)
}

func newFakeGuest(present ...string) *fakeGuest {
	g := &fakeGuest{
		present: map[string]bool{}, probesUntilGone: map[string]int{}, undeletable: map[string]bool{},
		probeErr: map[string]error{}, probeExit: map[string]int64{},
	}
	for _, p := range present {
		g.present[p] = true
	}
	return g
}

var (
	cleanupScript  = windowsSetupCleanupTargets.Script
	cleanupAnswer1 = windowsSetupCleanupTargets.Answers[0]
	cleanupAnswer2 = windowsSetupCleanupTargets.Answers[1]
)

func TestCleanupSetupFilesAlreadyClean(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := newFakeGuest()
		start := time.Now()
		if err := cleanupSetupFiles(t.Context(), discardLogger(), g.run, windowsSetupCleanupTargets, time.Minute, setupCleanupPoll); err != nil {
			t.Fatal(err)
		}
		want := []string{"probe " + cleanupScript, "probe " + cleanupAnswer1, "probe " + cleanupAnswer2}
		if strings.Join(g.calls, "\n") != strings.Join(want, "\n") {
			t.Errorf("calls = %q, want only probes %q", g.calls, want)
		}
		if time.Since(start) != 0 {
			t.Errorf("an already clean guest waited %v", time.Since(start))
		}
	})
}

func TestCleanupSetupFilesWaitsForSetupScript(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := newFakeGuest(cleanupScript, cleanupAnswer1)
		// The script exists for two probes and is gone at the third.
		g.probesUntilGone[cleanupScript] = 2
		start := time.Now()
		if err := cleanupSetupFiles(t.Context(), discardLogger(), g.run, windowsSetupCleanupTargets, time.Minute, setupCleanupPoll); err != nil {
			t.Fatal(err)
		}
		if got := time.Since(start); got != 2*setupCleanupPoll {
			t.Errorf("waited %v, want two poll intervals", got)
		}
		// No answer file command runs before the script is gone.
		want := []string{
			"probe " + cleanupScript, "probe " + cleanupScript, "probe " + cleanupScript,
			"probe " + cleanupAnswer1, "delete " + cleanupAnswer1, "probe " + cleanupAnswer1,
			"probe " + cleanupAnswer2,
		}
		if strings.Join(g.calls, "\n") != strings.Join(want, "\n") {
			t.Errorf("calls = %q, want %q", g.calls, want)
		}
		if len(g.present) != 0 {
			t.Errorf("files remain: %v", g.present)
		}
	})
}

// The exit code of the delete is no evidence: only the probe decides.
func TestCleanupSetupFilesIgnoresDeleteExitCode(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := newFakeGuest(cleanupAnswer1, cleanupAnswer2)
		g.deleteExit = 1
		if err := cleanupSetupFiles(t.Context(), discardLogger(), g.run, windowsSetupCleanupTargets, time.Minute, setupCleanupPoll); err != nil {
			t.Fatal(err)
		}
	})
}

func TestCleanupSetupFilesFailures(t *testing.T) {
	t.Parallel()
	lookupErr := errors.New("stream reset")
	for _, tc := range []struct {
		name   string
		setup  func(g *fakeGuest)
		ctx    func() (context.Context, context.CancelFunc)
		want   []string
		wantIs []error
	}{
		{
			name:   "setup script never disappears",
			setup:  func(g *fakeGuest) { g.present[cleanupScript] = true },
			want:   []string{"wait for the setup script to delete itself", cleanupScript, "no confirmation within 1m0s"},
			wantIs: []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
		{
			name:   "answer file cannot be removed",
			setup:  func(g *fakeGuest) { g.present[cleanupAnswer2] = true; g.undeletable[cleanupAnswer2] = true },
			want:   []string{"remove the answer file", cleanupAnswer2, "no confirmation within 1m0s", "the file cannot be removed"},
			wantIs: []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
		{
			name:   "script lookup error",
			setup:  func(g *fakeGuest) { g.probeErr[cleanupScript] = lookupErr },
			want:   []string{"wait for the setup script to delete itself", cleanupScript, "look up the file"},
			wantIs: []error{ErrSetupCleanup, lookupErr},
		},
		{
			name:   "answer file lookup error",
			setup:  func(g *fakeGuest) { g.probeErr[cleanupAnswer1] = lookupErr },
			want:   []string{"remove the answer file", cleanupAnswer1, "look up the file"},
			wantIs: []error{ErrSetupCleanup, lookupErr},
		},
		{
			name:   "lookup exits with an unknown code",
			setup:  func(g *fakeGuest) { g.probeExit[cleanupAnswer2] = 5 },
			want:   []string{"remove the answer file", cleanupAnswer2, "the lookup exited with 5"},
			wantIs: []error{ErrSetupCleanup},
		},
		{
			name:  "canceled build",
			setup: func(g *fakeGuest) { g.present[cleanupScript] = true },
			ctx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, cancel
			},
			want:   []string{"wait for the setup script to delete itself", cleanupScript, "the build ended"},
			wantIs: []error{ErrSetupCleanup, context.Canceled},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newFakeGuest()
				tc.setup(g)
				ctx, cancel := t.Context(), func() {}
				if tc.ctx != nil {
					var c context.CancelFunc
					ctx, c = tc.ctx()
					cancel = c
				}
				defer cancel()
				run := g.run
				if tc.ctx != nil {
					// A canceled build ends the guest command with the context error.
					run = func(ctx context.Context, command []string) (int64, error) {
						if err := ctx.Err(); err != nil {
							return 0, fmt.Errorf("receive: %w", err)
						}
						return g.run(ctx, command)
					}
				}
				start := time.Now()
				err := cleanupSetupFiles(ctx, discardLogger(), run, windowsSetupCleanupTargets, time.Minute, setupCleanupPoll)
				if err == nil {
					t.Fatal("cleanup succeeded")
				}
				for _, want := range tc.wantIs {
					if !errors.Is(err, want) {
						t.Errorf("error %v does not wrap %v", err, want)
					}
				}
				for _, want := range tc.want {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q lacks %q", err, want)
					}
				}
				if tc.ctx == nil && errors.Is(err, context.Canceled) {
					t.Errorf("error %v reports a cancel for a timeout", err)
				}
				if got := time.Since(start); got > time.Minute {
					t.Errorf("cleanup ran %v, past its one-minute deadline", got)
				}
				// A failed script never leads to answer file work.
				if tc.name == "setup script never disappears" || tc.name == "script lookup error" || tc.name == "canceled build" {
					for _, c := range g.calls {
						if strings.Contains(c, "unattend.xml") {
							t.Errorf("answer file command %q ran before the script was gone", c)
						}
					}
				}
			})
		})
	}
}

// A parent deadline earlier than the cleanup's own one wins and is reported
// as the build's, not as the cleanup timer.
func TestCleanupSetupFilesParentDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := newFakeGuest(cleanupScript)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		err := cleanupSetupFiles(ctx, discardLogger(), g.run, windowsSetupCleanupTargets, time.Minute, setupCleanupPoll)
		if !errors.Is(err, ErrSetupCleanup) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v", err)
		}
		if strings.Contains(err.Error(), "no confirmation within") || !strings.Contains(err.Error(), "the build ended") {
			t.Errorf("error %q blames the cleanup timer for the build deadline", err)
		}
	})
}

func TestSetupProbeCommands(t *testing.T) {
	t.Parallel()
	if got := setupProbeCommand(`C:\x\a.cmd`)[2]; got != `if exist C:\x\a.cmd (exit /b 10) else (exit /b 0)` {
		t.Errorf("probe line = %q", got)
	}
	if got := setupRemoveCommand(`C:\x\a.xml`)[2]; got != `del /f /q C:\x\a.xml 2>nul` {
		t.Errorf("remove line = %q", got)
	}
}
