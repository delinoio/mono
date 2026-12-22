// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// stubBusybox is a busybox replacement. With --list it prints $STUB_APPLETS
// and exits with $STUB_LIST_STATUS (default 0), so a test can make the applet
// listing fail without a real busybox.
const stubBusybox = `#!/usr/bin/env bash
if [ "${1:-}" = "--list" ]; then
  [ -n "${STUB_APPLETS:-}" ] && printf '%s\n' "$STUB_APPLETS"
  exit "${STUB_LIST_STATUS:-0}"
fi
exit 0
`

// stubFile describes the staged fixtures as static amd64 executables by
// default. The fixtures contain a shell script and plain text. Like the real
// file, it includes the input path unless -b is given.
const stubFile = `#!/usr/bin/env bash
follow=0
brief=0
target=""
for arg in "$@"; do
  case "$arg" in
    -L) follow=1 ;;
    -b) brief=1 ;;
    --) ;;
    *) target="$arg" ;;
  esac
done
prefix=""
if [ "$brief" = 0 ]; then
  prefix="$target: "
fi
if [ "$follow" = 0 ] && [ -L "$target" ]; then
  echo "${prefix}symbolic link to $(readlink "$target")"
elif [ ! -e "$target" ]; then
  echo "${prefix}cannot open ('No such file or directory')"
else
  case "${target##*/}" in
    busybox) description="${STUB_BUSYBOX_FILE_DESCRIPTION:-ELF 64-bit LSB executable, x86-64, version 1 (GNU/Linux), ${STUB_BUSYBOX_LINKAGE:-statically linked}}" ;;
    ownsand-guest) description="${STUB_GUEST_FILE_DESCRIPTION:-ELF 64-bit LSB executable, x86-64, version 1 (SYSV), statically linked}" ;;
    *) exit 1 ;;
  esac
  echo "$prefix$description"
fi
`

// rootfsBuild is one prepared run of build-rootfs.sh.
type rootfsBuild struct {
	t      *testing.T
	script string
	dir    string
	out    string
	env    []string
}

func newRootfsBuild(t *testing.T) *rootfsBuild {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the root file system build runs on Linux")
	}
	for _, tool := range []string{"bash", "mktemp", "truncate"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not available: %v", tool, err)
		}
	}
	script, err := filepath.Abs("build-rootfs.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	stubs := filepath.Join(dir, "bin")
	if err := os.Mkdir(stubs, 0o755); err != nil {
		t.Fatal(err)
	}
	busybox := filepath.Join(stubs, "busybox")
	if err := os.WriteFile(busybox, []byte(stubBusybox), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stubs, "file"), []byte(stubFile), 0o755); err != nil {
		t.Fatal(err)
	}
	guest := filepath.Join(dir, "guest")
	if err := os.WriteFile(guest, []byte("guest"), 0o755); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(dir, "tmp")
	if err := os.Mkdir(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	return &rootfsBuild{
		t:      t,
		script: script,
		dir:    dir,
		out:    filepath.Join(dir, "rootfs.ext4"),
		env: []string{
			"PATH=" + stubs + string(os.PathListSeparator) + os.Getenv("PATH"),
			"BUSYBOX=" + busybox,
			"GUEST_BINARY=" + guest,
			// An empty value makes the script use the checkout license, so a
			// GUEST_LICENSE override that the caller exported does not reach
			// the default-license tests. A test of an override appends its own
			// value, and the later entry wins.
			"GUEST_LICENSE=",
			"GOARCH=amd64",
			"TMPDIR=" + tmp,
		},
	}
}

