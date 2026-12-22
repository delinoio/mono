// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// envHelperMode makes the test binary act as a child process for the process
// tests below: it writes to both output streams and then exits or blocks.
const envHelperMode = "OWNSAND_E2E_HELPER_MODE"

const envHelperOutputHoldAddr = "OWNSAND_E2E_HELPER_OUTPUT_HOLD_ADDR"

// envHelperCaseCount and envHelperCaseDuration configure helperSerialCases.
const (
	envHelperCaseCount    = "OWNSAND_E2E_HELPER_CASE_COUNT"
	envHelperCaseDuration = "OWNSAND_E2E_HELPER_CASE_DURATION"
)

// helperMode is the behavior of the helper process.
type helperMode string

const (
	// helperExit writes the output and exits with status 0.
	helperExit helperMode = "exit"
	// helperFail writes the output and exits with status 1.
	helperFail helperMode = "fail"
	// helperBlock writes the output and waits until it is signaled.
	helperBlock helperMode = "block"
	// helperSpawn starts a descendant with the same output descriptors.
	helperSpawn helperMode = "spawn"
	// helperHoldOutput writes the output and waits for the test to close its connection.
	helperHoldOutput helperMode = "hold-output"
	// helperLeak starts a descendant that holds the output descriptors, then
	// exits with status 0 without waiting for it.
	helperLeak helperMode = "leak"
	// helperLeakFail is helperLeak with exit status 1.
	helperLeakFail helperMode = "leak-fail"
	// helperSerialCases runs the number of cases in envHelperCaseCount one
	// after the other. Each case takes envHelperCaseDuration and writes a
	// line when it ends. The helper exits with status 0 after the last case.
	helperSerialCases helperMode = "serial-cases"
	// helperTerminate waits for SIGTERM and logs that it received the signal.
	helperTerminate helperMode = "terminate"
)

// TestHelperProcess is the body of the child process, not a test. The final
// line of each stream has no trailing newline.
func TestHelperProcess(t *testing.T) {
	t.Parallel()
	mode := helperMode(os.Getenv(envHelperMode))
	if mode == "" {
		t.Skip("only runs as a helper process")
	}
	if mode == helperSpawn {
		bin, args := helperArgs()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), envHelperMode+"="+string(helperHoldOutput))
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
	if mode == helperLeak || mode == helperLeakFail {
		bin, args := helperArgs()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), envHelperMode+"="+string(helperHoldOutput))
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if mode == helperLeakFail {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if mode == helperSerialCases {
		count, err := strconv.Atoi(os.Getenv(envHelperCaseCount))
		if err != nil {
			t.Fatal(err)
		}
		duration, err := time.ParseDuration(os.Getenv(envHelperCaseDuration))
		if err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= count; i++ {
			time.Sleep(duration)
			fmt.Fprintf(os.Stdout, "case %d done\n", i)
		}
		os.Exit(0)
	}
	if mode == helperTerminate {
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, syscall.SIGTERM)
		os.Stderr.WriteString("ready\n")
		select {
		case <-signals:
			os.Stderr.WriteString("sigterm\n")
		case <-time.After(time.Minute):
			os.Exit(2)
		}
	}
	if _, err := os.Stdout.WriteString("out-1\nout-final"); err != nil {
		t.Fatalf("write helper stdout: %v", err)
	}
	if _, err := os.Stderr.WriteString("err-1\nerr-final"); err != nil {
		t.Fatalf("write helper stderr: %v", err)
	}
	if mode == helperBlock {
		if addr := os.Getenv(envHelperOutputHoldAddr); addr != "" {
			// Dialing after the writes signals that the output is in the
			// pipes. Keep the connection open until the process ends.
			conn, err := net.DialTimeout("tcp4", addr, 10*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
		}
		time.Sleep(time.Minute)
	}
	if mode == helperHoldOutput {
		conn, err := net.DialTimeout("tcp4", os.Getenv(envHelperOutputHoldAddr), 10*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		// Dialing after the writes signals that diagnostic output is ready.
		_, _ = io.Copy(io.Discard, conn)
		conn.Close()
	}
	if mode == helperFail {
		os.Exit(1)
	}
	os.Exit(0)
}

func helperArgs() (string, []string) {
	return os.Args[0], []string{"-test.run=^TestHelperProcess$"}
}

func TestTypeScriptSDKLauncherExit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode helperMode
		code int
	}{
		{mode: helperExit, code: 0},
		{mode: helperFail, code: 1},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			bin, args := helperArgs()
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Env = append(os.Environ(), envHelperMode+"="+string(tc.mode))
			out, err := runTypeScriptSDKCommand(cmd)
			if tc.code == 0 {
				if err != nil {
					t.Fatalf("launcher failed: %v\n%s", err, out)
				}
			} else {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != tc.code {
					t.Fatalf("launcher error = %v, want exit status %d\n%s", err, tc.code, out)
				}
			}
			if got, want := string(out), "out-1\nout-finalerr-1\nerr-final"; got != want {
				t.Fatalf("combined output = %q, want %q", got, want)
			}
		})
	}
}

