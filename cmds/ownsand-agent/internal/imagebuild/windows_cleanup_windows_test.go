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
		go func() {
			time.Sleep(300 * time.Millisecond)
			_ = os.Remove(script)
		}()
		start := time.Now()
		if err := f.cleanup(t.Context(), 30*time.Second); err != nil {
			t.Fatal(err)
		}
		if time.Since(start) < 300*time.Millisecond {
			t.Errorf("cleanup returned after %v, before the script was gone", time.Since(start))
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
		err = f.cleanup(t.Context(), time.Second)
		if !errors.Is(err, ErrSetupCleanup) || !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), f.targets.Answers[1]) {
			t.Fatalf("error = %v, want a setup-cleanup timeout for the held file", err)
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