func (b *rootfsBuild) run(extra ...string) (string, error) {
	cmd := exec.Command("bash", b.script, b.out, "8")
	cmd.Env = append(append(os.Environ(), b.env...), extra...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// requireNoScratch checks that the build removed its scratch directory.
func (b *rootfsBuild) requireNoScratch() {
	b.t.Helper()
	b.requireNoScratchIn("tmp")
}

// requireNoScratchIn checks that the scratch parent directory name, relative
// to the build directory, holds no entries.
func (b *rootfsBuild) requireNoScratchIn(name string) {
	b.t.Helper()
	entries, err := os.ReadDir(filepath.Join(b.dir, name))
	if err != nil {
		b.t.Fatal(err)
	}
	if len(entries) != 0 {
		b.t.Fatalf("the build left %d scratch entries behind", len(entries))
	}
}

// requireFailure checks that err is a non-zero exit of the script.
func requireFailure(t *testing.T, out string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("the build succeeded, want a failure\n%s", out)
	}
	if _, ok := err.(*exec.ExitError); !ok {
		t.Fatalf("run the build: %v", err)
	}
}

func TestFailedAppletListingFailsTheBuildAndKeepsTheOutput(t *testing.T) {
	cases := []struct {
		name    string
		env     []string
		message string
	}{
		{"list exits non-zero", []string{"STUB_APPLETS=sh\nls", "STUB_LIST_STATUS=42"}, "busybox --list failed"},
		{"list prints nothing", []string{"STUB_LIST_STATUS=0"}, "printed no applets"},
		{"list has no sh", []string{"STUB_APPLETS=ls\ncat"}, "does not provide the sh applet"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := newRootfsBuild(t)
			const previous = "the image of an earlier build"
			if err := os.WriteFile(b.out, []byte(previous), 0o644); err != nil {
				t.Fatal(err)
			}
			out, err := b.run(tc.env...)
			requireFailure(t, out, err)
			if !strings.Contains(out, tc.message) {
				t.Fatalf("output lacks %q:\n%s", tc.message, out)
			}
			got, readErr := os.ReadFile(b.out)
			if readErr != nil {
				t.Fatalf("the earlier output is gone: %v", readErr)
			}
			if string(got) != previous {
				t.Fatalf("the earlier output changed to %q", got)
			}
			b.requireNoScratch()
		})
	}
}

func TestStandaloneBuildReportsItsOutput(t *testing.T) {
	t.Parallel()
	b := newRootfsBuild(t)
	mkfs := filepath.Join(b.dir, "bin", "mkfs.ext4")
	if err := os.WriteFile(mkfs, []byte(stubMkfs), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := b.run("STUB_APPLETS=sh", "OWNSAND_ROOTFS_QUIET=")
	if err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	if want := "wrote " + b.out + "\n"; out != want {
		t.Fatalf("output = %q, want %q", out, want)
	}
}

func TestFailedAppletListingCreatesNoOutput(t *testing.T) {
	b := newRootfsBuild(t)
	out, err := b.run("STUB_APPLETS=sh", "STUB_LIST_STATUS=42")
	requireFailure(t, out, err)
	if _, statErr := os.Stat(b.out); !os.IsNotExist(statErr) {
		t.Fatalf("the failed build left an output file: %v", statErr)
	}
}

func TestWorkingAppletListingBuildsTheImage(t *testing.T) {
	if _, err := exec.LookPath("mkfs.ext4"); err != nil {
		if _, statErr := os.Stat("/usr/sbin/mkfs.ext4"); statErr != nil {
			t.Skip("mkfs.ext4 is not available")
		}
	}
	b := newRootfsBuild(t)
	out, err := b.run("STUB_APPLETS=sh\nls\nbusybox\ninit")
	if err != nil {
		t.Fatalf("the build failed: %v\n%s", err, out)
	}
	info, statErr := os.Stat(b.out)
	if statErr != nil {
		t.Fatalf("the build wrote no image: %v", statErr)
	}
	if info.Size() != 8<<20 {
		t.Fatalf("image size = %d, want %d", info.Size(), 8<<20)
	}
	b.requireNoScratch()
}

func TestBusyboxLinkageCheck(t *testing.T) {
	if _, err := exec.LookPath("mkfs.ext4"); err != nil {
		if _, statErr := os.Stat("/usr/sbin/mkfs.ext4"); statErr != nil {
			t.Skip("mkfs.ext4 is not available")
		}
	}
	const applets = "STUB_APPLETS=sh\nls\nbusybox\ninit"
	const dynamic = "dynamically linked, interpreter /lib64/ld-linux-x86-64.so.2"
	cases := []struct {
		name          string
		description   string
		pathDirectory string
		link          bool
		dangling      bool
		wantBuild     bool
	}{
		{name: "static", description: "statically linked", wantBuild: true},
		{name: "static-pie", description: "static-pie linked", wantBuild: true},
		{name: "symlink to static", description: "statically linked", link: true, wantBuild: true},
		{name: "symlink to static-pie", description: "static-pie linked", link: true, wantBuild: true},
		{name: "dynamic", description: dynamic},
		{name: "dynamic with static text in directory", description: dynamic, pathDirectory: "statically linked"},
		{name: "symlink to dynamic", description: dynamic, link: true},
		{name: "dangling symlink", description: "statically linked", link: true, dangling: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := newRootfsBuild(t)
			busybox := filepath.Join(b.dir, "bin", "busybox")
			if tc.pathDirectory != "" {
				dir := filepath.Join(b.dir, tc.pathDirectory)
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				input := filepath.Join(dir, "busybox")
				if err := os.Rename(busybox, input); err != nil {
					t.Fatal(err)
				}
				busybox = input
			}
			if tc.link {
				target := busybox
				if tc.dangling {
					target = filepath.Join(b.dir, "missing-busybox")
				}
				link := filepath.Join(b.dir, "busybox-link")
				if err := os.Symlink(target, link); err != nil {
					t.Fatal(err)
				}
				busybox = link
			}
			env := []string{applets, "BUSYBOX=" + busybox, "STUB_BUSYBOX_LINKAGE=" + tc.description}
			if tc.description == "static-pie linked" {
				env = append(env, "STUB_BUSYBOX_FILE_DESCRIPTION=ELF 64-bit LSB pie executable, x86-64, version 1 (GNU/Linux), static-pie linked")
			}
			out, err := b.run(env...)
			if tc.wantBuild {
				if err != nil {
					t.Fatalf("the build failed: %v\n%s", err, out)
				}
				if _, statErr := os.Stat(b.out); statErr != nil {
					t.Fatalf("the build wrote no image: %v", statErr)
				}
				return
			}
			requireFailure(t, out, err)
			message := "busybox must be statically linked"
			if tc.dangling {
				message = "busybox must be a regular file"
			}
			if !strings.Contains(out, message) {
				t.Fatalf("output lacks %q:\n%s", message, out)
			}
			if _, statErr := os.Stat(b.out); !os.IsNotExist(statErr) {
				t.Fatalf("the failed build left an output file: %v", statErr)
			}
		})
	}
}