// TestTypeScriptSDKLauncherTeardown checks that the launcher exiting while a
// descendant holds the output pipe returns within the drain delay, kills the
// descendant, and keeps the launcher result distinguishable.
func TestTypeScriptSDKLauncherTeardown(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot signal a process group; the descendant outlives the launcher")
	}
	for _, tc := range []struct {
		mode helperMode
		// wantExitCode is the launcher exit status, or -1 for exec.ErrWaitDelay.
		wantExitCode int
	}{
		{mode: helperLeak, wantExitCode: -1},
		{mode: helperLeakFail, wantExitCode: 1},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			t.Parallel()
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			if err := listener.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			// The context is never canceled, so only the teardown after the
			// launcher exit can stop the descendant.
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			bin, args := helperArgs()
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Env = append(os.Environ(), envHelperMode+"="+string(tc.mode),
				envHelperOutputHoldAddr+"="+listener.Addr().String())
			type result struct {
				out     []byte
				err     error
				elapsed time.Duration
			}
			done := make(chan result, 1)
			go func() {
				start := time.Now()
				out, err := runTypeScriptSDKCommand(cmd)
				done <- result{out, err, time.Since(start)}
			}()

			conn, err := listener.Accept()
			if err != nil {
				t.Fatalf("descendant did not signal readiness: %v", err)
			}
			defer conn.Close()

			const schedulingTolerance = 5 * time.Second
			var got result
			select {
			case got = <-done:
			case <-time.After(typeScriptSDKPipeDrainDelay + schedulingTolerance):
				t.Fatal("launcher did not return within the pipe-drain delay and scheduling tolerance")
			}
			if got.elapsed > typeScriptSDKPipeDrainDelay+schedulingTolerance {
				t.Errorf("launcher returned after %s, want within %s", got.elapsed, typeScriptSDKPipeDrainDelay+schedulingTolerance)
			}
			var exitErr *exec.ExitError
			switch {
			case tc.wantExitCode < 0:
				if !errors.Is(got.err, exec.ErrWaitDelay) {
					t.Errorf("launcher error = %v, want exec.ErrWaitDelay", got.err)
				}
			case !errors.As(got.err, &exitErr) || exitErr.ExitCode() != tc.wantExitCode:
				t.Errorf("launcher error = %v, want exit status %d", got.err, tc.wantExitCode)
			case errors.Is(got.err, exec.ErrWaitDelay):
				t.Errorf("launcher error = %v, must not report exec.ErrWaitDelay for a failed launcher", got.err)
			}
			for _, want := range []string{"out-final", "err-final"} {
				if !strings.Contains(string(got.out), want) {
					t.Errorf("missing %q in combined output %q", want, got.out)
				}
			}

			// The killed descendant closes its connection; a living one keeps
			// it open until the fixture closes it.
			if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var probe [1]byte
			if _, err := conn.Read(probe[:]); !errors.Is(err, io.EOF) {
				t.Fatalf("descendant connection read = %v, want %v (descendant is still alive)", err, io.EOF)
			}
		})
	}
}

