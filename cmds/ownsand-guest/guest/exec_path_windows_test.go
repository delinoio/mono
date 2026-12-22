// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// touch creates empty files in dir. lookPathIn only checks that a file
// exists, so the files need no executable content.
func touch(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// unsetenv removes name from the process environment for the rest of the
// test. t.Setenv records the previous state and restores it at cleanup; the
// Unsetenv that follows leaves the variable undefined, which differs from an
// empty value for NoDefaultCurrentDirectoryInExePath.
func unsetenv(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	if err := os.Unsetenv(name); err != nil {
		t.Fatal(err)
	}
}

// Not parallel: subtests use t.Chdir, which changes the process working directory.
func TestLookPathInWindows(t *testing.T) { //nolint:paralleltest // Changes the process working directory.
	dir := t.TempDir()
	touch(t, dir, "mytool.cmd", "mytool.exe", "plain.txt", "dotted.name.exe")
	if err := os.Mkdir(filepath.Join(dir, "adir.exe"), 0o700); err != nil {
		t.Fatal(err)
	}
	empty := t.TempDir()

	cases := []struct {
		name string
		prog string
		env  []string
		want string // file name in dir; empty means not found
	}{
		{"default PATHEXT order picks exe before cmd", "mytool", []string{"PATH=" + dir}, "mytool.exe"},
		{"PATHEXT order decides", "mytool", []string{"PATH=" + dir, "PATHEXT=.CMD;.EXE"}, "mytool.cmd"},
		{"PATHEXT without a dot", "mytool", []string{"PATH=" + dir, "PATHEXT=CMD"}, "mytool.cmd"},
		{"empty PATHEXT uses the default", "mytool", []string{"PATH=" + dir, "PATHEXT="}, "mytool.exe"},
		{"key spelling is folded", "mytool", []string{"Path=" + dir, "PathExt=.cmd"}, "mytool.cmd"},
		{"a name with an extension matches itself", "plain.txt", []string{"PATH=" + dir}, "plain.txt"},
		{"a dotted name still tries PATHEXT", "dotted.name", []string{"PATH=" + dir}, "dotted.name.exe"},
		{"a directory is no match", "adir", []string{"PATH=" + dir}, ""},
		{"extension outside PATHEXT", "mytool", []string{"PATH=" + dir, "PATHEXT=.BAT"}, ""},
		{"program not in PATH", "mytool", []string{"PATH=" + empty}, ""},
		{"no PATH", "mytool", []string{"PATHEXT=.EXE"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := lookPathIn(tc.prog, tc.env)
			if tc.want == "" {
				if !errors.Is(err, exec.ErrNotFound) {
					t.Fatalf("got %q, %v", got, err)
				}
				return
			}
			if err != nil || got != filepath.Join(dir, tc.want) {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}

	t.Run("implicit current directory match", func(t *testing.T) {
		t.Chdir(dir)
		other := t.TempDir()
		touch(t, other, "mytool.exe")
		alias := t.TempDir()
		if err := os.Link(filepath.Join(dir, "mytool.exe"), filepath.Join(alias, "mytool.exe")); err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			name string
			path string
			want string // absolute path, or empty when the implicit match must return ErrDot
		}{
			{"same directory", dir, filepath.Join(dir, "mytool.exe")},
			{"same file through a hard link", alias, filepath.Join(alias, "mytool.exe")},
			{"empty PATH component", ";" + dir, filepath.Join(dir, "mytool.exe")},
			{"same relative match before absolute match", ".;" + dir, filepath.Join(dir, "mytool.exe")},
			{"no explicit match", empty, ""},
			{"only a relative match", ".", ""},
			{"different file before same file", other + ";" + dir, ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := lookPathIn("mytool", []string{"PATH=" + tc.path, "PATHEXT=.EXE"})
				if tc.want == "" {
					if got != "mytool.exe" || !errors.Is(err, exec.ErrDot) {
						t.Fatalf("got %q, %v; want the implicit match with ErrDot", got, err)
					}
				} else if got != tc.want || err != nil {
					t.Fatalf("got %q, %v; want %q", got, err, tc.want)
				}
			})
		}
	})

	t.Run("implicit lookup disabled by the effective environment", func(t *testing.T) {
		t.Chdir(dir)
		other := t.TempDir()
		touch(t, other, "mytool.exe", "mytool.cmd")

		cases := []struct {
			name    string
			path    string
			setting string
			want    string
			wantErr error
		}{
			{"setting absent", other, "", "mytool.cmd", exec.ErrDot},
			{"setting present", other, "NoDefaultCurrentDirectoryInExePath=1", filepath.Join(other, "mytool.cmd"), nil},
			{"setting empty with folded key", other, "nodefaultcurrentdirectoryinexepath=", filepath.Join(other, "mytool.cmd"), nil},
			{"setting present with explicit dot", ".;" + other, "NoDefaultCurrentDirectoryInExePath=1", "mytool.cmd", exec.ErrDot},
			{"setting present without a PATH match", empty, "NoDefaultCurrentDirectoryInExePath=1", "", exec.ErrNotFound},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				env := []string{"Path=" + tc.path, "PATHEXT=.CMD;.EXE"}
				if tc.setting != "" {
					env = append(env, tc.setting)
				}
				got, err := lookPathIn("mytool", env)
				if got != tc.want || !errors.Is(err, tc.wantErr) {
					t.Fatalf("got %q, %v; want %q, %v", got, err, tc.want, tc.wantErr)
				}
			})
		}
	})

	t.Run("relative request match without an implicit match", func(t *testing.T) {
		t.Chdir(empty)
		const sub = "bin"
		if err := os.Mkdir(sub, 0o700); err != nil {
			t.Fatal(err)
		}
		touch(t, sub, "mytool.exe")
		if got, err := lookPathIn("mytool", []string{"PATH=" + sub}); got != filepath.Join(sub, "mytool.exe") || !errors.Is(err, exec.ErrDot) {
			t.Fatalf("got %q, %v; want the relative match with ErrDot", got, err)
		}
	})
}

