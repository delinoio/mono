// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// localCmdRunner runs the cleanup's cmd.exe commands on the test host, in dir.
// The commands name files relative to dir, so a temporary path with spaces
// cannot break the unquoted command line.
func localCmdRunner(dir string) guestExec {
	return func(ctx context.Context, command []string) (int64, error) {
		cmd := exec.CommandContext(ctx, "cmd.exe", command[1:]...)
		cmd.Dir = dir
		err := cmd.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return int64(exit.ExitCode()), nil
		}
		return 0, err
	}
}

// scriptRemovalRunner wraps a guestExec for the "script removed later" case.
// It removes the setup script, as the guest's SetupComplete.cmd does, at the
// first probe that finds the script present, so the test does not depend on a
// wall-clock delay. It records the script probe results and any command that
// would touch an answer file before a probe has reported the script absent.
// The cleanup runs its commands one at a time, so the fields need no lock.
type scriptRemovalRunner struct {
	inner      guestExec
	probe      string // the cmd.exe argument of the probe of the script
	scriptPath string // the host path of the script
	// scriptProbes holds the exit code of every probe of the script.
	scriptProbes []int64
	// removed is set once the runner has deleted the script.
	removed bool
	// early lists the commands that ran before an absent probe of the script.
	early []string
}

func (r *scriptRemovalRunner) run(ctx context.Context, command []string) (int64, error) {
	isScriptProbe := len(command) > 2 && command[2] == r.probe
	absentSeen := len(r.scriptProbes) > 0 && r.scriptProbes[len(r.scriptProbes)-1] == setupProbeAbsent
	if !isScriptProbe && !absentSeen {
		r.early = append(r.early, strings.Join(command, " "))
	}
	code, err := r.inner(ctx, command)
	if err != nil || !isScriptProbe {
		return code, err
	}
	r.scriptProbes = append(r.scriptProbes, code)
	if code == setupProbePresent && !r.removed {
		// The script disappears after this probe saw it, so the next probe is
		// the first one that can report the absence.
		if err := os.Remove(r.scriptPath); err != nil {
			return 0, err
		}
		r.removed = true
	}
	return code, nil
}

// heldStep is one command of the cleanup that names the held answer file.
type heldStep string

const (
	heldProbePresent heldStep = "probe: present"
	heldProbeOther   heldStep = "probe: no presence"
	heldDelete       heldStep = "delete"
)

// heldFileRunner wraps a guestExec for the held-file case. It records the
// probes and the delete attempts of the held file, so that a cleanup timeout
// that comes before the delete and its check does not pass the test. The
// cleanup runs its commands one at a time, so the field needs no lock.
type heldFileRunner struct {
	inner  guestExec
	probe  string // the cmd.exe argument of the probe of the held file
	remove string // the cmd.exe argument of the delete of the held file
	steps  []heldStep
}

func (r *heldFileRunner) run(ctx context.Context, command []string) (int64, error) {
	code, err := r.inner(ctx, command)
	switch command[2] {
	case r.probe:
		step := heldProbeOther
		if err == nil && code == setupProbePresent {
			step = heldProbePresent
		}
		r.steps = append(r.steps, step)
	case r.remove:
		r.steps = append(r.steps, heldDelete)
	}
	return code, err
}

type cleanupFixture struct {
	dir     string
	targets setupCleanupTargets
}

func newCleanupFixture(t *testing.T) cleanupFixture {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{`Setup\Scripts`, `Panther\Unattend`} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return cleanupFixture{dir: dir, targets: setupCleanupTargets{
		Script:  `Setup\Scripts\SetupComplete.cmd`,
		Answers: []string{`Panther\unattend.xml`, `Panther\Unattend\unattend.xml`},
	}}
}

