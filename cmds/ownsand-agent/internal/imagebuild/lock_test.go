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
	lockHelperFailEnv     = "IMAGEBUILD_LOCK_HELPER_FAIL"
	lockHelperFailLine    = "lock helper failing before readiness"
	lockHelperFailExit    = 3
	lockHolderTailLines   = 20
	lockHolderTailLineMax = 512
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
	dir := os.Getenv(lockHelperEnv)
	if dir == "" {
		t.Skip("helper process of the multi-process lock tests")
	}
	if os.Getenv(lockHelperFailEnv) != "" {
		// Fail before readiness so the parent tests can observe how the fixture
		// reports a child that ends without holding the lock.
		fmt.Fprintln(os.Stdout, lockHelperFailLine)
		os.Exit(lockHelperFailExit)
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

// scanLockHolderOutput reads the output of a lock holder until it prints the
// ready line or the stream ends. It returns the last lockHolderTailLines other
// lines, each cut to lockHolderTailLineMax bytes, so a chatty or broken child
// cannot grow the diagnostic without bound, and the scanner error, if any.
func scanLockHolderOutput(r io.Reader) (ready bool, tail []string, scanErr error) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == lockHelperReady {
			return true, tail, nil
		}
		if len(line) > lockHolderTailLineMax {
			line = line[:lockHolderTailLineMax] + "..."
		}
		if len(tail) == lockHolderTailLines {
			tail = tail[1:]
		}
		tail = append(tail, line)
	}
	return false, tail, sc.Err()
}

// lockHolderEarlyExitError describes a lock holder that ended before it held
// the lock: the output it printed, the scan error and how the process exited.
func lockHolderEarlyExitError(tail []string, scanErr, waitErr error) error {
	msg := "the lock holder ended before it held the lock"
	if waitErr != nil {
		msg += fmt.Sprintf(" (%v)", waitErr)
	} else {
		msg += " (exit status 0)"
	}
	if scanErr != nil {
		msg += fmt.Sprintf("; reading its output failed: %v", scanErr)
	}
	if len(tail) == 0 {
		msg += "; it printed no output"
	} else {
		msg += "; its last output lines:\n  " + strings.Join(tail, "\n  ")
	}
	return errors.New(msg)
}

// startLockHolder starts a process that holds the build lock of dir and waits
// until it holds the lock.
func startLockHolder(t *testing.T, dir string) *lockHolder {
	t.Helper()
	h, err := launchLockHolder(t, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// launchLockHolder starts the lock holder process with extraEnv added and
// waits until it holds the lock. When the child ends or times out before that,
// it returns the holder together with an error that carries the child output
// and exit result; the holder is already stopped or scheduled for cleanup, and
// its pipes are closed.
func launchLockHolder(t *testing.T, dir string, extraEnv []string) (*lockHolder, error) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestLockHolderHelper$", "-test.v")
	cmd.Env = append(append(os.Environ(), lockHelperEnv+"="+dir), extraEnv...)
	pipes, err := newLockHolderPipes(os.Pipe)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = pipes.stdinRead
	cmd.Stdout = pipes.stdoutWrite
	startErr := cmd.Start()
	pipes.closeChildEnds()
	if startErr != nil {
		pipes.closeParentEnds()
		t.Fatal(startErr)
	}
	stdin := &closeOnceFile{file: pipes.stdinWrite}
	stdout := pipes.stdoutRead
	h := &lockHolder{process: cmd.Process, stdin: stdin, done: make(chan struct{})}
	t.Cleanup(func() { h.kill(t) })
	ready := make(chan error, 1)
	go func() {
		isReady, tail, scanErr := scanLockHolderOutput(stdout)
		if isReady {
			ready <- nil
			io.Copy(io.Discard, stdout)
		}
		h.waitErr = cmd.Wait()
		_ = stdin.Close()
		_ = stdout.Close()
		close(h.done)
		if !isReady {
			ready <- lockHolderEarlyExitError(tail, scanErr, h.waitErr)
		}
	}()
	select {
	case err := <-ready:
		return h, err
	case <-time.After(lockHolderTimeout):
		return h, errors.New("the lock holder did not take the lock in time")
	}
}

func TestScanLockHolderOutputKeepsTheLastBoundedLines(t *testing.T) {
	var out strings.Builder
	for i := 0; i < lockHolderTailLines+5; i++ {
		fmt.Fprintf(&out, "line %d\n", i)
	}
	out.WriteString(strings.Repeat("x", lockHolderTailLineMax*2) + "\n")
	ready, tail, err := scanLockHolderOutput(strings.NewReader(out.String()))
	if ready || err != nil {
		t.Fatalf("ready = %t, error = %v, want an ended stream without a scan error", ready, err)
	}
	if len(tail) != lockHolderTailLines {
		t.Fatalf("kept %d lines, want %d", len(tail), lockHolderTailLines)
	}
	if tail[0] != "line 6" {
		t.Errorf("first kept line = %q, want the oldest line that still fits", tail[0])
	}
	if last := tail[len(tail)-1]; len(last) != lockHolderTailLineMax+len("...") {
		t.Errorf("last line has %d bytes, want it cut to %d plus the marker", len(last), lockHolderTailLineMax)
	}
}

func TestScanLockHolderOutputReportsTheScanError(t *testing.T) {
	long := strings.Repeat("y", bufio.MaxScanTokenSize+1)
	ready, tail, err := scanLockHolderOutput(strings.NewReader("before\n" + long + "\n"))
	if ready || !errors.Is(err, bufio.ErrTooLong) {
		t.Fatalf("ready = %t, error = %v, want bufio.ErrTooLong", ready, err)
	}
	if len(tail) != 1 || tail[0] != "before" {
		t.Errorf("kept lines %q, want the line read before the failure", tail)
	}
}

func TestScanLockHolderOutputStopsAtTheReadyLine(t *testing.T) {
	ready, tail, err := scanLockHolderOutput(strings.NewReader("noise\n" + lockHelperReady + "\nafter\n"))
	if !ready || err != nil || len(tail) != 1 || tail[0] != "noise" {
		t.Fatalf("ready = %t, tail = %q, error = %v", ready, tail, err)
	}
}

// TestLaunchLockHolderReportsAChildThatEndsBeforeReadiness re-executes the
// helper in its failing mode and checks that the parent failure names the
// child output and exit result and that the child and its pipes are released.
func TestLaunchLockHolderReportsAChildThatEndsBeforeReadiness(t *testing.T) {
	h, err := launchLockHolder(t, t.TempDir(), []string{lockHelperFailEnv + "=1"})
	if err == nil {
		t.Fatal("the lock holder reported readiness although the child failed first")
	}
	msg := err.Error()
	for _, want := range []string{
		"ended before it held the lock",
		lockHelperFailLine,
		fmt.Sprintf("exit status %d", lockHelperFailExit),
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not contain %q", msg, want)
		}
	}
	select {
	case <-h.done:
	case <-time.After(lockHolderTimeout):
		t.Fatal("the failed lock holder was not reaped")
	}
	if _, err := h.stdin.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
		t.Errorf("the stdin pipe of the failed child was left open (write error: %v)", err)
	}
}

