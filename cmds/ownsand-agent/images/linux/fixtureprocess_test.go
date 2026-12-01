// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
)

type imageFixtureProcess struct {
	done    chan struct{}
	waitErr error // read only after done closes
	ready   bool  // set when the test can clean up the child by PID
}

func startImageFixtureProcess(t *testing.T, cmd *exec.Cmd) *imageFixtureProcess {
	t.Helper()
	fixture := &imageFixtureProcess{done: make(chan struct{})}
	procgroup.Set(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !fixture.ready {
			// A failed readiness check may leave a child whose PID is unknown.
			_ = procgroup.Signal(cmd.Process, syscall.SIGKILL)
		} else {
			_ = cmd.Process.Kill()
		}
		<-fixture.done
	})
	go func() {
		fixture.waitErr = cmd.Wait()
		close(fixture.done)
	}()
	return fixture
}

func TestImageFixtureCleanupBeforeReadiness(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix process-group signals")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash is not available: %v", err)
	}

	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	notify := bufio.NewReader(read)
	var fixture *imageFixtureProcess
	var child *os.Process
	defer func() {
		if child != nil {
			_ = child.Kill()
			_ = child.Release()
		}
	}()
	if !t.Run("setup", func(t *testing.T) {
		// The stub reports its PID on a separate pipe and stays alive without
		// writing the readiness file. The pipe remains open in both processes.
		cmd := exec.Command(bash, "-c", `"$1" -c 'printf "%s\n" "$$"; exec sleep 60' & wait`, "wrapper", bash)
		cmd.Stdout = write
		fixture = startImageFixtureProcess(t, cmd)
		if err := write.Close(); err != nil {
			t.Fatal(err)
		}
		if err := read.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		line, err := notify.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(line))
		if err != nil || pid <= 1 {
			t.Fatalf("invalid stub PID %q", line)
		}
		child, err = os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		if err := child.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("stub stopped before setup failed: %v", err)
		}
		// Reading a directory as the marker triggers an error before PID collection.
		ready := filepath.Join(t.TempDir(), "ready")
		if err := os.Mkdir(ready, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadFile(ready); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("readiness check returned %v, want a marker read error", err)
		}
	}) {
		return
	}

	select {
	case <-fixture.done:
		var exit *exec.ExitError
		if !errors.As(fixture.waitErr, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
			t.Fatalf("wrapper exit = %v, want SIGKILL", fixture.waitErr)
		}
	default:
		t.Fatal("cleanup did not join the wrapper")
	}
	if err := read.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if line, err := notify.ReadString('\n'); line != "" || err != io.EOF {
		t.Fatalf("stub pipe after cleanup = %q, %v, want EOF", line, err)
	}
}
