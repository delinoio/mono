// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandrun/internal/cli"
)

// credentialWait reports whether the process is blocked on the credential
// input. A permission error means the test cannot observe the process at all
// (Yama ptrace_scope, missing CAP_SYS_PTRACE, hidepid), so it returns that
// error. Other errors, such as a vanished thread, mean "not ready yet".
//
// The FIFO opened by os.ReadFile can use Go's poller. Inherited stdin is
// blocking, so a thread must be in read(0, ...) while it waits for data.
func credentialWait(pid int, fifo string) (bool, error) {
	proc := filepath.Join("/proc", strconv.Itoa(pid))
	if fifo != "" {
		fds, err := os.ReadDir(filepath.Join(proc, "fd"))
		if errors.Is(err, fs.ErrPermission) {
			return false, err
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(proc, "fd", fd.Name()))
			if errors.Is(err, fs.ErrPermission) {
				return false, err
			}
			if err == nil && target == fifo {
				return true, nil
			}
		}
		return false, nil
	}
	threads, err := os.ReadDir(filepath.Join(proc, "task"))
	if errors.Is(err, fs.ErrPermission) {
		return false, err
	}
	read := strconv.Itoa(syscall.SYS_READ)
	for _, thread := range threads {
		inCall, err := os.ReadFile(filepath.Join(proc, "task", thread.Name(), "syscall"))
		if errors.Is(err, fs.ErrPermission) {
			return false, err
		}
		if err != nil {
			continue
		}
		fields := strings.Fields(string(inCall))
		if len(fields) >= 2 && fields[0] == read && fields[1] == "0x0" {
			return true, nil
		}
	}
	return false, nil
}

func TestSecondInterruptEndsBlockedCredentialRead(t *testing.T) {
	for _, input := range []string{"fifo", "stdin"} {
		t.Run(input, func(t *testing.T) {
			testBlockedCredentialInterrupt(t, input, acknowledgeInterrupt, 5*time.Second)
		})
	}
}

// The parent of a background job in a non-interactive shell starts the CLI
// with SIGINT ignored. The second interrupt must still end it, with status 130.
func TestSecondInterruptEndsBlockedCredentialReadWithInheritedIgnore(t *testing.T) {
	for _, input := range []string{"fifo", "stdin"} {
		t.Run(input, func(t *testing.T) {
			testBlockedCredentialInterrupt(t, input, acknowledgeIgnoredInterrupt, 5*time.Second)
		})
	}
}

// A second interrupt that arrives after the cancellation and before the
// handoff must end the command like one after the handoff. The test holds the
// handoff closed while it delivers that interrupt.
func TestSecondInterruptBeforeHandoffEndsBlockedCredentialRead(t *testing.T) {
	for _, input := range []string{"fifo", "stdin"} {
		t.Run(input, func(t *testing.T) {
			testBlockedCredentialInterrupt(t, input, gateInterrupt, 5*time.Second)
		})
	}
}

func TestSecondInterruptBeforeHandoffEndsBlockedCredentialReadWithInheritedIgnore(t *testing.T) {
	for _, input := range []string{"fifo", "stdin"} {
		t.Run(input, func(t *testing.T) {
			testBlockedCredentialInterrupt(t, input, gateIgnoredInterrupt, 5*time.Second)
		})
	}
}

// gateSettle is the time that the child gets to receive the second interrupt
// while the test holds the handoff closed.
const gateSettle = 300 * time.Millisecond