func TestTypeScriptSDKOutputIsBounded(t *testing.T) {
	t.Parallel()
	b := &tailBuffer{max: 8}
	for _, chunk := range []string{"0123", "4567", "89", "abcdefghij"} {
		if n, err := b.Write([]byte(chunk)); err != nil || n != len(chunk) {
			t.Fatalf("Write(%q) = %d, %v", chunk, n, err)
		}
	}
	if got, want := string(b.Bytes()), "[12 earlier output bytes dropped]\n"+"cdefghij"; got != want {
		// 0123456789 plus abcdefghij is 20 bytes; the last 8 are kept.
		t.Fatalf("Bytes() = %q, want %q", got, want)
	}
	small := &tailBuffer{max: 8}
	_, _ = small.Write([]byte("abc"))
	if got := string(small.Bytes()); got != "abc" {
		t.Fatalf("Bytes() = %q, want %q", got, "abc")
	}
}

func TestTypeScriptSDKLauncherTimeout(t *testing.T) {
	t.Parallel()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := listener.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	bin, args := helperArgs()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), envHelperMode+"="+string(helperSpawn),
		envHelperOutputHoldAddr+"="+listener.Addr().String())
	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		out, err := runTypeScriptSDKCommand(cmd)
		done <- result{out, err}
	}()

	conn, err := listener.Accept()
	if err != nil {
		t.Fatalf("descendant did not signal readiness: %v", err)
	}
	defer conn.Close()

	// Arm the short deadline after the descendant has inherited the pipe and
	// written its diagnostics. The launcher sees the same cancellation signal
	// as it does when the relay test's context deadline expires.
	deadline, stop := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer stop()
	<-deadline.Done()
	cancel()
	expiresAt, _ := deadline.Deadline()
	const schedulingTolerance = 2 * time.Second
	select {
	case got := <-done:
		var exitErr *exec.ExitError
		if !errors.As(got.err, &exitErr) {
			t.Fatalf("launcher error = %v, want a process exit error\n%s", got.err, got.out)
		}
		for _, want := range []string{"out-final", "err-final"} {
			if !strings.Contains(string(got.out), want) {
				t.Errorf("missing %q in combined output %q", want, got.out)
			}
		}
	case <-time.After(time.Until(expiresAt.Add(typeScriptSDKPipeDrainDelay + schedulingTolerance))):
		t.Fatal("launcher did not return within the pipe-drain delay and scheduling tolerance")
	}

	wantReadErr := io.EOF
	readTimeout := schedulingTolerance
	if runtime.GOOS == "windows" {
		// Windows cancels the direct child. The descendant keeps the pipe
		// open until the fixture closes this connection.
		wantReadErr = os.ErrDeadlineExceeded
		readTimeout = 100 * time.Millisecond
	}
	if err := conn.SetReadDeadline(time.Now().Add(readTimeout)); err != nil {
		t.Fatal(err)
	}
	var probe [1]byte
	if _, err := conn.Read(probe[:]); !errors.Is(err, wantReadErr) {
		t.Fatalf("descendant connection read = %v, want %v", err, wantReadErr)
	}
}

func wantHelperLines(name string) []string {
	return []string{name + ": out-1", name + ": out-final", name + ": err-1", name + ": err-final"}
}

// assertHelperLines checks the lines of both streams, in any order across the
// streams.
func assertHelperLines(t *testing.T, logs *logSink, name string) {
	t.Helper()
	logs.mu.Lock()
	got := slices.Clone(logs.lines)
	logs.mu.Unlock()
	// A test binary may print its own lines after the helper output.
	for _, want := range wantHelperLines(name) {
		if !slices.Contains(got, want) {
			t.Errorf("missing log line %q in %q", want, got)
		}
	}
}

func assertNoScanners(t *testing.T, logs *logSink) {
	t.Helper()
	if n := logs.scanners.Load(); n != 0 {
		t.Errorf("%d log scanners still run", n)
	}
}

func TestStartProcessExitReleasesLogs(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	bin, args := helperArgs()
	var cleanupStarted time.Time
	if !t.Run("run", func(t *testing.T) {
		p := startProcess(t, logs, "child", []string{envHelperMode + "=" + string(helperExit)}, bin, args...)
		select {
		case <-p.done:
		case <-time.After(30 * time.Second):
			t.Fatal("the process did not finish")
		}
		if !p.cmd.ProcessState.Success() {
			t.Fatalf("the process did not exit successfully: %v", p.cmd.ProcessState)
		}
		cleanupStarted = time.Now()
	}) {
		return
	}
	if elapsed := time.Since(cleanupStarted); elapsed >= 10*time.Second {
		t.Errorf("cleanup of an exited process took %s, want under 10s", elapsed)
	}
	assertNoScanners(t, logs)
	assertHelperLines(t, logs, "child")
}

