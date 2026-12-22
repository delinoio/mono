// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// TestDownloadStagingCreateMode checks the mode that the exclusive create of
// the staging file requests. A stat after the create cannot show it, because
// the umask and the later Chmod change the mode on disk.
func TestDownloadStagingCreateMode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		// existing is the mode of the destination, or zero for a missing one.
		existing os.FileMode
		want     os.FileMode
	}{
		{name: "owner only", existing: 0o600, want: 0o600},
		{name: "group read", existing: 0o640, want: 0o640},
		{name: "read only", existing: 0o444, want: 0o444},
		{name: "executable keeps no execute request", existing: 0o755, want: 0o644},
		{name: "wide open", existing: 0o666, want: 0o666},
		{name: "missing destination", want: 0o666},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			to := filepath.Join(t.TempDir(), "out")
			if tc.existing != 0 {
				if err := os.WriteFile(to, []byte("previous contents"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(to, tc.existing); err != nil {
					t.Fatal(err)
				}
			}
			var requested []os.FileMode
			dst, err := openDownloadTargetWith(t.Context(), to, func(name string, flag int, perm os.FileMode) (*os.File, error) {
				requested = append(requested, perm)
				return os.OpenFile(name, flag, perm)
			})
			if err != nil {
				t.Fatalf("openDownloadTargetWith: %v", err)
			}
			defer func() {
				_ = dst.f.Close()
				_ = os.Remove(dst.tmp)
			}()
			if !slices.Equal(requested, []os.FileMode{tc.want}) {
				t.Errorf("requested staging modes = %04o, want [%04o]", requested, tc.want)
			}
			if tc.existing != 0 {
				info, err := dst.f.Stat()
				if err != nil {
					t.Fatal(err)
				}
				if got := info.Mode().Perm(); got != tc.existing {
					t.Errorf("staging mode after open = %04o, want the destination mode %04o", got, tc.existing)
				}
			}
		})
	}
}

const (
	// fileReadUmaskLegacyEnv is the variable that an earlier version of this
	// fixture used as the child switch. The child ignores it. The regression
	// check in TestFileReadUmask sets it to prove that.
	fileReadUmaskLegacyEnv = "OWNSAND_TEST_FILE_READ_UMASK_CHILD"
	// fileReadUmaskChildMarker is a positional test-binary argument, placed
	// after "--", that only the launched child receives. The environment is not
	// a safe switch because a runner can export it to every test process.
	fileReadUmaskChildMarker = "ownsand-file-read-umask-child"
	fileReadUmaskChildRun    = "-test.run=^TestFileReadUmaskChild$"
)

// fileReadUmaskChildArgs is the exact argument vector, after the program
// name, that the launcher passes and the child guard requires.
func fileReadUmaskChildArgs() []string {
	return []string{fileReadUmaskChildRun, "-test.v", "--", fileReadUmaskChildMarker}
}

// isFileReadUmaskChild reports whether this test process was launched by
// TestFileReadUmask with the exact child vector.
func isFileReadUmaskChild() bool {
	return slices.Equal(os.Args[1:], fileReadUmaskChildArgs())
}

// runFileReadUmaskChild launches this test executable with args and the
// legacy variable set to "1", and returns its combined output.
func runFileReadUmaskChild(t *testing.T, args []string) string {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), os.Args[0], args...)
	cmd.Env = append(os.Environ(), fileReadUmaskLegacyEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("umask subprocess %q: %v\n%s", args, err, out)
	}
	return string(out)
}