func TestNewLockHolderPipesClosesStdinWhenStdoutAllocationFails(t *testing.T) {
	errStdout := errors.New("injected stdout pipe failure")
	var allocated [][2]*os.File
	alloc := func() (*os.File, *os.File, error) {
		if len(allocated) == 1 {
			return nil, nil, errStdout
		}
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		allocated = append(allocated, [2]*os.File{r, w})
		return r, w, nil
	}
	t.Cleanup(func() {
		for _, pair := range allocated {
			_ = pair[0].Close()
			_ = pair[1].Close()
		}
	})

	pipes, err := newLockHolderPipes(alloc)
	if !errors.Is(err, errStdout) {
		t.Fatalf("the setup error is %v, want the stdout allocation error", err)
	}
	if pipes != nil {
		t.Fatal("a failed setup returned pipes")
	}
	if len(allocated) != 1 {
		t.Fatalf("allocated %d pipes before the failure, want 1", len(allocated))
	}
	// Close on an already closed *os.File reports os.ErrClosed, which proves
	// that the setup released both stdin ends without starting a child.
	for name, f := range map[string]*os.File{"read": allocated[0][0], "write": allocated[0][1]} {
		if err := f.Close(); !errors.Is(err, os.ErrClosed) {
			t.Errorf("the stdin %s end was left open after the failed setup (close error: %v)", name, err)
		}
	}
}

func TestNewLockHolderPipesReportsAStdinAllocationFailure(t *testing.T) {
	errStdin := errors.New("injected stdin pipe failure")
	pipes, err := newLockHolderPipes(func() (*os.File, *os.File, error) { return nil, nil, errStdin })
	if !errors.Is(err, errStdin) || pipes != nil {
		t.Fatalf("got pipes %v and error %v, want the stdin allocation error", pipes, err)
	}
}

func TestNewLockHolderPipesKeepsAllFourEndsOpenOnSuccess(t *testing.T) {
	pipes, err := newLockHolderPipes(os.Pipe)
	if err != nil {
		t.Fatal(err)
	}
	ends := []*os.File{pipes.stdinRead, pipes.stdinWrite, pipes.stdoutRead, pipes.stdoutWrite}
	for i, f := range ends {
		if f == nil {
			t.Fatalf("end %d is nil", i)
		}
		if err := f.Close(); err != nil {
			t.Errorf("end %d was not open after a successful setup: %v", i, err)
		}
	}
}

func (h *lockHolder) kill(t *testing.T) {
	t.Helper()
	select {
	case <-h.done:
		return
	default:
	}
	if err := h.process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("stop the lock holder: %v", err)
	}
	_ = h.wait(t)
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
			if runtime.GOOS == "windows" {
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
	dir := imageDir(t, t.TempDir(), ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	first, err := acquireBuildLock(dir, lockTestLogger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireBuildLock(dir, lockTestLogger()); !errors.Is(err, ErrBuildInProgress) {
		t.Fatalf("want ErrBuildInProgress, got %v", err)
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
	dir := imageDir(t, t.TempDir(), ownsandv1.GuestOs_GUEST_OS_MACOS)
	boom := errors.New("boom")
	if err := withBuildLock(dir, lockTestLogger(), func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("the build error was not returned: %v", err)
	}
	if err := withBuildLock(dir, lockTestLogger(), func() error { return nil }); err != nil {
		t.Fatalf("a build after a failed build: %v", err)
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