func TestStartProcessCleanupStopsAndReleasesLogs(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	bin, args := helperArgs()
	mode, ready := helperTerminate, "child: ready"
	if runtime.GOOS == "windows" {
		mode, ready = helperBlock, "child: err-1"
	}
	var p *proc
	var cleanupStarted time.Time
	if !t.Run("run", func(t *testing.T) {
		p = startProcess(t, logs, "child", []string{envHelperMode + "=" + string(mode)}, bin, args...)
		deadline := time.Now().Add(30 * time.Second)
		for !logs.hasLine(ready) {
			if time.Now().After(deadline) {
				t.Fatalf("the process did not log %q", ready)
			}
			time.Sleep(10 * time.Millisecond)
		}
		cleanupStarted = time.Now()
	}) {
		return
	}
	if elapsed := time.Since(cleanupStarted); runtime.GOOS == "windows" && elapsed >= 10*time.Second {
		t.Errorf("Windows cleanup took %s, want under 10s", elapsed)
	}
	// The subtest cleanup stopped the process.
	select {
	case <-p.done:
	default:
		t.Fatal("the process is still running after the cleanup")
	}
	if mode == helperTerminate && !logs.hasLine("child: sigterm") {
		t.Error("the process did not log that it received SIGTERM")
	}
	assertNoScanners(t, logs)
	assertHelperLines(t, logs, "child")
}

func TestStartProcessCrashReleasesLogs(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	bin, args := helperArgs()
	var p *proc
	t.Run("run", func(t *testing.T) {
		p = startProcess(t, logs, "child", []string{envHelperMode + "=" + string(helperBlock)}, bin, args...)
		deadline := time.Now().Add(30 * time.Second)
		for !logs.hasLine("child: err-1") {
			if time.Now().After(deadline) {
				t.Fatal("the process wrote no output")
			}
			time.Sleep(10 * time.Millisecond)
		}
		killProcess(t, p)
		assertNoScanners(t, logs)
		assertHelperLines(t, logs, "child")
	})
	assertNoScanners(t, logs)
}

func TestStartProcessDrainsInheritedLogs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		kill bool
	}{
		{name: "cleanup"},
		{name: "force-kill", kill: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			if err := listener.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}

			logs := &logSink{}
			defer logs.dump(t)
			bin, args := helperArgs()
			var p *proc
			var conn net.Conn
			var stopStarted time.Time
			if !t.Run("stop", func(tChild *testing.T) {
				p = startProcess(tChild, logs, "child", []string{
					envHelperMode + "=" + string(helperSpawn),
					envHelperOutputHoldAddr + "=" + listener.Addr().String(),
				}, bin, args...)
				var err error
				conn, err = listener.Accept()
				if err != nil {
					tChild.Fatalf("descendant did not signal readiness: %v", err)
				}
				// Keep the descendant running through child cleanup. Release
				// its descriptors independently if the harness waits too long.
				release := time.AfterFunc(6*time.Second, func() { _ = conn.Close() })
				t.Cleanup(func() {
					release.Stop()
					_ = conn.Close()
				})

				stopStarted = time.Now()
				if tc.kill {
					killProcess(tChild, p)
					select {
					case <-p.done:
					default:
						tChild.Fatal("killProcess returned before process and log cleanup finished")
					}
				}
			}) {
				return
			}

			elapsed := time.Since(stopStarted)
			const stopLimit = 4 * time.Second // Two seconds to drain, plus scheduling time.
			if elapsed > stopLimit {
				t.Errorf("process and log cleanup took %s, want at most %s", elapsed, stopLimit)
			}
			select {
			case <-p.done:
			default:
				t.Fatal("test cleanup returned before process and log cleanup finished")
			}
			state := p.cmd.ProcessState
			t.Logf("cleanup finished in %s with %v", elapsed, state)
			if runtime.GOOS == "windows" {
				// Go's Process.Kill uses TerminateProcess with status 1.
				if state.ExitCode() != 1 {
					t.Errorf("process status = %v, want exit status 1", state)
				}
			} else {
				want := syscall.SIGTERM
				if tc.kill {
					want = syscall.SIGKILL
				}
				if got := state.Sys().(syscall.WaitStatus).Signal(); got != want {
					t.Errorf("process signal = %v, want %v", got, want)
				}
			}
			assertHelperLines(t, logs, "child")
			assertNoScanners(t, logs)

			// The descendant keeps the inherited descriptors open until
			// the test closes its connection.
			if err := conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			var probe [1]byte
			if _, err := conn.Read(probe[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("descendant stopped holding the descriptors before cleanup finished: %v", err)
			}
		})
	}
}

