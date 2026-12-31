// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const (
	isoProcessPath           = "OWNSAND_TEST_ISO_PROCESS_PATH"
	isoAttemptCommand        = "attempt"
	isoObserveRetryCommand   = "observe retry"
	isoContentionReport      = "contended"
	isoRetryContentionReport = "retry contended"
)

func TestImageBuildLockDirectoryUsesProgramFiles(t *testing.T) {
	t.Parallel()
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := imageBuildLockDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(programFiles, "OwnSand-ImageBuildLocks"); dir != want {
		t.Fatalf("image build lock directory = %q, want %q", dir, want)
	}
}

func TestOpenISOLockDirectoryRejectsInsecurePermissions(t *testing.T) {
	t.Parallel()
	// A regular temporary directory inherits permissions from its parent.
	dir := t.TempDir()
	handle, err := openISOLockDirectory(dir)
	if err == nil {
		_ = windows.CloseHandle(handle)
		t.Fatal("opened a lock directory with inherited permissions")
	}
	if !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "must be owned by Administrators") {
		t.Fatalf("openISOLockDirectory(%q) = %v, want an ACL error that names the directory", dir, err)
	}
}

func TestMountISOWindowsProcessHelper(t *testing.T) {
	t.Parallel()
	path := os.Getenv(isoProcessPath)
	if path == "" {
		t.Skip("helper process for the Windows ISO lock tests")
	}
	wait, err := time.ParseDuration(os.Getenv("OWNSAND_TEST_ISO_WAIT"))
	if err != nil {
		t.Fatal(err)
	}
	stdin := bufio.NewReader(os.Stdin)
	fmt.Println("waiting")
	if command, err := stdin.ReadString('\n'); err != nil || command != isoAttemptCommand+"\n" {
		t.Fatalf("initial helper command = %q, err = %v", command, err)
	}

	retryRequested := make(chan struct{})
	inputClosed := make(chan struct{})
	go func() {
		defer close(inputClosed)
		if command, err := stdin.ReadString('\n'); err == nil && command == isoObserveRetryCommand+"\n" {
			close(retryRequested)
			_, _ = io.Copy(io.Discard, stdin)
		}
	}()

	// The cancellation helper arms its short wait only after it observes
	// contention, so a slow start cannot cancel it before the lock attempt.
	// Until then, the longer readiness wait bounds it.
	cancelWhileContended := wait == isoCancellationWait
	deadline := wait
	if cancelWhileContended {
		deadline = isoReadinessWait
	}
	ctx, cancel := context.WithTimeout(context.Background(), deadline)
	defer cancel()

	contended := false
	retry := retryRequested
	report := isoContentionReport
	onContention := func() {
		if report != "" {
			fmt.Println(report)
			report = ""
		}
		if cancelWhileContended && !contended {
			contended = true
			time.AfterFunc(wait, cancel)
		}
		select {
		case <-retry:
			// Report from the next lock attempt, which starts after this request.
			report = isoRetryContentionReport
			retry = nil
		default:
		}
	}

	lock := func(ctx context.Context, path string) (func(), error) {
		return lockWindowsISOWithContention(ctx, path, onContention)
	}
	run := powershell
	dir := os.Getenv("OWNSAND_TEST_ISO_LOCK_DIR")
	if dir != "" {
		lock = fixtureISOLocker(dir, onContention)
		run = (&fakeISOHost{}).run
	}
	m, err := mountISOWith(ctx, path, func(ctx context.Context, script string, env ...string) ([]byte, error) {
		if script == isoQueryScript {
			fmt.Println("query")
		}
		return run(ctx, script, env...)
	}, lock, isoSettle{logger: lockTestLogger()})
	if cancelWhileContended {
		if contended && errors.Is(err, context.Canceled) {
			fmt.Println("canceled")
			return
		}
		if !contended && errors.Is(err, context.DeadlineExceeded) {
			fmt.Printf("no ISO lock contention within %s\n", isoReadinessWait)
		}
		t.Fatalf("the cancellation helper was not canceled while contended: err = %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer m.finish(lockTestLogger())
	if dir == "" {
		if !m.ours {
			t.Fatal("the first process left the ISO attached")
		}
		readISOMedia(t, m)
	}
	fmt.Println("reading")
	<-inputClosed
	if err := m.dismount(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func fixtureISOLocker(dir string, onContention func()) isoLocker {
	return func(ctx context.Context, path string) (func(), error) {
		return lockISOFile(ctx, dir, path, onContention)
	}
}

type isoProcess struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	lines <-chan string
}

const (
	isoCancellationWait = 500 * time.Millisecond
	isoReadinessWait    = time.Minute
)

// isoPipes holds both ends of the helper process's stdin and stdout pipes.
type isoPipes struct {
	stdinReader, stdinWriter   *os.File
	stdoutReader, stdoutWriter *os.File
}

// closeAll closes every end; ends that are already closed only return an ignored error.
func (p *isoPipes) closeAll() {
	for _, f := range []*os.File{p.stdinReader, p.stdinWriter, p.stdoutReader, p.stdoutWriter} {
		if f != nil {
			_ = f.Close()
		}
	}
}

// openISOPipes opens the stdin pipe and then the stdout pipe. When the second
// open fails it closes both ends of the stdin pipe before returning the error,
// so a failed setup never leaks the first pipe.
func openISOPipes(open func() (*os.File, *os.File, error)) (*isoPipes, error) {
	stdinReader, stdinWriter, err := open()
	if err != nil {
		return nil, fmt.Errorf("open the helper stdin pipe: %w", err)
	}
	stdoutReader, stdoutWriter, err := open()
	if err != nil {
		_ = stdinReader.Close()
		_ = stdinWriter.Close()
		return nil, fmt.Errorf("open the helper stdout pipe: %w", err)
	}
	return &isoPipes{stdinReader, stdinWriter, stdoutReader, stdoutWriter}, nil
}

func startISOProcess(t *testing.T, dir, path string, wait time.Duration) *isoProcess {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMountISOWindowsProcessHelper$")
	cmd.Env = append(os.Environ(), isoProcessPath+"="+path, "OWNSAND_TEST_ISO_LOCK_DIR="+dir, "OWNSAND_TEST_ISO_WAIT="+wait.String())
	pipes, err := openISOPipes(os.Pipe)
	if err != nil {
		t.Fatal(err)
	}
	// Every end stays owned by this helper instead of exec.Cmd, so each one is
	// closed exactly once on every path below; closing twice only returns an error.
	t.Cleanup(pipes.closeAll)
	stdin, stdout := pipes.stdinWriter, pipes.stdoutReader
	cmd.Stdin = pipes.stdinReader
	cmd.Stdout = pipes.stdoutWriter
	cmd.Stderr = pipes.stdoutWriter
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// The child owns its copies now; closing ours lets the reader see EOF when it exits.
	_ = pipes.stdinReader.Close()
	_ = pipes.stdoutWriter.Close()
	lines := make(chan string, 32)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		for range lines {
		}
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	})
	p := &isoProcess{cmd: cmd, stdin: stdin, lines: lines}
	p.expect(t, "waiting")
	p.send(t, isoAttemptCommand)
	return p
}

func (p *isoProcess) expect(t *testing.T, want string) {
	t.Helper()
	select {
	case got, ok := <-p.lines:
		if !ok || got != want {
			t.Fatalf("helper output = %q, want %q", got, want)
		}
		t.Log(got)
	case <-time.After(2 * time.Minute):
		t.Fatalf("helper did not report %q", want)
	}
}

func (p *isoProcess) send(t *testing.T, command string) {
	t.Helper()
	if _, err := fmt.Fprintln(p.stdin, command); err != nil {
		t.Fatal(err)
	}
}

func (p *isoProcess) finish(t *testing.T) {
	t.Helper()
	if err := p.stdin.Close(); err != nil {
		t.Fatal(err)
	}
	for line := range p.lines {
		t.Log(line)
	}
	if err := p.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestMountISOWindowsSerializesProcesses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "Windows Media.iso")
	lock := fixtureISOLocker(dir, nil)
	logger := lockTestLogger()
	ctx := testContext(t)
	host := &fakeISOHost{}
	var waiter *isoProcess
	run := func(ctx context.Context, script string, env ...string) ([]byte, error) {
		if script == isoDismountScript && host.count("dismount") == 1 {
			waiter.send(t, isoObserveRetryCommand)
			waiter.expect(t, isoRetryContentionReport)
		}
		return host.run(ctx, script, env...)
	}
	first, err := mountISOWith(ctx, path, run, lock, isoSettle{logger: lockTestLogger()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(first.releaseLock)

	canceled := startISOProcess(t, dir, strings.ToUpper(path), isoCancellationWait)
	canceled.expect(t, isoContentionReport)
	canceled.expect(t, "canceled")
	canceled.finish(t)

	other := startISOProcess(t, dir, filepath.Join(dir, "other.iso"), time.Minute)
	other.expect(t, "query")
	other.expect(t, "reading")
	other.finish(t)

	waiter = startISOProcess(t, dir, strings.ToUpper(path), time.Minute)
	waiter.expect(t, isoContentionReport)
	host.dismountErr = errors.New("transient dismount failure")
	first.release(ctx, logger)
	host.dismountErr = nil
	first.finish(logger)
	if got := host.count("dismount"); got != 2 || host.attached {
		t.Fatalf("dismounts = %d, attached = %t", got, host.attached)
	}
	waiter.expect(t, "query")
	waiter.expect(t, "reading")
	waiter.finish(t)
}

func TestMountISOWindowsReleasesLockOnProcessExit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "Windows Media.iso")
	holder := startISOProcess(t, dir, path, time.Minute)
	holder.expect(t, "query")
	holder.expect(t, "reading")
	waiter := startISOProcess(t, dir, path, time.Minute)
	waiter.expect(t, isoContentionReport)
	if err := holder.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waiter.expect(t, "query")
	waiter.expect(t, "reading")
	waiter.finish(t)
}

