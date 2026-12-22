// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

// stubCleanupHost replaces the host network clean-up of reset and counts its
// calls, so that no test touches the network of the machine that runs it.
func stubCleanupHost(t *testing.T, err error) *int {
	t.Helper()
	return stubCleanupHostObserving(t, err, nil)
}

// stubCleanupHostObserving is stubCleanupHost that also runs observe, when it
// is not nil, at the host clean-up boundary on every call. run is synchronous,
// so observe runs on the test goroutine and can report with t.Errorf.
func stubCleanupHostObserving(t *testing.T, err error, observe func()) *int {
	t.Helper()
	calls := new(int)
	prev := cleanupHost
	cleanupHost = func(*slog.Logger) error {
		*calls++
		if observe != nil {
			observe()
		}
		return err
	}
	t.Cleanup(func() { cleanupHost = prev })
	return calls
}

// clearAgentEnv removes every agent variable from the environment of the
// test, so that a value inherited from the parent environment (for example an
// invalid OWNSAND_AGENT_LOG_LEVEL) cannot make run fail in config.FromEnv
// before it reaches the reset handler. t.Setenv registers the restore of the
// original value; the following Unsetenv makes the variable truly unset.
func clearAgentEnv(t *testing.T) {
	t.Helper()
	for _, name := range config.EnvNames {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func enrolledStateDir(t *testing.T) string {
	t.Helper()
	clearAgentEnv(t)
	dir := t.TempDir()
	t.Setenv("OWNSAND_AGENT_STATE_DIR", dir)
	t.Setenv("NO_COLOR", "1")
	if err := os.WriteFile(dir+"/marker", []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A failed host clean-up makes reset exit with an error that names the
// failure, and the local data is still deleted.
func TestResetHostFailureExitsNonzeroAndDeletesState(t *testing.T) {
	// reset verifies the owner of an existing state directory, which on
	// Windows rejects a directory that a standard user owns.
	requireTrustedStatusFixture(t)
	dir := enrolledStateDir(t)
	t.Setenv("OWNSAND_AGENT_RUNTIME", "firecracker")
	calls := stubCleanupHost(t, errors.New("delete tap device osb-00000000001: operation not permitted"))
	var out, errb bytes.Buffer
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitError {
		t.Fatalf("reset: %d, want %d", code, exitError)
	}
	if *calls != 1 || !strings.Contains(errb.String(), "osb-00000000001") {
		t.Fatalf("calls %d, stderr %q", *calls, errb.String())
	}
	if _, err := os.Stat(dir + "/marker"); !os.IsNotExist(err) {
		t.Fatalf("local data survived the reset: %v", err)
	}
}

// When the host clean-up succeeds (or every resource was already absent),
// reset exits 0; a retry after a failed reset succeeds.
func TestResetHostSuccessAndRetry(t *testing.T) {
	// reset verifies the owner of an existing state directory, which on
	// Windows rejects a directory that a standard user owns.
	requireTrustedStatusFixture(t)
	enrolledStateDir(t)
	t.Setenv("OWNSAND_AGENT_RUNTIME", "firecracker")
	var out, errb bytes.Buffer
	stubCleanupHost(t, errors.New("nft: operation not permitted"))
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitError {
		t.Fatalf("failing reset: %d", code)
	}
	calls := stubCleanupHost(t, nil)
	errb.Reset()
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitOK || *calls != 1 {
		t.Fatalf("retry: %d, calls %d, stderr %q", code, *calls, errb.String())
	}
}

// Reset without --yes touches neither the local data nor the host.
func TestResetWithoutYesLeavesEverything(t *testing.T) {
	dir := enrolledStateDir(t)
	t.Setenv("OWNSAND_AGENT_RUNTIME", "firecracker")
	calls := stubCleanupHost(t, errors.New("must not run"))
	var out, errb bytes.Buffer
	if code := run([]string{"reset"}, nil, &out, &errb); code != exitUsage {
		t.Fatalf("reset: %d, stderr %q", code, errb.String())
	}
	// exitUsage also comes from a configuration error, so the diagnostic
	// proves that run reached the reset handler.
	if !strings.Contains(errb.String(), "pass --yes") {
		t.Fatalf("stderr %q misses the --yes diagnostic", errb.String())
	}
	if *calls != 0 {
		t.Fatalf("host clean-up ran %d times", *calls)
	}
	if _, err := os.Stat(dir + "/marker"); err != nil {
		t.Fatalf("local data changed: %v", err)
	}
}

func TestResetOperands(t *testing.T) {
	tests := []struct {
		name           string
		beforeStateDir []string
		afterStateDir  []string
		wantCode       int
	}{
		{name: "operand before state directory flag", beforeStateDir: []string{"unexpected"}, wantCode: exitUsage},
		{name: "operand after terminator", afterStateDir: []string{"--", "unexpected"}, wantCode: exitUsage},
		{name: "terminator without operands", afterStateDir: []string{"--"}, wantCode: exitOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Only the case that resets the explicit directory reaches the
			// ownership check; the usage errors need no privilege.
			if tt.wantCode == exitOK {
				requireTrustedStatusFixture(t)
			}
			envDir := enrolledStateDir(t)
			explicitDir := t.TempDir()
			explicitMarker := filepath.Join(explicitDir, "marker")
			if err := os.WriteFile(explicitMarker, []byte("explicit"), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv(config.EnvRuntime, "firecracker")
			calls := stubCleanupHost(t, nil)
			args := append([]string{"reset", "--yes"}, tt.beforeStateDir...)
			args = append(args, "--state-dir", explicitDir)
			args = append(args, tt.afterStateDir...)

			var out, errb bytes.Buffer
			if code := run(args, nil, &out, &errb); code != tt.wantCode {
				t.Errorf("reset: exit %d, want %d, stderr %q", code, tt.wantCode, errb.String())
			}
			if data, err := os.ReadFile(filepath.Join(envDir, "marker")); err != nil || string(data) != "x" {
				t.Errorf("environment state marker: got %q, error %v", data, err)
			}
			if tt.wantCode == exitOK {
				if *calls != 1 {
					t.Errorf("host clean-up calls: got %d, want 1", *calls)
				}
				assertEntriesGone(t, explicitDir, "marker")
				return
			}
			if *calls != 0 {
				t.Errorf("host clean-up ran %d times", *calls)
			}
			if !strings.Contains(errb.String(), `unexpected argument "unexpected"`) {
				t.Errorf("stderr %q misses the unexpected argument diagnostic", errb.String())
			}
			if data, err := os.ReadFile(explicitMarker); err != nil || string(data) != "explicit" {
				t.Errorf("explicit state marker: got %q, error %v", data, err)
			}
		})
	}
}

// An invalid agent variable inherited from the parent environment must not
// keep the reset tests from reaching the reset handler.
func TestResetIgnoresInheritedAgentEnv(t *testing.T) {
	t.Setenv("OWNSAND_AGENT_LOG_LEVEL", "invalid-reset-test-level")
	t.Setenv("OWNSAND_AGENT_RELEASE_PUBLIC_KEYS", "bad")
	dir := enrolledStateDir(t)
	t.Setenv("OWNSAND_AGENT_RUNTIME", "firecracker")
	calls := stubCleanupHost(t, errors.New("must not run"))
	var out, errb bytes.Buffer
	if code := run([]string{"reset"}, nil, &out, &errb); code != exitUsage {
		t.Fatalf("reset: %d, stderr %q", code, errb.String())
	}
	if !strings.Contains(errb.String(), "pass --yes") {
		t.Fatalf("stderr %q misses the --yes diagnostic", errb.String())
	}
	if *calls != 0 {
		t.Fatalf("host clean-up ran %d times", *calls)
	}
	if _, err := os.Stat(dir + "/marker"); err != nil {
		t.Fatalf("local data changed: %v", err)
	}
}

// The process test runtime creates no host network resources, so reset does
// not clean up the host.
func TestResetProcessRuntimeSkipsHostCleanup(t *testing.T) {
	// reset verifies the owner of an existing state directory, which on
	// Windows rejects a directory that a standard user owns.
	requireTrustedStatusFixture(t)
	enrolledStateDir(t)
	t.Setenv("OWNSAND_AGENT_RUNTIME", "process")
	calls := stubCleanupHost(t, errors.New("must not run"))
	var out, errb bytes.Buffer
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitOK || *calls != 0 {
		t.Fatalf("reset: %d, calls %d", code, *calls)
	}
}

// A reset whose enrollment lock wait expired has verified no launch record and
// confirmed no VM stop, so it must not run the host clean-up that a running VM
// still needs. It keeps the local data, prints the retry diagnostic and exits
// with an error.
func TestResetEnrollmentBusySkipsHostCleanup(t *testing.T) {
	dir := enrolledStateDir(t)
	t.Setenv(config.EnvRuntime, "firecracker")
	calls := stubCleanupHost(t, nil)
	prev := resetState
	resetState = func(config.Config) error {
		return fmt.Errorf("reset local data: %w", fmt.Errorf("%w: %w", store.ErrEnrollmentBusy, context.DeadlineExceeded))
	}
	t.Cleanup(func() { resetState = prev })

	var out, errb bytes.Buffer
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitError {
		t.Fatalf("reset exit %d, stderr %q", code, errb.String())
	}
	if *calls != 0 || out.Len() != 0 || !strings.Contains(errb.String(), "enrollment lock is busy") ||
		!strings.Contains(errb.String(), "run reset again after enrollment, image builds or other cleanup ends") {
		t.Fatalf("host cleanup calls %d, stdout %q, stderr %q", *calls, out.String(), errb.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "marker")); err != nil {
		t.Fatalf("local state after the busy reset: %v", err)
	}
}

// A lock that cannot be opened keeps reset from checking any launch record, so
// it must not run the VM check, the local wipe or the host clean-up.
func TestResetInvalidEnrollmentLockSkipsHostCleanup(t *testing.T) {
	// reset verifies the owner of an existing state directory, which on
	// Windows rejects a directory that a standard user owns.
	requireTrustedStatusFixture(t)
	dir := enrolledStateDir(t)
	t.Setenv(config.EnvRuntime, "firecracker")
	if err := os.Mkdir(filepath.Join(dir, store.EnrollmentLockFile), 0o700); err != nil {
		t.Fatal(err)
	}
	calls := stubCleanupHost(t, nil)
	stops := 0
	prev := stopForReset
	stopForReset = func(string, *slog.Logger) error {
		stops++
		return nil
	}
	t.Cleanup(func() { stopForReset = prev })

	var out, errb bytes.Buffer
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitError {
		t.Fatalf("reset exit %d, stderr %q", code, errb.String())
	}
	if *calls != 0 || stops != 0 || out.Len() != 0 || !strings.Contains(errb.String(), "open enrollment lock") ||
		!strings.Contains(errb.String(), "host network resources kept") {
		t.Fatalf("host cleanup calls %d, VM checks %d, stdout %q, stderr %q", *calls, stops, out.String(), errb.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "marker")); err != nil {
		t.Fatalf("local state after the lock failure: %v", err)
	}
}

// A state root that reset rejects, here a symbolic link, leaves the launch
// records behind it unchecked, so the host clean-up must not run.
func TestResetRejectedStateRootSkipsHostCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a symbolic link needs a privilege on Windows")
	}
	target := enrolledStateDir(t)
	link := filepath.Join(t.TempDir(), "state")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvStateDir, link)
	t.Setenv(config.EnvRuntime, "firecracker")
	calls := stubCleanupHost(t, nil)

	var out, errb bytes.Buffer
	if code := run([]string{"reset", "--yes"}, nil, &out, &errb); code != exitError {
		t.Fatalf("reset exit %d, stderr %q", code, errb.String())
	}
	if *calls != 0 || out.Len() != 0 || !strings.Contains(errb.String(), "is a symbolic link") {
		t.Fatalf("host cleanup calls %d, stdout %q, stderr %q", *calls, out.String(), errb.String())
	}
	if _, err := os.Stat(filepath.Join(target, "marker")); err != nil {
		t.Fatalf("local state after the rejected root: %v", err)
	}
}