func TestRequestOverridesLookupFoldsKeyCase(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"PATH", "Path", "path", "PATHEXT", "PathExt", "pathext"} {
		if !requestOverridesLookup(map[string]string{key: ""}) {
			t.Errorf("key %q not recognized", key)
		}
	}
	if requestOverridesLookup(map[string]string{"MYPATH": "x"}) || requestOverridesLookup(nil) {
		t.Error("a request without PATH or PATHEXT was recognized")
	}
}

// TestWindowsExecutableName runs in a child process and reports the file
// that Windows loaded for it.
func TestWindowsExecutableName(t *testing.T) {
	t.Parallel()
	if !isHelperChild() || os.Getenv(helperModeEnv) != "executable-name" {
		return
	}
	name, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	fmt.Println(filepath.Base(name))
	os.Exit(0)
}

// Not parallel: this test changes the helper process environment and directory.
func TestExecBareNameUsesRequestPathExtWindows(t *testing.T) { //nolint:paralleltest // Changes process environment and directory.
	dir := t.TempDir()
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	const prog = "ownsand-pathext-fixture"
	for _, ext := range []string{".exe", ".com"} {
		if err := os.WriteFile(filepath.Join(dir, prog+ext), self, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("PATHEXT", ".EXE")
	t.Chdir(t.TempDir())
	h := newHarness(t, nil)

	tests := []struct {
		name    string
		command string
		exts    string
		want    string
	}{
		{"com only", prog, ".COM", prog + ".com"},
		{"com first", prog, ".COM;.EXE", prog + ".com"},
		{"exe first", prog, ".EXE;.COM", prog + ".exe"},
		{"neither extension", prog, ".BAT", ""},
		{"explicit path", filepath.Join(dir, prog+".exe"), ".BAT", prog + ".exe"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := helperExecReq(t, "executable-name", "", 30*time.Second)
			req.Command = helperCommandFor(tc.command, "TestWindowsExecutableName")
			req.Env["pAtHeXt"] = tc.exts
			evs := h.runExec(req)
			last := evs[len(evs)-1]
			if tc.want == "" {
				if got := last.GetFailed().GetReason(); got != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND {
					t.Fatalf("events %v", evs)
				}
				return
			}
			if err := requireExplicitSuccess(last); err != nil {
				t.Fatalf("events %v: %v", evs, err)
			}
			stdout, _ := outputs(evs)
			if got := strings.TrimSpace(stdout); !strings.EqualFold(got, tc.want) {
				t.Fatalf("executed %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("relative match cannot start", func(t *testing.T) {
		t.Chdir(dir)
		t.Setenv("PATH", t.TempDir())
		// The caller may define the setting, which would hide the relative
		// match that this case needs.
		unsetenv(t, "NoDefaultCurrentDirectoryInExePath")
		req := helperExecReq(t, "executable-name", "", 30*time.Second)
		req.Command = helperCommandFor(prog, "TestWindowsExecutableName")
		req.Env["pAtHeXt"] = ".COM"
		evs := h.runExec(req)
		if got := evs[len(evs)-1].GetFailed().GetReason(); got != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_OTHER {
			t.Fatalf("events %v", evs)
		}
	})
}

// TestNewCommandKeepsExtensionlessSelectionWindows checks the start boundary
// without starting a process: the Cmd that newCommand returns must name the
// file that the request lookup selected, so that the second extension lookup
// of os/exec (which uses the PATHEXT of the helper) neither rejects nor
// rewrites it.
//
// Not parallel: this test changes the helper process directory.
func TestNewCommandKeepsExtensionlessSelectionWindows(t *testing.T) { //nolint:paralleltest // Changes process directory.
	dir := t.TempDir()
	const prog = "ownsand-extensionless-fixture"
	selected := filepath.Join(dir, prog)
	touch(t, dir, prog, prog+".exe")
	// No current-directory match may hide the PATH match.
	t.Chdir(t.TempDir())
	unsetenv(t, "NoDefaultCurrentDirectoryInExePath")
	// The helper keeps its normal PATHEXT; only the request lists no extension.
	t.Setenv("PATHEXT", defaultPathExt)

	reqEnv := map[string]string{"pAtH": dir, "pAtHeXt": ";"}
	cmd := newCommand([]string{prog}, reqEnv, commandEnv(reqEnv))
	if cmd.Err != nil {
		t.Fatalf("lookup error: %v", cmd.Err)
	}
	if cmd.Path != selected+"." {
		t.Fatalf("Path = %q, want the explicit empty extension form %q", cmd.Path, selected+".")
	}
	want, err := os.Stat(selected)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.Stat(cmd.Path)
	if err != nil || !os.SameFile(want, got) {
		t.Fatalf("Path %q does not name the selected file %q: %v", cmd.Path, selected, err)
	}
	if cmd.Args[0] != prog {
		t.Fatalf("argv[0] = %q, want %q", cmd.Args[0], prog)
	}

	// A selection with an extension stays as the lookup returned it.
	reqEnv = map[string]string{"pAtH": dir, "pAtHeXt": ".EXE"}
	cmd = newCommand([]string{prog}, reqEnv, commandEnv(reqEnv))
	if cmd.Err != nil || cmd.Path != selected+".exe" {
		t.Fatalf("Path = %q, %v; want %q", cmd.Path, cmd.Err, selected+".exe")
	}
}

// Not parallel: this test changes the helper process environment and directory.
func TestExecExtensionlessSelectionWindows(t *testing.T) { //nolint:paralleltest // Changes process environment and directory.
	dir := t.TempDir()
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	const prog = "ownsand-extensionless-fixture"
	// The extensionless file is the one the request selects. The sibling with
	// a helper-PATHEXT extension is what a second lookup would pick instead.
	if err := os.WriteFile(filepath.Join(dir, prog), self, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, prog+".exe"), self, 0o700); err != nil {
		t.Fatal(err)
	}
	helperPath := os.Getenv("PATH")
	t.Setenv("PATHEXT", defaultPathExt)
	t.Chdir(t.TempDir())
	unsetenv(t, "NoDefaultCurrentDirectoryInExePath")
	h := newHarness(t, nil)

	tests := []struct {
		name string
		exts string
		want string
	}{
		{"request PATHEXT without entries", ";", prog},
		{"request PATHEXT lists extensions", ".EXE", prog + ".exe"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := helperExecReq(t, "executable-name", "", 30*time.Second)
			req.Command = helperCommandFor(prog, "TestWindowsExecutableName")
			// The system directories stay in the request PATH so that the copy
			// finds its libraries as the original does.
			req.Env["pAtH"] = dir + string(os.PathListSeparator) + helperPath
			req.Env["pAtHeXt"] = tc.exts
			evs := h.runExec(req)
			if err := requireExplicitSuccess(evs[len(evs)-1]); err != nil {
				t.Fatalf("events %v: %v", evs, err)
			}
			stdout, _ := outputs(evs)
			// Windows may report the image name with or without the final dot.
			if got := strings.TrimSuffix(strings.TrimSpace(stdout), "."); !strings.EqualFold(got, tc.want) {
				t.Fatalf("executed %q, want %q", got, tc.want)
			}
		})
	}
}

// TestExecBareNameUsesRequestPathWindows copies the test binary to
// a unique program name in a directory that the helper PATH does not hold and runs it
// by its bare name with a request "Path" (a spelling that differs from the
// "Path" or "PATH" of the helper environment).
//
// Not parallel: t.Setenv and os.Unsetenv change the process environment, and t.Chdir
// changes the process working directory.
func TestExecBareNameUsesRequestPathWindows(t *testing.T) { //nolint:paralleltest // Changes process environment and directory.
	dir := t.TempDir()
	self, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer self.Close()
	// A generated name cannot match a program that the caller PATH or the
	// current directory already holds.
	prog := "ownsand-lookup-" + strings.ToLower(newID(t))
	out, err := os.OpenFile(filepath.Join(dir, prog+".exe"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if err := copyAndClose(out, self); err != nil {
		t.Fatal(err)
	}
	helperPath := os.Getenv("PATH")
	// The caller may define the setting; the negative control below needs
	// the default current-directory lookup to stay predictable.
	unsetenv(t, "NoDefaultCurrentDirectoryInExePath")
	// The copy is "<prog>.exe" and the request carries no PATHEXT, so the
	// helper PATHEXT decides which extensions the lookup tries. A runner whose
	// PATHEXT lacks ".EXE" would fail both positive cases before they reach
	// the PATH behavior under test.
	t.Setenv("PATHEXT", defaultPathExt)
	h := newHarness(t, nil)

	req := helperExecReq(t, "exit", "", 30*time.Second)
	req.Command = helperCommandFor(prog, "TestHelperProcess")
	// The system directories stay in the request PATH so that the copy
	// finds its libraries as the original does.
	req.Env["pAtH"] = dir + string(os.PathListSeparator) + helperPath
	evs := h.runExec(req)
	if err := requireExplicitSuccess(evs[len(evs)-1]); err != nil {
		t.Fatalf("events %v: %v", evs, err)
	}
	if os.Getenv("PATH") != helperPath {
		t.Fatalf("helper PATH changed to %q", os.Getenv("PATH"))
	}

	// Without a PATH in the request the helper PATH decides.
	// Run from an empty directory so that no current-directory match exists.
	t.Chdir(t.TempDir())
	req = helperExecReq(t, "exit", "", 30*time.Second)
	req.Command = helperCommandFor(prog, "TestHelperProcess")
	evs = h.runExec(req)
	if got := evs[len(evs)-1].GetFailed().GetReason(); got != ownsandv1.ExecFailureReason_EXEC_FAILURE_REASON_PROGRAM_NOT_FOUND {
		t.Fatalf("events %v", evs)
	}

	t.Run("absolute request PATH names the helper current directory", func(t *testing.T) {
		t.Chdir(dir)
		req := helperExecReq(t, "exit", "", 30*time.Second)
		req.Command = helperCommandFor(prog, "TestHelperProcess")
		req.Env["Path"] = ";" + dir + ";" + helperPath
		evs := h.runExec(req)
		if err := requireExplicitSuccess(evs[len(evs)-1]); err != nil {
			t.Fatalf("events %v: %v", evs, err)
		}
	})
}

// copyAndClose copies src into dst and always closes dst, including when the
// copy fails. Windows cannot delete a file while a handle to it is open, so
// an unclosed destination would make t.TempDir cleanup fail and hide the copy
// error. It reports both the copy error and the close error.
func copyAndClose(dst io.WriteCloser, src io.Reader) error {
	_, copyErr := io.Copy(dst, src)
	return errors.Join(copyErr, dst.Close())
}

type closeTrackingWriter struct {
	closed   bool
	closeErr error
}

func (w *closeTrackingWriter) Write([]byte) (int, error) { return 0, nil }

func (w *closeTrackingWriter) Close() error {
	w.closed = true
	return w.closeErr
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

func TestCopyAndCloseClosesDestinationAfterCopyFailure(t *testing.T) {
	t.Parallel()

	copyErr := errors.New("copy failed")
	closeErr := errors.New("close failed")
	dst := &closeTrackingWriter{closeErr: closeErr}
	err := copyAndClose(dst, failingReader{err: copyErr})
	if !dst.closed {
		t.Fatal("destination was not closed after the copy failed")
	}
	if !errors.Is(err, copyErr) || !errors.Is(err, closeErr) {
		t.Fatalf("copyAndClose error = %v, want both the copy and close errors", err)
	}
}