func TestStartProcessFailureReleasesLogs(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	_, err := launchProcess(logs, "missing", nil, "/nonexistent/ownsand-e2e-binary")
	if err == nil {
		t.Fatal("starting a missing executable succeeded")
	}
	assertNoScanners(t, logs)
}

func TestLogSinkWriterRetainsFinalLine(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	w, done := logs.writer("p")
	if _, err := w.Write([]byte("a\nb")); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	<-done
	logs.mu.Lock()
	defer logs.mu.Unlock()
	if want := []string{"p: a", "p: b"}; !slices.Equal(logs.lines, want) {
		t.Fatalf("lines = %q, want %q", logs.lines, want)
	}
}

func TestLogSinkScanErrorDoesNotBlockWriter(t *testing.T) {
	t.Parallel()
	logs := &logSink{}
	w, done := logs.writer("p")
	// A line above the scanner limit stops the scan with an error.
	go func() { _, _ = w.Write(make([]byte, 2<<20)) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the scanner did not stop on a line that is too long")
	}
	// The reader is closed, so a later write fails instead of blocking.
	errc := make(chan error, 1)
	go func() { _, err := w.Write([]byte("more\n")); errc <- err }()
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("write after the scan error succeeded")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("write blocked after the scan error")
	}
	_ = w.Close()
}

// TestDefaultLinuxGuestRuntime checks the runtime of the stacks that create
// LINUX sandboxes without selecting a runtime: the process runtime runs only
// guests of the host OS, so a macOS host uses the Virtualization.framework
// runtime when the base image is set and skips the test without it, instead
// of failing every create with failed_precondition.
func TestDefaultLinuxGuestRuntime(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		goos, kernel, rootfs string
		want                 linuxGuestRuntime
		reason               string
	}{
		{goos: "linux", want: linuxGuestRuntimeProcess},
		{goos: "linux", kernel: "k", rootfs: "r", want: linuxGuestRuntimeProcess},
		{goos: "darwin", kernel: "k", rootfs: "r", want: linuxGuestRuntimeVirtualization},
		{goos: "darwin", want: linuxGuestRuntimeUnavailable, reason: envVZKernel},
		{goos: "darwin", kernel: "k", want: linuxGuestRuntimeUnavailable, reason: envVZRootfs},
		{goos: "windows", kernel: "k", rootfs: "r", want: linuxGuestRuntimeUnavailable, reason: "windows host"},
	} {
		got, reason := defaultLinuxGuestRuntime(tc.goos, tc.kernel, tc.rootfs)
		if got != tc.want || (tc.reason == "") != (reason == "") || !strings.Contains(reason, tc.reason) {
			t.Errorf("defaultLinuxGuestRuntime(%q, %q, %q) = (%v, %q), want (%v, containing %q)", tc.goos, tc.kernel, tc.rootfs, got, reason, tc.want, tc.reason)
		}
	}
}

// recordingReporter records the failures that stopProcess reports.
type recordingReporter struct {
	mu       sync.Mutex
	failures []string
}

func (r *recordingReporter) Helper() {}

func (r *recordingReporter) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func (r *recordingReporter) recorded() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.failures...)
}

