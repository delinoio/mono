// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bufio"
	"context"
	"debug/macho"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const (
	lockHelperEnv         = "IMAGEBUILD_LOCK_HELPER_DIR"
	lockHelperReady       = "holding"
	lockHolderTimeout     = 10 * time.Second
	lockContenderDirEnv   = "IMAGEBUILD_LOCK_CONTENDER_DIR"
	lockContenderGuestEnv = "IMAGEBUILD_LOCK_CONTENDER_GUEST"
	lockContenderBinEnv   = "IMAGEBUILD_LOCK_CONTENDER_GUEST_BINARY"
	lockContenderTimeout  = 5 * time.Second
	stagingSentinel       = "sentinel"
)

func lockTestLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// TestLockHolderHelper is not a test: the multi-process tests re-execute the
// test binary with lockHelperEnv set, and this function then plays a build
// that holds the lock of the image directory until its stdin closes or the
// parent kills the process.
func TestLockHolderHelper(t *testing.T) {
	t.Parallel()
	dir := os.Getenv(lockHelperEnv)
	if dir == "" {
		t.Skip("helper process of the multi-process lock tests")
	}
	err := withBuildLock(dir, lockTestLogger(), func() error {
		// Stage a sentinel the way a platform builder does.
		build := images.BuildDir(dir)
		if err := os.MkdirAll(build, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(build, stagingSentinel), []byte("staged"), 0o600); err != nil {
			return err
		}
		os.Stdout.WriteString(lockHelperReady + "\n")
		_, _ = io.Copy(io.Discard, os.Stdin)
		return nil
	})
	if err != nil {
		t.Fatalf("helper build: %v", err)
	}
}

type lockHolder struct {
	process *os.Process
	stdin   io.WriteCloser
	done    chan struct{}
	waitErr error
}

// pipeAllocator creates one OS pipe. Production fixtures use os.Pipe; the
// tests inject failures to cover the setup error paths.
type pipeAllocator func() (read, write *os.File, err error)

// lockHolderPipes holds both ends of the stdin and stdout pipes of a lock
// holder before the child starts. exec.Cmd cannot release the read end of
// StdinPipe when a later setup step fails, so the fixture owns every end.
type lockHolderPipes struct {
	stdinRead, stdinWrite   *os.File
	stdoutRead, stdoutWrite *os.File
}

// newLockHolderPipes allocates the stdin pipe and then the stdout pipe. When
// the stdout allocation fails it closes both stdin ends and returns the
// allocation error, so no descriptor outlives the failed setup.
func newLockHolderPipes(alloc pipeAllocator) (*lockHolderPipes, error) {
	stdinRead, stdinWrite, err := alloc()
	if err != nil {
		return nil, err
	}
	stdoutRead, stdoutWrite, err := alloc()
	if err != nil {
		_ = stdinRead.Close()
		_ = stdinWrite.Close()
		return nil, err
	}
	return &lockHolderPipes{
		stdinRead: stdinRead, stdinWrite: stdinWrite,
		stdoutRead: stdoutRead, stdoutWrite: stdoutWrite,
	}, nil
}

// closeChildEnds closes the ends that the started child owns. The parent
// calls it after Start, whether or not Start succeeded.
func (p *lockHolderPipes) closeChildEnds() {
	_ = p.stdinRead.Close()
	_ = p.stdoutWrite.Close()
}

// closeParentEnds closes the ends that the parent keeps, for the case that
// Start fails and no child exists.
func (p *lockHolderPipes) closeParentEnds() {
	_ = p.stdinWrite.Close()
	_ = p.stdoutRead.Close()
}

// closeOnceFile makes Close idempotent so a test can close the stdin of the
// holder to end it and the fixture can still release it after Wait.
type closeOnceFile struct {
	file *os.File
	once sync.Once
	err  error
}

func (c *closeOnceFile) Write(b []byte) (int, error) { return c.file.Write(b) }

func (c *closeOnceFile) Close() error {
	c.once.Do(func() { c.err = c.file.Close() })
	return c.err
}