// TestFileReadUmask runs TestFileReadUmaskChild in a subprocess. The umask is
// a process-wide setting, so the subprocess keeps it away from the other
// tests of this process.
func TestFileReadUmask(t *testing.T) {
	t.Parallel()

	if out := runFileReadUmaskChild(t, fileReadUmaskChildArgs()); !strings.Contains(out, "--- PASS: TestFileReadUmaskChild") {
		t.Fatalf("the umask subprocess did not run its test:\n%s", out)
	}

	// The legacy variable alone, and a broader selector with the marker, must
	// not enable the child. Each must skip before it changes the umask.
	notChild := map[string][]string{
		"no marker":              {fileReadUmaskChildRun, "-test.v"},
		"broader selector":       {"-test.run=^TestFileReadUmaskChild", "-test.v", "--", fileReadUmaskChildMarker},
		"marker without --":      {fileReadUmaskChildRun, "-test.v", fileReadUmaskChildMarker},
		"marker not alone after": {fileReadUmaskChildRun, "-test.v", "--", fileReadUmaskChildMarker, "extra"},
	}
	for name, args := range notChild {
		if out := runFileReadUmaskChild(t, args); !strings.Contains(out, "--- SKIP: TestFileReadUmaskChild") {
			t.Errorf("%s: the child did not skip:\n%s", name, out)
		}
	}
}

// TestFileReadUmaskChild runs only in the subprocess of TestFileReadUmask,
// with the umask 027, which masks group write and all access for others.
func TestFileReadUmaskChild(t *testing.T) { //nolint:paralleltest // Not parallel: the umask is process-wide, and this test runs alone in its own subprocess.
	if !isFileReadUmaskChild() {
		t.Skip("runs as a subprocess of TestFileReadUmask")
	}
	// Restore the previous mask on every return, including a fatal assertion.
	previous := syscall.Umask(0o027)
	defer syscall.Umask(previous)

	r := newRunner(t)
	r.f.files["/tmp/x"] = []byte("downloaded contents")
	dir := t.TempDir()

	// The umask masks no bit of 0640, so group read survives the creation
	// and the destination keeps its exact mode.
	existing := filepath.Join(dir, "existing")
	if err := os.WriteFile(existing, []byte("previous contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(existing, 0o640); err != nil {
		t.Fatal(err)
	}
	if res := r.run("file", "read", "--to", existing, r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read over the existing file: %+v", res)
	}
	info, err := os.Stat(existing)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o640 {
		t.Errorf("existing destination mode = %04o, want 0640", got)
	}
	if b, err := os.ReadFile(existing); err != nil || string(b) != "downloaded contents" {
		t.Errorf("existing destination contents = %q, %v", b, err)
	}

	// A destination mode that the umask would mask: the creation request
	// loses group write, and Chmod restores it.
	wide := filepath.Join(dir, "wide")
	if err := os.WriteFile(wide, []byte("previous contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(wide, 0o664); err != nil {
		t.Fatal(err)
	}
	if res := r.run("file", "read", "--to", wide, r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read over the wide file: %+v", res)
	}
	if info, err := os.Stat(wide); err != nil {
		t.Errorf("stat wide destination %s: %v", wide, err)
	} else if info.Mode().Perm() != 0o664 {
		t.Errorf("wide destination: mode %v; want 0664", info.Mode().Perm())
	}

	// A missing destination gets the mode of a normal new file. The os.Create
	// reference runs under the same umask in the same directory, so it also
	// reflects an inherited default ACL. A literal mode would not.
	reference := filepath.Join(dir, "reference")
	f, err := os.Create(reference)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	refInfo, err := os.Stat(reference)
	if err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	if res := r.run("file", "read", "--to", missing, r.f.sb, "/tmp/x"); res.code != 0 {
		t.Fatalf("read to the missing path: %+v", res)
	}
	info, err = os.Stat(missing)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != refInfo.Mode().Perm() {
		t.Errorf("new destination mode = %04o, want the os.Create mode %04o", info.Mode().Perm(), refInfo.Mode().Perm())
	}

	if entries := mustReadDir(t, dir); !slices.Equal(entries, []string{"existing", "missing", "reference", "wide"}) {
		t.Errorf("unexpected directory entries: %v", entries)
	}
}
