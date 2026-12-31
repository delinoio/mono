// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// stalledTeardownBound is how long a teardown with a stalled console log may
// take. It is below stopTimeout, so a stop that only gave up on its worker
// does not pass.
const stalledTeardownBound = stopTimeout / 2

// Stop and delete end the console worker of a VM whose write to console.log is
// stalled, and release the log handle. The destination is a synchronous write
// to an anonymous pipe that nothing reads; the console port is a real named
// pipe and the compute system is a fake.
func TestTeardownEndsStalledConsoleWrite(t *testing.T) {
	t.Parallel()
	stop := func(r *Runtime, v *vm) error { return r.stopVM(v) }
	remove := func(r *Runtime, v *vm) error { return r.Delete(t.Context(), v.id) }
	for _, tc := range []struct {
		name string
		// guestExited ends the compute system before the teardown.
		guestExited bool
		teardown    func(r *Runtime, v *vm) error
		removed     bool
	}{
		{name: "stop", teardown: stop},
		{name: "stop after the guest exited", guestExited: true, teardown: stop},
		{name: "delete", teardown: remove, removed: true},
		{name: "delete after the guest exited", guestExited: true, teardown: remove, removed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sandboxID := fmt.Sprintf("console-stall-%d", os.Getpid())
			r, dir := newDeleteTestRuntime(t, sandboxID)
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			r.openConsoleLogFn = func(v *vm) (*vmruntime.CappedLog, error) {
				return vmruntime.NewCappedLog(writer, vmruntime.ConsoleLogLimit, r.logger, v.id, vmruntime.ConsoleLogKindConsole)
			}
			listener, err := winio.ListenPipe(consolePipe(sandboxID), nil)
			if err != nil {
				t.Fatal(err)
			}
			v := &vm{id: sandboxID, dir: dir, stopping: make(chan struct{}), exited: make(chan struct{})}
			sys := fakeSystem(exitsOnTerminate)
			registerFakeCallback(t, sys)
			r.vms[sandboxID] = v
			v.attachSystem(sys)
			if !r.startConsole(v) {
				t.Fatal("startConsole did not launch a worker")
			}
			t.Cleanup(func() {
				// Closing the reader ends a write that the teardown did not.
				reader.Close()
				listener.Close()
				v.stopOnce.Do(func() { close(v.stopping) })
				select {
				case <-v.consoleDone:
				case <-time.After(consoleFixtureBound):
					t.Error("the console worker did not end")
				}
			})

			conn, err := acceptWithin(listener, 1, consoleFixtureBound)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			// More than the buffer of the log pipe and far below the log cap.
			if err := writeWithin(conn, 1, make([]byte, 16<<10), consoleFixtureBound); err != nil {
				t.Fatal(err)
			}
			// One byte at the reader shows that the chunk entered the log write.
			if _, err := io.ReadFull(reader, make([]byte, 1)); err != nil {
				t.Fatal(err)
			}
			if tc.guestExited {
				sys.markExited()
				waitForSignal(t, v.exited, "compute system exit")
			}

			start := time.Now()
			result := make(chan error, 1)
			go func() { result <- tc.teardown(r, v) }()
			select {
			case err := <-result:
				if err != nil {
					t.Fatalf("teardown = %v", err)
				}
			case <-time.After(2 * stopTimeout):
				t.Fatal("the teardown did not return")
			}
			elapsed := time.Since(start)
			t.Logf("teardown returned after %s", elapsed)
			if elapsed > stalledTeardownBound {
				t.Errorf("teardown took %s, want at most %s", elapsed, stalledTeardownBound)
			}
			select {
			case <-v.consoleDone:
			default:
				t.Fatal("the console worker is still active after the teardown")
			}
			// The reader reaches the end only when the log handle is closed.
			drained := make(chan error, 1)
			go func() {
				_, err := io.Copy(io.Discard, reader)
				drained <- err
			}()
			select {
			case err := <-drained:
				if err != nil {
					t.Fatalf("drain = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the log handle is still open after the teardown")
			}
			if _, err := os.Stat(dir); tc.removed != errors.Is(err, os.ErrNotExist) {
				t.Errorf("stat of the VM directory = %v, want removed = %t", err, tc.removed)
			}
		})
	}
}

// With a log destination that accepts writes, delete keeps the console output
// until it removes the VM directory with the log in it.
func TestDeleteRemovesResponsiveConsoleLog(t *testing.T) {
	t.Parallel()
	sandboxID := fmt.Sprintf("console-delete-%d", os.Getpid())
	r, dir := newDeleteTestRuntime(t, sandboxID)
	listener, err := winio.ListenPipe(consolePipe(sandboxID), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	v := &vm{id: sandboxID, dir: dir, stopping: make(chan struct{}), exited: make(chan struct{})}
	sys := fakeSystem(exitsOnTerminate)
	registerFakeCallback(t, sys)
	r.vms[sandboxID] = v
	v.attachSystem(sys)
	if !r.startConsole(v) {
		t.Fatal("startConsole did not launch a worker")
	}
	t.Cleanup(func() { v.stopOnce.Do(func() { close(v.stopping) }) })

	conn, err := acceptWithin(listener, 1, consoleFixtureBound)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := writeWithin(conn, 1, []byte("boot;"), consoleFixtureBound); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, consoleFile)
	deadline := time.Now().Add(consoleFixtureBound)
	for {
		got, err := os.ReadFile(logPath)
		if err == nil && string(got) == "boot;" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("console.log = %q, %v", got, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := r.Delete(t.Context(), sandboxID); err != nil {
		t.Fatalf("Delete = %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the VM directory remains after Delete: %v", err)
	}
}