// startLockHolder starts a process that holds the build lock of dir and waits
// until it holds the lock.
func startLockHolder(t *testing.T, dir string) *lockHolder {
	t.Helper()
	h, err := newLockHolder(dir, os.Pipe)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.kill(t) })
	return h
}

// newLockHolder starts a process that holds the build lock of dir and waits
// until it holds the lock. When readiness fails, it ends the child, closes
// both pipes and returns an error that carries the child output and the scan
// or exit result.
func newLockHolder(dir string, alloc pipeAllocator) (*lockHolder, error) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHolderHelper$", "-test.v")
	cmd.Env = append(os.Environ(), lockHelperEnv+"="+dir)
	pipes, err := newLockHolderPipes(alloc)
	if err != nil {
		return nil, err
	}
	cmd.Stdin = pipes.stdinRead
	cmd.Stdout = pipes.stdoutWrite
	startErr := cmd.Start()
	pipes.closeChildEnds()
	if startErr != nil {
		pipes.closeParentEnds()
		return nil, startErr
	}
	stdin := &closeOnceFile{file: pipes.stdinWrite}
	stdout := pipes.stdoutRead
	h := &lockHolder{process: cmd.Process, stdin: stdin, done: make(chan struct{})}
	ready := make(chan error, 1)
	go func() {
		finish := func() {
			_ = stdout.Close()
			h.waitErr = cmd.Wait()
			_ = stdin.Close()
			close(h.done)
		}
		var output strings.Builder
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := sc.Text()
			if strings.TrimSpace(line) == lockHelperReady {
				ready <- nil
				// Keep draining until the helper ends so it never blocks on a
				// full pipe while it waits for stdin to close or the parent to
				// kill it.
				_, _ = io.Copy(io.Discard, stdout)
				finish()
				return
			}
			output.WriteString(line)
			output.WriteByte('\n')
		}
		if scanErr := sc.Err(); scanErr != nil {
			// The child may still run; the parent ends it and waits for finish
			// to close both pipes before it returns the error.
			ready <- lockHolderScanError(scanErr, output.String())
			finish()
			return
		}
		// The helper writes lockHelperReady only after it holds the lock and
		// staged the sentinel. Closing stdin ends a helper that closed stdout
		// without exiting, and Wait reports the exit result of a helper that
		// failed before readiness.
		_ = stdin.Close()
		finish()
		ready <- lockHolderExitError(output.String(), h.waitErr)
	}()
	select {
	case err := <-ready:
		if err != nil {
			_ = h.stop()
			return nil, err
		}
		return h, nil
	case <-time.After(lockHolderTimeout):
		_ = h.stop()
		return nil, errors.New("the lock holder did not take the lock in time")
	}
}

// lockHolderExitError reports the exit result and the output of a lock holder
// that ended before it reported readiness.
func lockHolderExitError(output string, waitErr error) error {
	var b strings.Builder
	b.WriteString("the lock holder ended before it held the lock")
	if waitErr != nil {
		fmt.Fprintf(&b, ": %v", waitErr)
	} else {
		b.WriteString(": exit status 0")
	}
	if output = strings.TrimRight(output, "\n"); output != "" {
		fmt.Fprintf(&b, "\noutput:\n%s", output)
	}
	return errors.New(b.String())
}

// lockHolderScanError reports a scanner failure while the parent waited for
// readiness and the output that the scanner read before the failure.
func lockHolderScanError(scanErr error, output string) error {
	var b strings.Builder
	fmt.Fprintf(&b, "read the output of the lock holder: %v", scanErr)
	if output = strings.TrimRight(output, "\n"); output != "" {
		fmt.Fprintf(&b, "\noutput:\n%s", output)
	}
	return errors.New(b.String())
}

func (h *lockHolder) kill(t *testing.T) {
	t.Helper()
	if err := h.stop(); err != nil {
		t.Fatal(err)
	}
}

// stop kills the holder if it still runs and waits for the reader goroutine to
// reap the child and close both pipes.
func (h *lockHolder) stop() error {
	select {
	case <-h.done:
		return nil
	default:
	}
	if err := h.process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("stop the lock holder: %w", err)
	}
	select {
	case <-h.done:
		return nil
	case <-time.After(lockHolderTimeout):
		return errors.New("the lock holder did not exit in time")
	}
}