func TestMountISOWindowsLeavesPreAttachedMediaAttached(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "Windows Media.iso")
	ctx := testContext(t)
	host := &fakeISOHost{attached: true}
	m, err := mountISOWith(ctx, path, host.run, fixtureISOLocker(dir, nil), isoSettle{logger: lockTestLogger()})
	if err != nil {
		t.Fatal(err)
	}
	m.finish(lockTestLogger())
	if !host.attached || host.count("mount") != 0 || host.count("dismount") != 0 {
		t.Fatalf("the build changed a pre-attached ISO: %v", host.steps)
	}
	waiter := startISOProcess(t, dir, path, time.Minute)
	waiter.expect(t, "query")
	waiter.expect(t, "reading")
	waiter.finish(t)
}

// Run this on an elevated test host with a detached local x64 installation ISO.
// Only the mount and media read run. This test does not boot a VM.
func TestMountISOWindowsRealMedia(t *testing.T) {
	t.Parallel()
	path := os.Getenv("OWNSAND_IMAGEBUILD_TEST_ISO")
	if path == "" {
		t.Skip("set OWNSAND_IMAGEBUILD_TEST_ISO to a detached x64 installation ISO")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := testContext(t)
	first, err := mountISO(ctx, path, lockTestLogger())
	if err != nil {
		t.Fatal(err)
	}
	if !first.ours {
		first.finish(lockTestLogger())
		t.Fatal("start the test with the ISO detached")
	}
	// The fixture detaches only an attachment that it owns, under the ISO path
	// lock. After the lock is released, another build can attach the same ISO,
	// and the cleanup must leave that attachment in place.
	fixture := &isoFixtureMedia{path: path, run: powershell, lock: lockWindowsISO}
	t.Cleanup(func() {
		first.finish(lockTestLogger())
		// A failed final detach leaves the attachment with the fixture.
		fixture.adopt(first)
		// The ISO started detached. Restore that state if a helper stopped
		// before it completed cleanup or the pre-attached case failed.
		ctx, cancel := context.WithTimeout(context.Background(), isoFixtureCleanupTimeout)
		defer cancel()
		if err := fixture.cleanup(ctx); err != nil {
			t.Errorf("restore the detached state of the test ISO: %v", err)
		}
	})
	waiter := startISOProcess(t, "", strings.ToUpper(path), time.Minute)
	waiter.expect(t, isoContentionReport)
	readISOMedia(t, first)
	if err := first.dismount(ctx); err != nil {
		t.Fatal(err)
	}
	t.Log("first process finished reading and dismounted the ISO")
	waiter.expect(t, "query")
	waiter.expect(t, "reading")
	waiter.finish(t)
	attached, err := first.queryAttached(ctx)
	if err != nil || attached {
		t.Fatalf("final attach state = %t, err = %v", attached, err)
	}
	// The fixture owns this attachment from before the command runs, so the
	// cleanup also detaches a partial attach.
	if err := fixture.attach(ctx); err != nil {
		t.Fatal(err)
	}
	preAttached, err := mountISO(ctx, path, lockTestLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer preAttached.finish(lockTestLogger())
	if preAttached.ours {
		t.Fatal("the build took ownership of a pre-attached ISO")
	}
	readISOMedia(t, preAttached)
	preAttached.finish(lockTestLogger())
	attached, err = first.queryAttached(ctx)
	if err != nil || !attached {
		t.Fatalf("pre-attached media state = %t, err = %v", attached, err)
	}
	t.Log("the pre-attached ISO stayed attached after the build")
}

func readISOMedia(t *testing.T, m *mountedISO) {
	t.Helper()
	wim, err := m.installImage()
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(wim)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var prefix [8]byte
	if _, err := io.ReadFull(file, prefix[:]); err != nil {
		t.Fatal(err)
	}
}