const arm64Executable = "ELF 64-bit LSB executable, ARM aarch64, version 1 (SYSV), statically linked"

func TestRootfsRejectsIncompatibleExecutablesBeforeFormatting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		env  string
		want string
	}{
		{"wrong BusyBox architecture", "STUB_BUSYBOX_FILE_DESCRIPTION=" + arm64Executable, "busybox must be a Linux ELF executable for amd64"},
		{"wrong guest architecture", "STUB_GUEST_FILE_DESCRIPTION=" + arm64Executable, "guest helper must be a Linux ELF executable for amd64"},
		{"non-ELF guest", "STUB_GUEST_FILE_DESCRIPTION=Mach-O 64-bit x86-64 executable", "guest helper must be a Linux ELF executable for amd64"},
		{"wrong guest ELF ABI", "STUB_GUEST_FILE_DESCRIPTION=ELF 64-bit LSB executable, x86-64, version 1 (FreeBSD), statically linked", "guest helper must be a Linux ELF executable for amd64"},
		{"wrong ELF type", "STUB_GUEST_FILE_DESCRIPTION=ELF 64-bit LSB relocatable, x86-64, version 1 (SYSV)", "guest helper must be a Linux ELF executable for amd64"},
		{"dynamically linked guest", "STUB_GUEST_FILE_DESCRIPTION=ELF 64-bit LSB pie executable, x86-64, version 1 (SYSV), dynamically linked, interpreter /lib64/ld-linux-x86-64.so.2", "guest helper must be statically linked"},
		{"unsupported guest architecture", "GOARCH=386", "unsupported Linux guest architecture: 386"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newRootfsBuild(t)
			const previous = "an earlier image"
			if err := os.WriteFile(b.out, []byte(previous), 0o644); err != nil {
				t.Fatal(err)
			}
			mkfs := filepath.Join(b.dir, "bin", "mkfs.ext4")
			if err := os.WriteFile(mkfs, []byte("#!/usr/bin/env bash\necho 'unexpected mkfs invocation'\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			out, err := b.run(stubApplets, tc.env)
			requireFailure(t, out, err)
			if !strings.Contains(out, tc.want) || strings.Contains(out, "unexpected mkfs invocation") {
				t.Fatalf("want %q before formatting, got:\n%s", tc.want, out)
			}
			data, err := os.ReadFile(b.out)
			if err != nil || string(data) != previous {
				t.Fatalf("earlier image = %q, read error: %v", data, err)
			}
			b.requireNoScratch()
		})
	}
}