// stuckProcessStopper returns a stopper with short waits and signal and kill
// functions that only record their calls, so the tests need no POSIX signal.
func stuckProcessStopper(killErr error, calls *[]string) processStopper {
	return processStopper{
		signal: func(*proc) error {
			*calls = append(*calls, "signal")
			return nil
		},
		kill: func(*proc) error {
			*calls = append(*calls, "kill")
			return killErr
		},
		gracePeriod: 20 * time.Millisecond,
		killWait:    20 * time.Millisecond,
	}
}

func TestStopProcessReportsBoundedFailureAndRunsLaterCleanups(t *testing.T) {
	t.Parallel()
	p := &proc{name: "stuck-child", done: make(chan struct{})} // done never closes
	var calls []string
	stopper := stuckProcessStopper(errors.New("access denied"), &calls)
	reporter := &recordingReporter{}
	laterCleanupRan := false
	t.Run("owner", func(t *testing.T) {
		// Cleanups run last-in first-out: the later cleanup is registered
		// first, like a resource that startProcessFor's cleanup must not block.
		t.Cleanup(func() { laterCleanupRan = true })
		t.Cleanup(func() { stopper.stopProcess(reporter, p) })
	})
	if !laterCleanupRan {
		t.Error("the cleanup registered before the process cleanup did not run")
	}
	if got, want := strings.Join(calls, ","), "signal,kill"; got != want {
		t.Errorf("calls = %q, want %q", got, want)
	}
	failures := reporter.recorded()
	if len(failures) != 1 {
		t.Fatalf("failures = %q, want exactly one", failures)
	}
	for _, want := range []string{"stuck-child", "did not exit", "access denied"} {
		if !strings.Contains(failures[0], want) {
			t.Errorf("failure %q does not contain %q", failures[0], want)
		}
	}
}

func TestStopProcessOmitsExpectedKillError(t *testing.T) {
	t.Parallel()
	p := &proc{name: "stuck-child", done: make(chan struct{})}
	var calls []string
	reporter := &recordingReporter{}
	stuckProcessStopper(os.ErrProcessDone, &calls).stopProcess(reporter, p)
	failures := reporter.recorded()
	if len(failures) != 1 || !strings.Contains(failures[0], "stuck-child") {
		t.Fatalf("failures = %q, want one naming the process", failures)
	}
	if strings.Contains(failures[0], "kill failed") {
		t.Errorf("failure %q reports an expected kill error", failures[0])
	}
}