func (h *lockHolder) wait(t *testing.T) error {
	t.Helper()
	select {
	case <-h.done:
		return h.waitErr
	case <-time.After(lockHolderTimeout):
		t.Fatal("the lock holder did not exit in time")
		return nil
	}
}

func imageDir(t *testing.T, imagesDir string, os ownsandv1.GuestOs) string {
	t.Helper()
	dir, err := images.Dir(imagesDir, os)
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestLockContenderHelper runs the contender in a separate process so the
// parent can stop it even if acquiring the lock blocks.
func TestLockContenderHelper(t *testing.T) {
	t.Parallel()
	dir := os.Getenv(lockContenderDirEnv)
	if dir == "" {
		t.Skip("helper process of the multi-process lock tests")
	}
	guest, ok := ownsandv1.GuestOs_value[os.Getenv(lockContenderGuestEnv)]
	if !ok {
		t.Fatal("invalid contender guest OS")
	}
	if guestOS := ownsandv1.GuestOs(guest); guestOS != ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED {
		opts := Options{
			ImagesDir:   dir,
			GuestOS:     guestOS,
			ISO:         filepath.Join(dir, "missing.iso"),
			IPSW:        filepath.Join(dir, "missing.ipsw"),
			GuestBinary: os.Getenv(lockContenderBinEnv),
			Logger:      lockTestLogger(),
		}
		want := ErrUnsupported
		switch guestOS {
		case ownsandv1.GuestOs_GUEST_OS_MACOS:
			if _, err := macOSBuilder(); runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" && err == nil {
				want = ErrBuildInProgress
			}
		case ownsandv1.GuestOs_GUEST_OS_WINDOWS:
			if _, err := windowsBuilder(); err == nil {
				want = ErrBuildInProgress
			}
		}
		if err := Build(t.Context(), opts); !errors.Is(err, want) {
			t.Fatalf("Build error = %v, want %v", err, want)
		}
		return
	}
	ran := false
	err := withBuildLock(dir, lockTestLogger(), func() error {
		ran = true
		// A platform builder removes the staging directory first.
		return os.RemoveAll(images.BuildDir(dir))
	})
	if ran {
		t.Fatal("the build ran while another process held the lock")
	}
	if !errors.Is(err, ErrBuildInProgress) {
		t.Fatalf("want ErrBuildInProgress, got %v", err)
	}
	var inProgress *BuildInProgressError
	if !errors.As(err, &inProgress) || inProgress.Image != images.WindowsDir {
		t.Fatalf("want a *BuildInProgressError for windows, got %#v", err)
	}
	if !strings.Contains(err.Error(), "build in progress for windows image") {
		t.Fatalf("error text: %v", err)
	}
	// Same-process contention also returns this error, so the text must not
	// name another process.
	if strings.Contains(err.Error(), "another process") {
		t.Fatalf("error text names another process: %v", err)
	}
}

func runLockContender(t *testing.T, dir string, guest ownsandv1.GuestOs, guestBinary string) {
	t.Helper()
	// The caller keeps the holder alive until CombinedOutput stops and reaps
	// the contender. Releasing the lock first could let a blocked build run.
	ctx, cancel := context.WithTimeout(t.Context(), lockContenderTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLockContenderHelper$")
	cmd.Env = append(os.Environ(),
		lockContenderDirEnv+"="+dir,
		lockContenderGuestEnv+"="+guest.String(),
		lockContenderBinEnv+"="+guestBinary,
	)
	cmd.WaitDelay = time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			t.Fatalf("%s: lock contender did not return within %s\n%s", t.Name(), lockContenderTimeout, out)
		}
		t.Fatalf("lock contender failed: %v\n%s", err, out)
	}
}

