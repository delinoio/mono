// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"golang.org/x/sys/unix"
)

// TestWriteStagingUnderRestrictiveUmask writes three bytes while the process
// umask removes owner access from everything that the helper creates for
// staging. It runs once per umask in a subprocess, which isolates the
// process-wide umask from the other tests. The standard umask is the control.
func TestWriteStagingUnderRestrictiveUmask(t *testing.T) {
	t.Parallel()
	const (
		childEnv     = "OWNSAND_WRITE_UMASK_TEST_DIR"
		childUmask   = "OWNSAND_WRITE_UMASK_TEST_UMASK"
		childMarker  = "OWNSAND_WRITE_UMASK_TEST_CHILD"
		finishedMode = 0o640
	)
	if os.Getenv(childMarker) != "1" {
		for _, mask := range []int{0o022, 0o200, 0o400, 0o600} {
			t.Run(fmt.Sprintf("umask %04o", mask), func(t *testing.T) {
				t.Parallel()
				cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWriteStagingUnderRestrictiveUmask$", "-test.v")
				cmd.Env = append(os.Environ(), childEnv+"="+t.TempDir(), childUmask+"="+strconv.FormatInt(int64(mask), 8), childMarker+"=1")
				output, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("umask subprocess: %v\n%s", err, output)
				}
				t.Logf("%s", output)
			})
		}
		return
	}

	mask, err := strconv.ParseInt(os.Getenv(childUmask), 8, 32)
	if err != nil {
		t.Fatal(err)
	}
	requireMode := func(t *testing.T, path string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Fatalf("%s mode = %04o, want %04o", filepath.Base(path), got, want)
		}
	}

	// Create the server, its state and the target directory under the normal
	// umask, so only the write staging paths see the restrictive one.
	h := newHarness(t, nil)
	dir := filepath.Join(os.Getenv(childEnv), "target")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	defer unix.Umask(unix.Umask(int(mask)))

	target := filepath.Join(dir, "out.bin")
	id := newID(t)
	salt := make([]byte, 32)
	first := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: salt, Data: []byte("abc")}
	if _, errd := h.write(first); errd != nil {
		t.Fatalf("first chunk under umask %04o: %v", mask, errd)
	}

	// The staging paths stay private and usable by their owner.
	requireMode(t, h.srv.writes.reservationDir, 0o700)
	requireMode(t, tempPath(target, id), 0o600)
	entries, err := os.ReadDir(h.srv.writes.reservationDir)
	if err != nil {
		t.Fatal(err)
	}
	var reservations []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), reservationPrefix) {
			reservations = append(reservations, entry.Name())
		}
	}
	if len(reservations) != 1 {
		t.Fatalf("reservation directories = %v, want exactly one", reservations)
	}
	reservation := filepath.Join(h.srv.writes.reservationDir, reservations[0])
	requireMode(t, reservation, 0o700)
	requireMode(t, filepath.Join(reservation, writeSeedName), 0o600)

	fin := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: salt,
		Finish: &ownsandv1.WriteFileFinish{SizeBytes: 3, Mode: finishedMode},
	}
	if resp, errd := h.write(fin); errd != nil || !resp.GetFinished() {
		t.Fatalf("finish under umask %04o: %v %v", mask, resp, errd)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "abc" {
		t.Fatalf("target = %q, %v", got, err)
	}
	// The requested mode survives the umask, which applies only to creation.
	requireMode(t, target, finishedMode)

	// Staging is cleaned up: no staging name and no reservation directory.
	if _, err := os.Lstat(tempPath(target, id)); !os.IsNotExist(err) {
		t.Fatalf("staging file left: %v", err)
	}
	if _, err := os.Lstat(reservation); !os.IsNotExist(err) {
		t.Fatalf("reservation directory left: %v", err)
	}
	requireMode(t, h.srv.writes.reservationDir, 0o700)
}