func TestStopProcessAcceptsCompletionAfterEscalation(t *testing.T) {
	t.Parallel()
	p := &proc{name: "slow-child", done: make(chan struct{})}
	var calls []string
	stopper := stuckProcessStopper(nil, &calls)
	stopper.killWait = 5 * time.Second
	kill := stopper.kill
	// The process completes only after the kill, as a draining process does.
	stopper.kill = func(p *proc) error {
		err := kill(p)
		go func() {
			time.Sleep(20 * time.Millisecond)
			close(p.done)
		}()
		return err
	}
	reporter := &recordingReporter{}
	stopper.stopProcess(reporter, p)
	if failures := reporter.recorded(); len(failures) != 0 {
		t.Errorf("failures = %q, want none", failures)
	}
	if got, want := strings.Join(calls, ","), "signal,kill"; got != want {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

func TestStopProcessSkipsKillWhenGracefulStopCompletes(t *testing.T) {
	t.Parallel()
	p := &proc{name: "polite-child", done: make(chan struct{})}
	var calls []string
	stopper := stuckProcessStopper(nil, &calls)
	stopper.gracePeriod = 5 * time.Second
	signal := stopper.signal
	stopper.signal = func(p *proc) error {
		err := signal(p)
		// The process exited but its log scanners are still draining.
		go func() {
			time.Sleep(20 * time.Millisecond)
			close(p.done)
		}()
		return err
	}
	reporter := &recordingReporter{}
	stopper.stopProcess(reporter, p)
	if failures := reporter.recorded(); len(failures) != 0 {
		t.Errorf("failures = %q, want none", failures)
	}
	if got, want := strings.Join(calls, ","), "signal"; got != want {
		t.Errorf("calls = %q, want %q", got, want)
	}
}

// scaledLauncher is the launcher budget of the real test with every duration
// divided by the same factor.
var scaledLauncher = struct {
	caseTimeout time.Duration
	overhead    time.Duration
	// oldDeadline is the five-minute deadline of the real launcher before the
	// budget covered two full cases, at the same scale.
	oldDeadline time.Duration
}{
	caseTimeout: 180 * time.Second / 90,
	overhead:    time.Minute / 90,
	oldDeadline: 5 * time.Minute / 90,
}

func TestTypeScriptSDKLauncherBudget(t *testing.T) {
	t.Parallel()
	got := typeScriptSDKLauncherBudget(typeScriptSDKCaseTimeout, typeScriptSDKCaseCount, typeScriptSDKLauncherOverhead)
	if want := 7 * time.Minute; got != want {
		t.Fatalf("launcher budget = %s, want %s", got, want)
	}
	if floor := 2*180*time.Second + time.Minute; got < floor {
		t.Fatalf("launcher budget = %s, want at least two 180-second cases plus one minute (%s)", got, floor)
	}
}

// TestTypeScriptSDKLauncherSerialCases runs two serial cases at their full
// deadline with scaled durations. Their combined time exceeds the old
// shared deadline, so the old deadline cancels the second case, while the
// budget passes both.
func TestTypeScriptSDKLauncherSerialCases(t *testing.T) {
	t.Parallel()
	budget := typeScriptSDKLauncherBudget(scaledLauncher.caseTimeout, typeScriptSDKCaseCount, scaledLauncher.overhead)
	run := func(t *testing.T, deadline time.Duration) ([]byte, time.Duration, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), deadline)
		defer cancel()
		bin, args := helperArgs()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Env = append(os.Environ(), envHelperMode+"="+string(helperSerialCases),
			envHelperCaseCount+"="+strconv.Itoa(typeScriptSDKCaseCount),
			envHelperCaseDuration+"="+scaledLauncher.caseTimeout.String())
		start := time.Now()
		out, err := runTypeScriptSDKCommand(cmd)
		return out, time.Since(start), err
	}

	t.Run("budget passes both cases", func(t *testing.T) {
		t.Parallel()
		out, elapsed, err := run(t, budget)
		if err != nil {
			t.Fatalf("launcher failed: %v\n%s", err, out)
		}
		if elapsed <= scaledLauncher.oldDeadline {
			t.Fatalf("launcher ran %s, want more than the scaled old deadline %s", elapsed, scaledLauncher.oldDeadline)
		}
		for _, want := range []string{"case 1 done", "case 2 done"} {
			if !strings.Contains(string(out), want) {
				t.Errorf("missing %q in combined output %q", want, out)
			}
		}
	})
	t.Run("old deadline stops the second case", func(t *testing.T) {
		t.Parallel()
		out, _, err := run(t, scaledLauncher.oldDeadline)
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("launcher error = %v, want a process exit error from the cancellation\n%s", err, out)
		}
		if !strings.Contains(string(out), "case 1 done") || strings.Contains(string(out), "case 2 done") {
			t.Errorf("combined output = %q, want the first case only", out)
		}
	})
}

// TestTypeScriptSDKLauncherStall checks that a launcher that stalls beyond
// the scaled budget is cancelled and drained within the pipe-drain delay.
func TestTypeScriptSDKLauncherStall(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot signal a process group; the descendant outlives the launcher")
	}
	budget := typeScriptSDKLauncherBudget(scaledLauncher.caseTimeout, typeScriptSDKCaseCount, scaledLauncher.overhead)
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	defer cancel()
	bin, args := helperArgs()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(os.Environ(), envHelperMode+"="+string(helperBlock))
	start := time.Now()
	out, err := runTypeScriptSDKCommand(cmd)
	elapsed := time.Since(start)
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("launcher error = %v, want a process exit error from the cancellation\n%s", err, out)
	}
	const schedulingTolerance = 5 * time.Second
	if want := budget + typeScriptSDKPipeDrainDelay + schedulingTolerance; elapsed > want {
		t.Errorf("launcher returned after %s, want within %s", elapsed, want)
	}
	if elapsed < budget {
		t.Errorf("launcher returned after %s, before its %s deadline", elapsed, budget)
	}
	if !strings.Contains(string(out), "out-final") {
		t.Errorf("missing %q in combined output %q", "out-final", out)
	}
}
