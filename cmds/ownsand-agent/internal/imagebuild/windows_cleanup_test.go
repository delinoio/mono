// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
		// Each delete is followed by an absence probe of the same file.
		want := []string{
			"probe " + cleanupScript,
			"probe " + cleanupAnswer1, "delete " + cleanupAnswer1, "probe " + cleanupAnswer1,
			"probe " + cleanupAnswer2, "delete " + cleanupAnswer2, "probe " + cleanupAnswer2,
		}
		if strings.Join(g.calls, "\n") != strings.Join(want, "\n") {
			t.Errorf("calls = %q, want %q", g.calls, want)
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

// lateGuest wraps the fake guest so that the call that matches stall takes
// delay on the clock before it answers, like a guest result that arrives after
// the deadline. The delay ignores the context on purpose. A non-empty after
// limits the delay to the calls that follow that recorded call.
func lateGuest(g *fakeGuest, after, stall string, delay time.Duration, cancel context.CancelFunc) guestExec {
	return func(ctx context.Context, command []string) (int64, error) {
		armed := after == "" || slices.Contains(g.calls, after)
		code, err := g.run(ctx, command)
		if armed && strings.Contains(g.calls[len(g.calls)-1], stall) {
			if cancel != nil {
				cancel()
			} else {
				time.Sleep(delay)
			}
		}
		return code, err
	}
}

// guestBoundary records one guest call: its answer and whether the command
// context had ended when the call started and when it returned.
type guestBoundary struct {
	call                    string
	code                    int64
	startedEnded, doneEnded bool
}

// A guest answer that arrives after the deadline is no confirmation, even when
// it reports that the file is absent.
func TestCleanupSetupFilesLateAbsence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		stall   string
		files   []string
		parent  time.Duration
		cancel  bool
		want    []string
		notWant string
		wantIs  []error
		// after is the recorded call that must precede the delayed one.
		after string
		// wantBoundaries, when set, is the full record of the guest calls.
		wantBoundaries []guestBoundary
	}{
		{
			name: "script probe after the cleanup deadline", stall: "probe " + cleanupScript, files: nil,
			want:    []string{"wait for the setup script to delete itself", cleanupScript, "no confirmation within 1m0s", "after the deadline"},
			notWant: "the build ended",
			wantIs:  []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
		{
			name: "answer probe after the cleanup deadline", stall: "probe " + cleanupAnswer1, files: nil,
			want:    []string{"remove the answer file", cleanupAnswer1, "no confirmation within 1m0s", "after the deadline"},
			notWant: "the build ended",
			wantIs:  []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
		{
			name: "final probe after the cleanup deadline", stall: "probe " + cleanupAnswer1, files: []string{cleanupAnswer1},
			after: "delete " + cleanupAnswer1,
			wantBoundaries: []guestBoundary{
				{call: "probe " + cleanupScript, code: setupProbeAbsent},
				{call: "probe " + cleanupAnswer1, code: setupProbePresent},
				{call: "delete " + cleanupAnswer1},
				{call: "probe " + cleanupAnswer1, code: setupProbeAbsent, doneEnded: true},
			},
			want:    []string{"remove the answer file", cleanupAnswer1, "no confirmation within 1m0s", "after the deadline"},
			notWant: "the build ended",
			wantIs:  []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
		{
			name: "delete after the cleanup deadline", stall: "delete " + cleanupAnswer1, files: []string{cleanupAnswer1},
			want:    []string{"remove the answer file", cleanupAnswer1, "no confirmation within 1m0s", "after the deadline"},
			notWant: "the build ended",
			wantIs:  []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
		{
			name: "script probe after an earlier parent deadline", stall: "probe " + cleanupScript, parent: 5 * time.Second,
			want:    []string{"wait for the setup script to delete itself", cleanupScript, "the build ended", "after the deadline"},
			notWant: "no confirmation within",
			wantIs:  []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
		{
			name: "script probe after the parent canceled", stall: "probe " + cleanupScript, cancel: true,
			want:    []string{"wait for the setup script to delete itself", cleanupScript, "the build ended", "after the deadline"},
			notWant: "no confirmation within",
			wantIs:  []error{ErrSetupCleanup, context.Canceled},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newFakeGuest(tc.files...)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if tc.parent > 0 {
					var c context.CancelFunc
					ctx, c = context.WithTimeout(ctx, tc.parent)
					defer c()
				}
				delay := 2 * time.Minute
				if tc.parent > 0 {
					delay = tc.parent + time.Second
				}
				var cancelParent context.CancelFunc
				if tc.cancel {
					cancelParent = cancel
				}
				late := lateGuest(g, tc.after, tc.stall, delay, cancelParent)
				var boundaries []guestBoundary
				run := func(ctx context.Context, command []string) (int64, error) {
					started := ctx.Err() != nil
					code, err := late(ctx, command)
					boundaries = append(boundaries, guestBoundary{
						call: g.calls[len(g.calls)-1], code: code,
						startedEnded: started, doneEnded: ctx.Err() != nil,
					})
					return code, err
				}
				err := cleanupSetupFiles(ctx, discardLogger(), run, windowsSetupCleanupTargets, time.Minute, setupCleanupPoll)
				if err == nil {
					t.Fatal("cleanup accepted a late result")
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
				if strings.Contains(err.Error(), tc.notWant) {
					t.Errorf("error %q contains %q", err, tc.notWant)
				}
				if tc.wantBoundaries != nil && !slices.Equal(boundaries, tc.wantBoundaries) {
					t.Errorf("guest calls = %+v, want %+v", boundaries, tc.wantBoundaries)
				}
			})
		})
	}
}

// lagContext reports a deadline but never ends, like a context whose timer has
// not fired yet at the instant of its deadline. The test clock moves past the
// deadline without the context learning of it.
type lagContext struct {
	context.Context
	deadline time.Time
}

func (c lagContext) Deadline() (time.Time, bool) { return c.deadline, true }

// advancingGuest wraps the fake guest so that the call that matches stall
// advances the clock by delay before it answers.
func advancingGuest(g *fakeGuest, stall string, delay time.Duration) guestExec {
	return lateGuest(g, "", stall, delay, nil)
}

// The deadline itself is expired: no command starts at it and no absence
// observed at it confirms the cleanup, even before any context timer fires.
func TestCleanupSetupFilesDeadlineBoundary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// parent is the inherited deadline, relative to the start.
		parent time.Duration
		// timeout is the cleanup timeout; zero means a minute.
		timeout   time.Duration
		files     []string
		stall     string
		delay     time.Duration
		wantCalls []string
		want      []string
		notWant   string
		wantIs    []error
	}{
		{
			name:      "no command starts at the inherited deadline",
			parent:    0,
			wantCalls: nil,
			want:      []string{"wait for the setup script to delete itself", cleanupScript, "the build ended", "did not start"},
			notWant:   "no confirmation within",
			wantIs:    []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
		{
			name:   "absence answered at the exact inherited deadline",
			parent: 5 * time.Second, stall: "probe " + cleanupScript, delay: 5 * time.Second,
			wantCalls: []string{"probe " + cleanupScript},
			want:      []string{"wait for the setup script to delete itself", cleanupScript, "the build ended", "after the deadline"},
			notWant:   "no confirmation within",
			wantIs:    []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
		{
			name:   "no verification probe starts at the inherited deadline",
			parent: 5 * time.Second, files: []string{cleanupAnswer1}, stall: "delete " + cleanupAnswer1, delay: 5 * time.Second,
			wantCalls: []string{"probe " + cleanupScript, "probe " + cleanupAnswer1, "delete " + cleanupAnswer1},
			want:      []string{"remove the answer file", cleanupAnswer1, "the build ended", "did not start"},
			notWant:   "no confirmation within",
			wantIs:    []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
		{
			name:    "absence answered at the exact cleanup deadline",
			timeout: 10 * time.Second, stall: "probe " + cleanupAnswer1, delay: 10 * time.Second,
			wantCalls: []string{"probe " + cleanupScript, "probe " + cleanupAnswer1},
			want:      []string{"remove the answer file", cleanupAnswer1, "no confirmation within 10s", "after the deadline"},
			notWant:   "the build ended",
			wantIs:    []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
		{
			name:    "no delete starts at the cleanup deadline",
			timeout: setupCleanupPoll, files: []string{cleanupScript, cleanupAnswer1}, stall: "probe " + cleanupScript, delay: 0,
			wantCalls: []string{"probe " + cleanupScript},
			want:      []string{"wait for the setup script to delete itself", cleanupScript, "no confirmation within 2s", "still present"},
			notWant:   "the build ended",
			wantIs:    []error{ErrSetupCleanup, context.DeadlineExceeded},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newFakeGuest(tc.files...)
				timeout := tc.timeout
				if timeout == 0 {
					timeout = time.Minute
				}
				ctx := context.Context(t.Context())
				if tc.name != "absence answered at the exact cleanup deadline" && tc.name != "no delete starts at the cleanup deadline" {
					ctx = lagContext{Context: ctx, deadline: time.Now().Add(tc.parent)}
				}
				run := g.run
				if tc.stall != "" {
					run = advancingGuest(g, tc.stall, tc.delay)
				}
				err := cleanupSetupFiles(ctx, discardLogger(), run, windowsSetupCleanupTargets, timeout, setupCleanupPoll)
				if err == nil {
					t.Fatal("cleanup accepted an answer at the deadline")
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
				if strings.Contains(err.Error(), tc.notWant) {
					t.Errorf("error %q contains %q", err, tc.notWant)
				}
				if strings.Join(g.calls, "\n") != strings.Join(tc.wantCalls, "\n") {
					t.Errorf("calls = %q, want %q", g.calls, tc.wantCalls)
				}
			})
		})
	}
}

// A build that ends while the verification probe answers "present" stops with
// the build's error, and no further guest command runs.
func TestCleanupSetupFilesParentCanceledDuringVerification(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := newFakeGuest(cleanupAnswer1)
		g.undeletable[cleanupAnswer1] = true
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		probes := 0
		run := func(ctx context.Context, command []string) (int64, error) {
			code, err := g.run(ctx, command)
			if strings.Contains(g.calls[len(g.calls)-1], "probe "+cleanupAnswer1) {
				probes++
				if probes == 2 {
					cancel()
				}
			}
			return code, err
		}
		err := cleanupSetupFiles(ctx, discardLogger(), run, windowsSetupCleanupTargets, time.Minute, setupCleanupPoll)
		if !errors.Is(err, ErrSetupCleanup) || !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v", err)
		}
		if !strings.Contains(err.Error(), "the build ended") || strings.Contains(err.Error(), "no confirmation within") {
			t.Errorf("error %q does not report the ended build", err)
		}
		want := []string{"probe " + cleanupScript, "probe " + cleanupAnswer1, "delete " + cleanupAnswer1, "probe " + cleanupAnswer1}
		if strings.Join(g.calls, "\n") != strings.Join(want, "\n") {
			t.Errorf("calls = %q, want %q", g.calls, want)
		}
	})
}

// An absence that arrives before the deadline still confirms the cleanup.
func TestCleanupSetupFilesAbsenceBeforeDeadline(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := newFakeGuest(cleanupAnswer1)
		ctx := lagContext{Context: t.Context(), deadline: time.Now().Add(5 * time.Second)}
		run := advancingGuest(g, "probe "+cleanupScript, 5*time.Second-time.Nanosecond)
		if err := cleanupSetupFiles(ctx, discardLogger(), run, windowsSetupCleanupTargets, time.Minute, setupCleanupPoll); err != nil {
			t.Fatal(err)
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