func (f cleanupFixture) write(t *testing.T, rel string) string {
	t.Helper()
	path := filepath.Join(f.dir, rel)
	if err := os.WriteFile(path, []byte("synthetic-secret-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (f cleanupFixture) cleanup(ctx context.Context, timeout time.Duration) error {
	return cleanupSetupFiles(ctx, discardLogger(), localCmdRunner(f.dir), f.targets, timeout, 50*time.Millisecond)
}

func TestCleanupSetupFilesWindowsFixture(t *testing.T) {
	t.Parallel()

	t.Run("all files already absent", func(t *testing.T) {
		t.Parallel()
		f := newCleanupFixture(t)
		if err := f.cleanup(t.Context(), 30*time.Second); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("script removed later and answer files deleted", func(t *testing.T) {
		t.Parallel()
		f := newCleanupFixture(t)
		script := f.write(t, f.targets.Script)
		answer1 := f.write(t, f.targets.Answers[0])
		answer2 := f.write(t, f.targets.Answers[1])
		runner := &scriptRemovalRunner{
			inner:      localCmdRunner(f.dir),
			probe:      setupProbeCommand(f.targets.Script)[2],
			scriptPath: script,
		}
		err := cleanupSetupFiles(t.Context(), discardLogger(), runner.run, f.targets, 30*time.Second, 50*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		// The cleanup must see the real script present, then the real absence.
		if got := runner.scriptProbes; len(got) != 2 || got[0] != setupProbePresent || got[1] != setupProbeAbsent {
			t.Errorf("script probe results = %v, want [%d %d]", got, setupProbePresent, setupProbeAbsent)
		}
		if len(runner.early) != 0 {
			t.Errorf("commands ran before the script was reported absent: %q", runner.early)
		}
		for _, p := range []string{script, answer1, answer2} {
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s remains: %v", p, err)
			}
		}
	})

	t.Run("answer file held open without delete sharing", func(t *testing.T) {
		t.Parallel()
		f := newCleanupFixture(t)
		held := f.write(t, f.targets.Answers[1])
		// os.Open shares read and write but not delete, so del fails.
		h, err := os.Open(held)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close()
		runner := &heldFileRunner{
			inner:  localCmdRunner(f.dir),
			probe:  setupProbeCommand(f.targets.Answers[1])[2],
			remove: setupRemoveCommand(f.targets.Answers[1])[2],
		}
		// The held file never goes away, so this case always takes the whole
		// timeout. It is long enough for a slow host to run the commands up to
		// the probe that follows the first delete.
		err = cleanupSetupFiles(t.Context(), discardLogger(), runner.run, f.targets, 10*time.Second, 50*time.Millisecond)
		if !errors.Is(err, ErrSetupCleanup) || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), f.targets.Answers[1]) {
			t.Fatalf("error = %v, want a setup-cleanup timeout for the held file", err)
		}
		// The timeout counts only after a delete ran and left the file.
		want := []heldStep{heldProbePresent, heldDelete, heldProbePresent}
		if got := runner.steps; len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
			t.Fatalf("held-file steps = %q, want a start of %q", got, want)
		}
		if strings.Contains(err.Error(), "synthetic-secret-content") {
			t.Error("the error includes answer-file contents")
		}
		h.Close()
		// Once the holder lets go, a later cleanup succeeds.
		if err := f.cleanup(t.Context(), 30*time.Second); err != nil {
			t.Fatalf("cleanup after the file was released: %v", err)
		}
	})

	t.Run("script never disappears", func(t *testing.T) {
		t.Parallel()
		f := newCleanupFixture(t)
		f.write(t, f.targets.Script)
		answer := f.write(t, f.targets.Answers[0])
		err := f.cleanup(t.Context(), time.Second)
		if !errors.Is(err, ErrSetupCleanup) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v", err)
		}
		// The answer file stays untouched until the script is gone.
		if _, statErr := os.Stat(answer); statErr != nil {
			t.Errorf("answer file was touched before the script was gone: %v", statErr)
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		t.Parallel()
		f := newCleanupFixture(t)
		f.write(t, f.targets.Script)
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(200*time.Millisecond, cancel)
		err := f.cleanup(ctx, 30*time.Second)
		if !errors.Is(err, ErrSetupCleanup) || !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v", err)
		}
	})
}
