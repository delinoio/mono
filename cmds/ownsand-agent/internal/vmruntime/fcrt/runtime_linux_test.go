// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// writeExecutable writes a script that a test then executes.
//
// Executing a file that any process still holds open for writing fails with
// ETXTBSY ("text file busy"). The write descriptor is close-on-exec, but a
// fork that races with this write copies the table, including the descriptor,
// into a child that keeps it until its own exec completes. Parallel tests fork
// constantly, so the race made exec of a freshly written script fail
// intermittently. Go's os/exec holds syscall.ForkLock for writing across each
// fork, so holding it for reading across open, write and close keeps every
// in-process fork entirely before the open or after the close, and no child
// inherits the descriptor. This is not a retry and needs no removal: it is the
// supported way to keep a descriptor out of concurrent children.
func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
}

// versionProbeCheck runs Capabilities against a stand-in binary script and
// returns the firecracker-binary check with the elapsed time.
func versionProbeCheck(t *testing.T, ctx context.Context, script string) (*ownsandv1.HypervisorCheck, time.Duration) {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "firecracker")
	writeExecutable(t, binary, "#!/bin/sh\n"+script)
	r, err := New(Options{Binary: binary, Kernel: "/nonexistent", Rootfs: "/nonexistent", Logger: quiet()})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	caps := r.Capabilities(ctx)
	elapsed := time.Since(start)
	i := slices.IndexFunc(caps.Checks, func(c *ownsandv1.HypervisorCheck) bool {
		return c.GetCheckId() == "firecracker-binary"
	})
	if i < 0 {
		t.Fatal("missing firecracker-binary check")
	}
	return caps.Checks[i], elapsed
}

// holdPipeScript starts a background helper that keeps stdout open for longer
// than any probe bound and records its pid so the test can stop it.
func holdPipeScript(t *testing.T) (script, pidFile string) {
	t.Helper()
	pidFile = filepath.Join(t.TempDir(), "helper.pid")
	t.Cleanup(func() {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
			_ = unix.Kill(pid, unix.SIGKILL)
		}
	})
	return "sleep 30 &\necho $! > '" + pidFile + "'\n", pidFile
}

func TestCapabilitiesVersionProbeNormal(t *testing.T) {
	t.Parallel()
	check, _ := versionProbeCheck(t, t.Context(), "echo 'Firecracker "+PinnedVersion+"'\n")
	if !check.GetPassed() || check.GetDetail() != "Firecracker "+PinnedVersion {
		t.Fatalf("version probe = %v", check)
	}
}

func TestCapabilitiesVersionProbePipeHeldAfterExit(t *testing.T) {
	t.Parallel()
	script, _ := holdPipeScript(t)
	check, elapsed := versionProbeCheck(t, t.Context(), script+"echo 'Firecracker "+PinnedVersion+"'\nexit 0\n")
	if check.GetPassed() {
		t.Fatalf("version probe passed with an output pipe held open: %v", check)
	}
	// The helper holds the pipe for 30 s; the probe must stop after the
	// one-second wait delay, well before its own five-second deadline.
	if elapsed >= 4*time.Second {
		t.Fatalf("version probe took %v with a held output pipe", elapsed)
	}
}

func TestCapabilitiesVersionProbeContextCancel(t *testing.T) {
	t.Parallel()
	script, _ := holdPipeScript(t)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	// The shell waits for a foreground child, so cancellation kills the shell
	// while its child still holds the output pipe.
	check, elapsed := versionProbeCheck(t, ctx, script+"sleep 30\necho never\n")
	if check.GetPassed() {
		t.Fatalf("version probe passed after cancellation: %v", check)
	}
	if elapsed >= 4*time.Second {
		t.Fatalf("version probe took %v after cancellation", elapsed)
	}
}