func TestBuildLockRefusesASecondProcessBeforeTouchingStaging(t *testing.T) {
	t.Parallel()
	dir := imageDir(t, t.TempDir(), ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	h := startLockHolder(t, dir)

	runLockContender(t, dir, ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED, "")
	if got, err := os.ReadFile(filepath.Join(images.BuildDir(dir), stagingSentinel)); err != nil || string(got) != "staged" {
		t.Fatalf("the staging directory of the holder was modified: %q %v", got, err)
	}

	// The holder finishes normally and a later build proceeds.
	if err := h.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	if err := h.wait(t); err != nil {
		t.Fatalf("the lock holder failed: %v", err)
	}
	ran := false
	if err := withBuildLock(dir, lockTestLogger(), func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("a build after the holder completed: ran=%v err=%v", ran, err)
	}
}

func TestBuildLockIsReleasedWhenTheHolderIsKilled(t *testing.T) {
	t.Parallel()
	imagesDir := t.TempDir()
	dir := imageDir(t, imagesDir, ownsandv1.GuestOs_GUEST_OS_MACOS)
	h := startLockHolder(t, dir)
	if _, err := acquireBuildLock(dir, lockTestLogger()); !errors.Is(err, ErrBuildInProgress) {
		t.Fatalf("want ErrBuildInProgress while the holder lives, got %v", err)
	}
	h.kill(t)

	lock, err := acquireBuildLock(dir, lockTestLogger())
	if err != nil {
		t.Fatalf("the lock of a killed holder was not released: %v", err)
	}
	if err := lock.release(); err != nil {
		t.Fatal(err)
	}
}

func TestBuildLockDistinctDestinationsDoNotContend(t *testing.T) {
	t.Parallel()
	imagesDir := t.TempDir()
	macos := imageDir(t, imagesDir, ownsandv1.GuestOs_GUEST_OS_MACOS)
	windows := imageDir(t, imagesDir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	h := startLockHolder(t, macos)
	defer h.kill(t)

	lock, err := acquireBuildLock(windows, lockTestLogger())
	if err != nil {
		t.Fatalf("a build of another image contended: %v", err)
	}
	defer lock.release()

	// Another images directory with the same guest OS does not contend either.
	other := imageDir(t, t.TempDir(), ownsandv1.GuestOs_GUEST_OS_MACOS)
	lock2, err := acquireBuildLock(other, lockTestLogger())
	if err != nil {
		t.Fatalf("a build in another images directory contended: %v", err)
	}
	defer lock2.release()
}

func TestBuildLockSameProcessSecondHandleContends(t *testing.T) {
	t.Parallel()
	dir := imageDir(t, t.TempDir(), ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	first, err := acquireBuildLock(dir, lockTestLogger())
	if err != nil {
		t.Fatal(err)
	}
	var logs strings.Builder
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	_, err = acquireBuildLock(dir, logger)
	if !errors.Is(err, ErrBuildInProgress) {
		t.Fatalf("want ErrBuildInProgress, got %v", err)
	}
	// This contention comes from the same process, so neither the error nor
	// the log may claim another process.
	if strings.Contains(err.Error(), "another process") || strings.Contains(logs.String(), "another") {
		t.Fatalf("same-process contention names another process: error %q, log %q", err, logs.String())
	}
	if want := "lock file " + buildLockPath(dir) + " is held)"; !strings.HasSuffix(err.Error(), want) {
		t.Fatalf("error %q does not end with %q", err, want)
	}
	if err := first.release(); err != nil {
		t.Fatal(err)
	}
	// The lock file stays in place, and the lock is free again.
	if _, err := os.Stat(buildLockPath(dir)); err != nil {
		t.Fatalf("the lock file was removed: %v", err)
	}
	second, err := acquireBuildLock(dir, lockTestLogger())
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	_ = second.release()
}

func TestWithBuildLockReleasesAfterAFailedBuild(t *testing.T) {
	t.Parallel()
	dir := imageDir(t, t.TempDir(), ownsandv1.GuestOs_GUEST_OS_MACOS)
	boom := errors.New("boom")
	if err := withBuildLock(dir, lockTestLogger(), func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("the build error was not returned: %v", err)
	}
	if err := withBuildLock(dir, lockTestLogger(), func() error { return nil }); err != nil {
		t.Fatalf("a build after a failed build: %v", err)
	}
}

// TestNewLockHolderReportsAPreReadinessFailure checks that a helper that fails
// after it takes the lock and before it reports readiness leaves the parent
// with the helper diagnostic and closes every pipe end.
func TestNewLockHolderReportsAPreReadinessFailure(t *testing.T) {
	t.Parallel()
	dir := imageDir(t, t.TempDir(), ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	// A regular file at the staging directory makes the helper fail in
	// MkdirAll after it acquires the lock and before it writes readiness.
	buildDir := images.BuildDir(dir)
	if err := os.WriteFile(buildDir, []byte("blocker"), 0o600); err != nil {
		t.Fatal(err)
	}
	var ends []*os.File
	alloc := func() (read, write *os.File, err error) {
		read, write, err = os.Pipe()
		if err == nil {
			ends = append(ends, read, write)
		}
		return read, write, err
	}
	h, err := newLockHolder(dir, alloc)
	if err == nil {
		h.kill(t)
		t.Fatal("the lock holder reported readiness while its staging directory was blocked")
	}
	for _, want := range []string{
		"the lock holder ended before it held the lock",
		"exit status 1",
		"helper build:",
		buildDir,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err.Error(), want)
		}
	}
	if len(ends) != 4 {
		t.Fatalf("allocated %d pipe ends, want 4", len(ends))
	}
	for i, end := range ends {
		if _, statErr := end.Stat(); statErr == nil {
			t.Errorf("pipe end %d is still open", i)
		}
	}
	// The failed helper released the build lock when it exited.
	lock, err := acquireBuildLock(dir, lockTestLogger())
	if err != nil {
		t.Fatalf("the build lock of the failed helper is still held: %v", err)
	}
	if err := lock.release(); err != nil {
		t.Fatal(err)
	}
}

// fakeGuestBinary writes the smallest file that the guest helper check of the
// guest OS accepts: a Mach-O arm64 header for macOS and a PE amd64 header
// for Windows. Build only inspects the header before it takes the lock.
func fakeGuestBinary(t *testing.T, guest ownsandv1.GuestOs) string {
	t.Helper()
	var b []byte
	name := "ownsand-guest"
	switch guest {
	case ownsandv1.GuestOs_GUEST_OS_MACOS:
		b = machOHeader(macho.CpuArm64, macho.TypeExec)
	case ownsandv1.GuestOs_GUEST_OS_WINDOWS:
		name += ".exe"
		// An amd64 executable image that checkWindowsAMD64 accepts.
		b = minimalWindowsAMD64PE()
	default:
		t.Fatalf("no fake guest binary for %v", guest)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, b, 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestBuildRefusesWhileAnotherProcessBuilds checks that a build rejects an
// unsupported host before it checks the destination lock for contention.
func TestBuildRefusesWhileAnotherProcessBuilds(t *testing.T) {
	t.Parallel()
	macOS := ownsandv1.GuestOs_GUEST_OS_MACOS
	windows := ownsandv1.GuestOs_GUEST_OS_WINDOWS
	universal := fatMachO(
		fatMachOSlice{macho.CpuAmd64, machOHeader(macho.CpuAmd64, macho.TypeExec)},
		fatMachOSlice{macho.CpuArm64, machOHeader(macho.CpuArm64, macho.TypeExec)},
	)
	for _, tc := range []struct {
		name   string
		guest  ownsandv1.GuestOs
		helper string
	}{
		{"macOS thin", macOS, fakeGuestBinary(t, macOS)},
		{"macOS universal", macOS, writeFixture(t, universal)},
		{"Windows PE", windows, fakeGuestBinary(t, windows)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			imagesDir := t.TempDir()
			dir := imageDir(t, imagesDir, tc.guest)
			startLockHolder(t, dir)
			runLockContender(t, imagesDir, tc.guest, tc.helper)
			if data, err := os.ReadFile(filepath.Join(images.BuildDir(dir), stagingSentinel)); err != nil || string(data) != "staged" {
				t.Fatalf("Build touched the staging directory of the holder: %q, %v", data, err)
			}
		})
	}
}