func testBlockedCredentialInterrupt(t *testing.T, input, mode string, exitTimeout time.Duration) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	srv.Config.Protocols = new(http.Protocols)
	srv.Config.Protocols.SetHTTP1(true)
	srv.Config.Protocols.SetUnencryptedHTTP2(true)
	srv.Start()
	t.Cleanup(srv.Close)
	args := []string{"--org", "sandrun-org", "ownsand", "link", "--ownsand-org", "ownsand-org"}
	var fifo string
	var stdin *os.File
	switch input {
	case "fifo":
		// Match the resolved path that /proc reports for the open file.
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		fifo = filepath.Join(dir, "key.fifo")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		// Keep a writer open without sending data or EOF.
		hold, err := os.OpenFile(fifo, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = hold.Close() })
		args = append(args, "--api-key-file", fifo)
	case "stdin":
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = w.Close()
			_ = r.Close()
		})
		stdin = r
	}
	cmd := sandRunCommand(t, srv.URL, args...)
	gated := mode == gateInterrupt || mode == gateIgnoredInterrupt
	if mode == acknowledgeIgnoredInterrupt || mode == gateIgnoredInterrupt {
		// A shell trap with an empty command ignores SIGINT, and exec keeps the
		// disposition. This starts the CLI the way a background job would.
		wrapped := exec.Command("sh", append([]string{"-c", `trap "" INT; exec "$0" "$@"`, cmd.Path}, cmd.Args[1:]...)...)
		wrapped.Env = cmd.Env
		cmd = wrapped
	}
	if stdin != nil {
		cmd.Stdin = stdin
	}
	ack, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ack.Close()
	defer writer.Close()
	cmd.ExtraFiles = []*os.File{writer}
	var openGate func()
	if gated {
		gateReader, gateWriter, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer gateReader.Close()
		defer gateWriter.Close()
		cmd.ExtraFiles = append(cmd.ExtraFiles, gateReader)
		openGate = func() {
			if err := gateWriter.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
	cmd.Env = append(cmd.Env, runSandRunMain+"="+mode)
	ended := startSandRun(t, cmd)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	deadline := time.After(10 * time.Second)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		waiting, err := credentialWait(cmd.Process.Pid, fifo)
		if err != nil {
			t.Skipf("cannot observe the SandRun credential read: /proc access is denied (ptrace_scope, CAP_SYS_PTRACE or hidepid): %v", err)
		}
		if waiting {
			break
		}
		select {
		case <-ended:
			t.Fatalf("SandRun exited before opening credential input: %v", cmd.ProcessState)
		case <-deadline:
			t.Fatal("SandRun did not reach the credential read")
		case <-tick.C:
		}
	}

	sendInterrupt := func(ordinal string) {
		t.Helper()
		select {
		case <-ended:
			t.Fatalf("SandRun exited before the %s interrupt: %v", ordinal, cmd.ProcessState)
		default:
		}
		if err := cmd.Process.Signal(syscall.SIGINT); err != nil {
			t.Fatalf("send the %s SIGINT: %v", ordinal, err)
		}
	}
	readAcknowledgment := func(ordinal string) {
		t.Helper()
		if err := ack.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var marker [1]byte
		if _, err := io.ReadFull(ack, marker[:]); err != nil {
			t.Fatalf("wait for acknowledgment of the %s SIGINT: %v", ordinal, err)
		}
	}
	sendInterrupt("first")
	readAcknowledgment("first")
	sendInterrupt("second")
	if gated {
		// The acknowledgment came from the child before the handoff. Give the
		// signal time to reach the child's handler while the gate is closed.
		// Opening early is still correct, since the handoff then restores the
		// disposition before the signal arrives, but the delay is what makes
		// the test cover the window.
		time.Sleep(gateSettle)
		openGate()
	}
	select {
	case <-ended:
		if mode == acknowledgeIgnoredInterrupt || mode == gateIgnoredInterrupt {
			if code := cmd.ProcessState.ExitCode(); code != cli.ExitInterrupted {
				t.Fatalf("SandRun ended with %v, want exit %d", cmd.ProcessState, cli.ExitInterrupted)
			}
		} else if status := cmd.ProcessState.Sys().(syscall.WaitStatus); status.Signal() != syscall.SIGINT {
			t.Fatalf("SandRun ended with %v, want SIGINT", cmd.ProcessState)
		}
	case <-time.After(exitTimeout):
		t.Fatal("SandRun did not exit after the second SIGINT")
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("SandRun sent %d requests during credential input", got)
	}
}
