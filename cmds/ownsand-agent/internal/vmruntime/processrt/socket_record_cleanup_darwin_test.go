// SPDX-License-Identifier: FSL-1.1-ALv2

package processrt

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// unrecordedSandbox is a runtime whose Create fails to write the socket
// directory record: a directory occupies the path of the record file.
type unrecordedSandbox struct {
	rt   *Runtime
	spec vmruntime.Spec
	// tmp receives the socket directory, and socketDir is that directory once
	// Create ran.
	tmp       string
	socketDir string
}

// newUnrecordedSandbox prepares the fixture. afterAllocate runs after Create
// allocated the socket directory and before the record write. The runtime fails
// the test when Create starts a helper.
func newUnrecordedSandbox(t *testing.T, afterAllocate func(socketDir string)) *unrecordedSandbox {
	t.Helper()
	// Taken before TMPDIR changes, so that the sandbox directory is not below
	// the directory that holds the socket directory.
	sandboxDir := filepath.Join(t.TempDir(), "sandbox")
	fx := &unrecordedSandbox{tmp: privateShortTMPDIR(t)}
	fx.rt = newRuntime(t)
	fx.spec = vmruntime.Spec{SandboxID: "unrecorded", Dir: sandboxDir, GuestOS: hostGuestOS, BaseImage: hostBaseImage}
	fx.rt.launchHelper = func(context.Context, *exec.Cmd, *slog.Logger) (helperProcess, helperEnd, error) {
		t.Error("Create started a helper after the record failure")
		return helperProcess{}, helperEnd{}, errors.New("unexpected helper start")
	}
	fx.rt.recordSocketDir = func(dir, socketDir string) error {
		fx.socketDir = socketDir
		if afterAllocate != nil {
			afterAllocate(socketDir)
		}
		if err := os.Mkdir(filepath.Join(dir, socketDirFile), 0o700); err != nil {
			t.Error(err)
		}
		return recordSocketDir(dir, socketDir)
	}
	return fx
}

// create runs Create and checks that it reports the record failure.
func (fx *unrecordedSandbox) create(t *testing.T) error {
	t.Helper()
	created, err := fx.rt.Create(context.Background(), fx.spec)
	if created != nil || !errors.Is(err, syscall.EISDIR) {
		t.Fatalf("Create = %v, %v; want no sandbox and the record write error", created, err)
	}
	if !strings.HasPrefix(filepath.Base(fx.socketDir), socketDirPrefix) {
		t.Fatalf("socket directory = %q; want a %s directory", fx.socketDir, socketDirPrefix)
	}
	return err
}

func (fx *unrecordedSandbox) tracked() bool {
	_, err := fx.rt.lookup(fx.spec.SandboxID)
	return err == nil
}

// TestCreateRecordFailureRemovesSocketDirectory checks that a failed record
// write leaves no file and no tracked sandbox behind.
func TestCreateRecordFailureRemovesSocketDirectory(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: the fixture sets TMPDIR for the process.
	fx := newUnrecordedSandbox(t, nil)
	err := fx.create(t)
	if errors.Is(err, fs.ErrPermission) || strings.Contains(err.Error(), "remove sandbox") {
		t.Errorf("Create error = %v; want only the record error", err)
	}
	mustNotExist(t, fx.socketDir)
	mustNotExist(t, fx.spec.Dir)
	if fx.tracked() {
		t.Error("the sandbox stays tracked after a complete cleanup")
	}
}

// TestCreateRecordFailureKeepsCleanupState checks that a failed record write
// with a failed socket directory removal reports both failures and that Delete
// removes the original directory once removal is possible.
func TestCreateRecordFailureKeepsCleanupState(t *testing.T) { //nolint:paralleltest // Not parallel: see below.
	// Not parallel: the fixture sets TMPDIR for the process.
	if os.Geteuid() == 0 {
		t.Skip("root removes entries of a read-only directory")
	}
	var fx *unrecordedSandbox
	// A read-only parent makes the removal of the socket directory fail.
	setParentMode := func(mode os.FileMode) {
		if err := os.Chmod(filepath.Dir(fx.socketDir), mode); err != nil {
			t.Error(err)
		}
	}
	fx = newUnrecordedSandbox(t, func(string) { setParentMode(0o500) })
	// Registered after the runtime cleanup, so it runs first and lets that
	// cleanup and the removal of the TMPDIR succeed on a failed test.
	t.Cleanup(func() { _ = os.Chmod(fx.tmp, 0o700) })

	err := fx.create(t)
	if !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "with socket directory "+fx.socketDir) {
		t.Fatalf("Create error = %v; want the removal error and the socket directory %s", err, fx.socketDir)
	}
	mustExist(t, fx.socketDir)
	mustExist(t, fx.spec.Dir)
	if !fx.tracked() {
		t.Fatal("the sandbox is not tracked, so Delete cannot find its socket directory")
	}
	if running, err := fx.rt.Running(context.Background()); err != nil || len(running) != 0 {
		t.Errorf("Running = %v, %v; want no sandbox", running, err)
	}

	if err := fx.rt.Delete(context.Background(), fx.spec.SandboxID); !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("Delete while removal fails = %v; want the removal error", err)
	}
	mustExist(t, fx.socketDir)
	if !fx.tracked() {
		t.Fatal("a failed Delete stopped tracking the sandbox")
	}

	setParentMode(0o700)
	if err := fx.rt.Delete(context.Background(), fx.spec.SandboxID); err != nil {
		t.Fatalf("Delete after removal became possible: %v", err)
	}
	mustNotExist(t, fx.socketDir)
	mustNotExist(t, fx.spec.Dir)
	if fx.tracked() {
		t.Error("the sandbox stays tracked after Delete")
	}
}