func TestRootfsUsesEffectiveGoArchitecture(t *testing.T) {
	t.Parallel()
	requireMkfs(t)
	b := newRootfsBuild(t)
	const goEnv = `#!/usr/bin/env bash
set -eu
[[ "$GOOS" = linux && "$*" = "env GOARCH" ]]
printf 'arm64\n'
`
	if err := os.WriteFile(filepath.Join(b.dir, "bin", "go"), []byte(goEnv), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := b.run(stubApplets, "GOARCH=", "STUB_BUSYBOX_FILE_DESCRIPTION="+arm64Executable, "STUB_GUEST_FILE_DESCRIPTION="+arm64Executable)
	if err != nil {
		t.Fatalf("the arm64 build failed: %v\n%s", err, out)
	}
	b.requireOutputDirEntries("rootfs.ext4")
}

// fakeGoBuild stands in for go build. It records its -o argument in
// $FAKE_GO_LOG and, unless $FAKE_GO_FAIL is set, writes a guest helper there.
const fakeGoBuild = `#!/usr/bin/env bash
set -eu
[ "$1" = build ]
case "${TMPDIR:-}" in /*) ;; *) echo "go build saw a relative TMPDIR: ${TMPDIR:-}" >&2; exit 1 ;; esac
out=""
while [ "$#" -gt 0 ]; do
  if [ "$1" = -o ]; then out="$2"; fi
  shift
done
printf '%s\n' "$out" > "$FAKE_GO_LOG"
if [ -n "${FAKE_GO_FAIL:-}" ]; then
  echo "compile failed" >&2
  exit 1
fi
printf 'guest' > "$out"
`

// runRelative runs the build from an external directory with a TMPDIR that
// is relative to that directory and without a prebuilt guest helper, so the
// script compiles the helper from inside the checkout with the fake go.
func (b *rootfsBuild) runRelative(extra ...string) (string, string, error) {
	b.t.Helper()
	if err := os.WriteFile(filepath.Join(b.dir, "bin", "go"), []byte(fakeGoBuild), 0o755); err != nil {
		b.t.Fatal(err)
	}
	log := filepath.Join(b.dir, "bin", "go.log")
	cmd := exec.Command("bash", b.script, b.out, "8")
	cmd.Dir = b.dir
	cmd.Env = append(append(os.Environ(), b.env...), "TMPDIR=tmp", "GUEST_BINARY=", "FAKE_GO_LOG="+log, stubApplets)
	cmd.Env = append(cmd.Env, extra...)
	out, err := cmd.CombinedOutput()
	recorded, _ := os.ReadFile(log)
	return string(out), strings.TrimSpace(string(recorded)), err
}

func TestRelativeTmpdirCompilesTheHelperIntoTheScratchRootfs(t *testing.T) {
	t.Parallel()
	requireMkfs(t)
	b := newRootfsBuild(t)
	out, target, err := b.runRelative()
	if err != nil {
		t.Fatalf("the build failed: %v\n%s", err, out)
	}
	if !filepath.IsAbs(target) || filepath.Base(target) != "ownsand-guest" || filepath.Base(filepath.Dir(target)) != "sbin" {
		t.Fatalf("go build -o = %q, want an absolute .../rootfs/sbin/ownsand-guest path", target)
	}
	if strings.HasPrefix(target, filepath.Dir(b.script)) {
		t.Fatalf("go build -o = %q points into the checkout", target)
	}
	b.requireNoScratch()
	b.requireOutputDirEntries("rootfs.ext4")
}

func TestRelativeTmpdirCompileFailureKeepsThePreviousOutput(t *testing.T) {
	t.Parallel()
	requireMkfs(t)
	b := newRootfsBuild(t)
	if err := os.WriteFile(b.out, []byte("previous image"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := b.runRelative("FAKE_GO_FAIL=1")
	requireFailure(t, out, err)
	got, readErr := os.ReadFile(b.out)
	if readErr != nil || string(got) != "previous image" {
		t.Fatalf("output after a failed compile = %q, %v; want the previous image", got, readErr)
	}
	b.requireNoScratch()
}

// requireBelow fails unless target is inside dir. The build script resolves
// its scratch directory with `pwd -P`, so callers pass the physical form of dir.
func requireBelow(t *testing.T, target, dir string) {
	t.Helper()
	if !strings.HasPrefix(target, dir+string(os.PathSeparator)) {
		t.Fatalf("go build -o = %q, want a path below %q", target, dir)
	}
}

func TestAbsoluteTmpdirStillCompilesTheHelper(t *testing.T) {
	t.Parallel()
	requireMkfs(t)
	b := newRootfsBuild(t)
	out, target, err := b.runRelative("TMPDIR=" + filepath.Join(b.dir, "tmp"))
	if err != nil {
		t.Fatalf("the build failed: %v\n%s", err, out)
	}
	// The script reports the physical scratch path, and the test directory can
	// sit under a symlink (for example /var on macOS), so compare physical paths.
	requireBelow(t, target, physicalPath(t, filepath.Join(b.dir, "tmp")))
}

// An absolute TMPDIR that reaches the scratch directory through a symlink must
// still compile the helper under the physical directory, not under the link.
func TestAbsoluteSymlinkedTmpdirCompilesTheHelperUnderThePhysicalDirectory(t *testing.T) {
	t.Parallel()
	requireMkfs(t)
	b := newRootfsBuild(t)
	link := filepath.Join(t.TempDir(), "tmp-link")
	if err := os.Symlink(filepath.Join(b.dir, "tmp"), link); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
	out, target, err := b.runRelative("TMPDIR=" + link)
	if err != nil {
		t.Fatalf("the build failed: %v\n%s", err, out)
	}
	physical := physicalPath(t, filepath.Join(b.dir, "tmp"))
	requireBelow(t, target, physical)
	if strings.HasPrefix(target, link+string(os.PathSeparator)) {
		t.Fatalf("go build -o = %q, want the physical path, not the symlink %q", target, link)
	}
	b.requireNoScratchIn("tmp")
}

// A TMPDIR that begins with a hyphen is a relative path like any other. The
// script must not hand it to mktemp as an option, and must treat it like
// ./-scratch.
func TestHyphenPrefixedTmpdirBehavesLikeARelativeDirectory(t *testing.T) {
	t.Parallel()
	requireMkfs(t)
	b := newRootfsBuild(t)
	if err := os.Mkdir(filepath.Join(b.dir, "-scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, target, err := b.runRelative("TMPDIR=-scratch")
	if err != nil {
		t.Fatalf("the build failed: %v\n%s", err, out)
	}
	if !filepath.IsAbs(target) || filepath.Base(target) != "ownsand-guest" || filepath.Base(filepath.Dir(target)) != "sbin" {
		t.Fatalf("go build -o = %q, want an absolute .../rootfs/sbin/ownsand-guest path", target)
	}
	if !strings.HasPrefix(target, filepath.Join(b.dir, "-scratch")+string(os.PathSeparator)) {
		t.Fatalf("go build -o = %q, want a path below the hyphen-prefixed TMPDIR", target)
	}
	b.requireNoScratchIn("-scratch")
	b.requireOutputDirEntries("rootfs.ext4")
}

func TestHyphenPrefixedTmpdirCompileFailureKeepsThePreviousOutput(t *testing.T) {
	t.Parallel()
	requireMkfs(t)
	b := newRootfsBuild(t)
	if err := os.Mkdir(filepath.Join(b.dir, "-scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.out, []byte("previous image"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, _, err := b.runRelative("TMPDIR=-scratch", "FAKE_GO_FAIL=1")
	requireFailure(t, out, err)
	if !strings.Contains(out, "compile failed") {
		t.Fatalf("the build failed before it ran go build\n%s", out)
	}
	got, readErr := os.ReadFile(b.out)
	if readErr != nil || string(got) != "previous image" {
		t.Fatalf("output after a failed compile = %q, %v; want the previous image", got, readErr)
	}
	b.requireNoScratchIn("-scratch")
}

func TestExcessArgumentsCreateNoImage(t *testing.T) {
	t.Parallel()
	b := newRootfsBuild(t)
	cmd := exec.Command("bash", b.script, b.out, "8", "--unexpected")
	cmd.Env = append(append(os.Environ(), b.env...), "STUB_APPLETS=sh")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Fatalf("error = %v, want exit status 2\n%s", err, out)
	}
	if !strings.HasPrefix(string(out), "usage: ") {
		t.Fatalf("output = %q, want usage", out)
	}
	if _, statErr := os.Lstat(b.out); !os.IsNotExist(statErr) {
		t.Fatalf("the rejected build created an output file: %v", statErr)
	}
	b.requireNoScratch()
}
