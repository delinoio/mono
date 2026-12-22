// SPDX-License-Identifier: FSL-1.1-ALv2

// Package linux holds the tests of the Linux guest image build scripts that
// run without Docker. The kernel source cache helper runs against a stub
// curl on PATH, so no test uses the network. The tests need bash and GNU
// sha256sum and skip without them (macOS has shasum only) and on Windows;
// the helper itself runs inside the Debian build container. The root file
// system script runs against a stub busybox in build-rootfs_test.go.
package linux

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// goodBody is the content of the pinned archive.
var goodBody = []byte("the pinned kernel source")

const (
	kernelVersion = "1.2.3"
	kernelURL     = "https://downloads.invalid/linux-1.2.3.tar.xz"
)

// stubCurl is a curl replacement. It records one line per call in
// $STUB_CALLS, optionally waits until two stubs run at the same time
// ($STUB_BARRIER: each creates a marker file and waits for the second one,
// so the overlap does not depend on timing), then writes $STUB_BODY to the
// -o file. With STUB_FAIL set, it writes the full body before returning a
// curl error so that a matching checksum cannot hide an ignored exit status.
// With STUB_MKDIR set, it creates an obstructing directory with a sentinel
// before writing the download.
// STUB_RELEASE delays writing the body until the named file exists.
const stubCurl = `#!/usr/bin/env bash
out=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift ;;
  esac
  shift
done
echo call >> "$STUB_CALLS"
if [ -n "${STUB_MKDIR:-}" ]; then
  mkdir -p "$STUB_MKDIR" || exit $?
  printf keep > "$STUB_MKDIR/sentinel" || exit $?
fi
` + waitForDownloadBarrier + waitForDownloadRelease + `
cp "$STUB_BODY" "$out" || exit $?
if [ -n "${STUB_FAIL:-}" ]; then
  exit 56
fi
`

// Count file entries directly so a newline in a path never counts as a marker.
const downloadBarrierReady = `
download_barrier_ready() {
  local marker count=0
  for marker in "$1"/started.*; do
    [ -f "$marker" ] || continue
    count=$((count + 1))
    if [ "$count" -ge 2 ]; then
      return 0
    fi
  done
  return 1
}
`

const waitForDownloadBarrier = downloadBarrierReady + `
if [ -n "${STUB_BARRIER:-}" ]; then
  : > "$STUB_BARRIER/started.$$"
  for _ in $(seq 1 600); do
    download_barrier_ready "$STUB_BARRIER" && break
    sleep 0.1
  done
  if ! download_barrier_ready "$STUB_BARRIER"; then
    echo "the second download did not start" >&2
    exit 1
  fi
fi
`

func TestDownloadBarrierReady(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the download stubs do not run on Windows")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skipf("bash is not available: %v", err)
	}
	for _, tc := range []struct{ name, parent string }{
		{"ordinary path", "barrier"},
		{"newline path", "barrier\nparent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			barrier := filepath.Join(t.TempDir(), tc.parent)
			if err := os.MkdirAll(filepath.Join(barrier, "started.directory"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(barrier, "release"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			for count, marker := range []string{"started.1", "started.2"} {
				if err := os.WriteFile(filepath.Join(barrier, marker), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(bash, "-c", downloadBarrierReady+`download_barrier_ready "$1"`, "bash", barrier)
				out, err := cmd.CombinedOutput()
				if count == 0 {
					var exitErr *exec.ExitError
					if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
						t.Fatalf("one marker must keep the barrier closed: %v\n%s", err, out)
					}
				} else if err != nil {
					t.Fatalf("two markers must open the barrier: %v\n%s", err, out)
				}
			}
		})
	}
}

// The wrong-body stub waits here after both downloads have started.
const waitForDownloadRelease = `
if [ -n "${STUB_RELEASE:-}" ]; then
  for _ in $(seq 1 600); do
    [ -f "$STUB_RELEASE" ] && break
    sleep 0.1
  done
  if [ ! -f "$STUB_RELEASE" ]; then
    echo "timed out waiting for the test to release the download" >&2
    exit 1
  fi
fi
`

// stubSignalMove runs the native mv, then signals the helper before it can
// handle the publication result. The marker shows that mv returned.
const stubSignalMove = `#!/usr/bin/env bash
status=0
"$STUB_REAL_MV" "$@" || status=$?
: > "$STUB_MOVE_DONE"
kill -s "$STUB_SIGNAL" "$PPID"
exit "$status"
`

type fill struct {
	t      *testing.T
	script string
	stub   string // directory with the stub curl
	cache  string
	calls  string
	sum    string // SHA-256 of the pinned archive
}

func newFill(t *testing.T) *fill {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the cache helper runs in a Linux container, not on Windows")
	}
	for _, tool := range []string{"bash", "sha256sum", "mktemp", "seq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not available: %v", tool, err)
		}
	}
	script, err := filepath.Abs("fetch-kernel-source.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	stub := filepath.Join(dir, "bin")
	if err := os.Mkdir(stub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stub, "curl"), []byte(stubCurl), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(goodBody)
	return &fill{
		t:      t,
		script: script,
		stub:   stub,
		cache:  filepath.Join(dir, "cache"),
		calls:  filepath.Join(dir, "calls"),
		sum:    hex.EncodeToString(sum[:]),
	}
}

// body writes a download body next to the stub and returns its path.
func (f *fill) body(name string, data []byte) string {
	f.t.Helper()
	path := filepath.Join(f.stub, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func (f *fill) archive() string {
	return filepath.Join(f.cache, "linux-"+kernelVersion+".tar.xz")
}

// seed publishes data as a world-readable archive, as an earlier build does.
func (f *fill) seed(data []byte) {
	f.t.Helper()
	f.seedMode(data, 0o644)
}

// seedMode writes the archive with exactly mode. The explicit chmod defeats
// the process umask, which would otherwise narrow the mode WriteFile applies.
func (f *fill) seedMode(data []byte, mode os.FileMode) {
	f.t.Helper()
	if err := os.MkdirAll(f.cache, 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.archive(), data, mode); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chmod(f.archive(), mode); err != nil {
		f.t.Fatal(err)
	}
}

// command builds one helper run; extra holds more environment variables.
func (f *fill) command(body string, extra ...string) *exec.Cmd {
	cmd := exec.Command("bash", f.script, kernelVersion, f.sum, kernelURL, f.cache)
	cmd.Env = append(os.Environ(),
		"PATH="+f.stub+string(os.PathListSeparator)+os.Getenv("PATH"),
		"STUB_CALLS="+f.calls,
		"STUB_BODY="+body,
	)
	cmd.Env = append(cmd.Env, extra...)
	return cmd
}

func (f *fill) run(body string, extra ...string) (string, error) {
	out, err := f.command(body, extra...).CombinedOutput()
	return string(out), err
}

func runOverlappingKernelDownloads(t *testing.T, run func(string, ...string) (string, error), good, bad, destination string, want []byte) (string, error) {
	t.Helper()
	barrier := t.TempDir()
	release := filepath.Join(barrier, "release")
	done := make(chan struct{})
	var badOut string
	var badErr error
	go func() {
		defer close(done)
		badOut, badErr = run(bad, "STUB_BARRIER="+barrier, "STUB_RELEASE="+release)
	}()
	// Release and reap the waiting helper before TempDir cleanup on failure.
	released := false
	defer func() {
		if !released {
			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Errorf("release the wrong download during cleanup: %v", err)
			}
			<-done
		}
	}()
	if out, err := run(good, "STUB_BARRIER="+barrier); err != nil {
		t.Fatalf("the helper with the right download: %v\n%s", err, out)
	}
	got, err := os.ReadFile(destination)
	if err != nil {
		t.Fatalf("read the published file before releasing the wrong download: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("before releasing the wrong download, the published file holds %q, want %q", got, want)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatalf("release the wrong download: %v", err)
	}
	released = true
	<-done
	return badOut, badErr
}

func (f *fill) callCount() int {
	f.t.Helper()
	data, err := os.ReadFile(f.calls)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return strings.Count(string(data), "call\n")
}

// requireArchive checks that the archive holds exactly want and that the
// cache directory holds nothing else (no temporary file is left). It does not
// check the mode: a reused archive keeps whatever mode it was seeded with.
func (f *fill) requireArchive(want []byte) {
	f.t.Helper()
	got, err := os.ReadFile(f.archive())
	if err != nil {
		f.t.Fatalf("read the published archive: %v", err)
	}
	if string(got) != string(want) {
		f.t.Fatalf("the published archive holds %q, want %q", got, want)
	}
	f.requireNoLeftovers()
}

// requirePublishedArchive checks requireArchive and that the helper published
// the archive world readable, which only a fresh publish has to guarantee.
func (f *fill) requirePublishedArchive(want []byte) {
	f.t.Helper()
	f.requireArchive(want)
	info, err := os.Stat(f.archive())
	if err != nil {
		f.t.Fatal(err)
	}
	if info.Mode().Perm()&0o444 != 0o444 {
		f.t.Fatalf("the published archive has mode %v, want it world readable", info.Mode().Perm())
	}
}

// requireArchiveMode checks that the archive still has exactly mode.
func (f *fill) requireArchiveMode(mode os.FileMode) {
	f.t.Helper()
	info, err := os.Stat(f.archive())
	if err != nil {
		f.t.Fatal(err)
	}
	if info.Mode().Perm() != mode {
		f.t.Fatalf("the archive has mode %v, want %v", info.Mode().Perm(), mode)
	}
}

func (f *fill) requireNoLeftovers() {
	f.t.Helper()
	entries, err := os.ReadDir(f.cache)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != filepath.Base(f.archive()) {
			f.t.Fatalf("the cache directory holds %q besides the archive", entry.Name())
		}
	}
}

// The checksum command prints a matching digest but reports an error.
func writeFailingSHA256Sum(t *testing.T, stub, digest string) {
	t.Helper()
	script := "#!/usr/bin/env bash\nprintf '%s  -\\n' '" + digest + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(stub, "sha256sum"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestColdCacheDownloadsAndPublishesOnce(t *testing.T) {
	f := newFill(t)
	body := f.body("good", goodBody)
	if out, err := f.run(body); err != nil {
		t.Fatalf("fill: %v\n%s", err, out)
	}
	f.requirePublishedArchive(goodBody)
	if got := f.callCount(); got != 1 {
		t.Fatalf("downloader calls = %d, want 1", got)
	}
}

// A relative cache directory that starts with a hyphen is a directory name, not
// an option of mkdir, mktemp or mv. The helper runs from the parent of the
// cache so the path stays relative.
func TestRelativeCachePathWithLeadingHyphen(t *testing.T) {
	f := newFill(t)
	parent := filepath.Dir(f.cache)
	f.cache = filepath.Join(parent, "-kernel-cache")
	body := f.body("good", goodBody)
	run := func() (string, error) {
		cmd := f.command(body)
		cmd.Args[len(cmd.Args)-1] = "-kernel-cache"
		cmd.Dir = parent
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// The cold run creates the directory and publishes a verified archive.
	if out, err := run(); err != nil {
		t.Fatalf("cold fill: %v\n%s", err, out)
	}
	f.requirePublishedArchive(goodBody)
	if got := f.callCount(); got != 1 {
		t.Fatalf("downloader calls after the cold run = %d, want 1", got)
	}
	// The warm run reuses the archive without a download.
	if out, err := run(); err != nil {
		t.Fatalf("warm fill: %v\n%s", err, out)
	}
	f.requireArchive(goodBody)
	if got := f.callCount(); got != 1 {
		t.Fatalf("downloader calls after the warm run = %d, want 1", got)
	}
}

func TestValidCachedArchiveIsReusedWithoutDownload(t *testing.T) {
	f := newFill(t)
	// A cache hit never rewrites the archive, so it keeps a restrictive mode.
	f.seedMode(goodBody, 0o600)
	body := f.body("good", goodBody)
	if out, err := f.run(body); err != nil {
		t.Fatalf("fill: %v\n%s", err, out)
	}
	f.requireArchive(goodBody)
	f.requireArchiveMode(0o600)
	if got := f.callCount(); got != 0 {
		t.Fatalf("downloader calls = %d, want 0", got)
	}
}

func TestCachePathWithNewlineAcceptsUppercaseDigest(t *testing.T) {
	for _, test := range []struct {
		name      string
		warm      bool
		wantCalls int
		wantMode  os.FileMode
	}{
		{name: "warm", warm: true, wantCalls: 0, wantMode: 0o600},
		{name: "cold", wantCalls: 1, wantMode: 0o644},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFill(t)
			f.cache = filepath.Join(filepath.Dir(f.cache), "cache\npath")
			f.sum = strings.ToUpper(f.sum)
			if test.warm {
				f.seedMode(goodBody, test.wantMode)
			}
			if out, err := f.run(f.body("good", goodBody)); err != nil {
				t.Fatalf("fill: %v\n%s", err, out)
			}
			f.requireArchive(goodBody)
			f.requireArchiveMode(test.wantMode)
			if got := f.callCount(); got != test.wantCalls {
				t.Fatalf("downloader calls = %d, want %d", got, test.wantCalls)
			}
		})
	}
}

func TestCachePathWithNewlinePreservesArchiveAfterVerificationFailure(t *testing.T) {
	for _, test := range []struct {
		name     string
		body     []byte
		hashFail bool
	}{
		{name: "digest mismatch", body: []byte("wrong bytes")},
		{name: "hash command fails", body: goodBody, hashFail: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFill(t)
			f.cache = filepath.Join(filepath.Dir(f.cache), "cache\npath")
			older := []byte("a truncated archive")
			f.seed(older)
			if test.hashFail {
				writeFailingSHA256Sum(t, f.stub, f.sum)
			}
			out, err := f.run(f.body("fixture", test.body))
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("fill with failed verification: err = %v, want nonzero exit\n%s", err, out)
			}
			f.requireArchive(older)
			if got := f.callCount(); got != 1 {
				t.Fatalf("downloader calls = %d, want 1", got)
			}
		})
	}
}

func TestInvalidCachedArchiveIsReplacedInTheSameRun(t *testing.T) {
	f := newFill(t)
	f.seed([]byte("a truncated archive that an earlier build published"))
	body := f.body("good", goodBody)
	if out, err := f.run(body); err != nil {
		t.Fatalf("fill: %v\n%s", err, out)
	}
	f.requirePublishedArchive(goodBody)
	if got := f.callCount(); got != 1 {
		t.Fatalf("downloader calls = %d, want 1", got)
	}
}

func TestChecksumMismatchPublishesNothing(t *testing.T) {
	f := newFill(t)
	body := f.body("bad", []byte("wrong bytes"))
	out, err := f.run(body)
	if err == nil {
		t.Fatalf("fill succeeded with a wrong download\n%s", out)
	}
	if !strings.Contains(out, "does not match") {
		t.Fatalf("output does not report the mismatch:\n%s", out)
	}
	if _, err := os.Stat(f.archive()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the archive path exists after a failed verification: %v", err)
	}
	f.requireNoLeftovers()
}

func TestDirectoryAtArchivePathIsRejected(t *testing.T) {
	f := newFill(t)
	sentinel := filepath.Join(f.archive(), "sentinel")
	if err := os.MkdirAll(f.archive(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	body := f.body("good", goodBody)
	out, err := f.run(body)
	if err == nil {
		t.Fatalf("fill succeeded with a directory at the archive path\n%s", out)
	}
	if !strings.Contains(out, f.archive()) || !strings.Contains(out, "is a directory") {
		t.Fatalf("output does not name the directory path:\n%s", out)
	}
	if got := f.callCount(); got != 0 {
		t.Fatalf("downloader calls = %d, want 0", got)
	}
	f.requireObstructingDirectory()
}

func (f *fill) requireObstructingDirectory() {
	f.t.Helper()
	entries, err := os.ReadDir(f.archive())
	if err != nil {
		f.t.Fatalf("read the obstructing directory: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "sentinel" {
		f.t.Fatalf("the obstructing directory changed: %v", entries)
	}
	if got, err := os.ReadFile(filepath.Join(f.archive(), "sentinel")); err != nil || string(got) != "keep" {
		f.t.Fatalf("the sentinel changed: %q, %v", got, err)
	}
	f.requireNoLeftovers()
}

// A directory that appears at the archive path after the early check (a
// race with another process) must also fail the publication and must not
// receive the archive. The stub curl creates the directory during the
// download, which is after the early check and before the rename.
func TestDirectoryAppearingBeforePublishIsRejected(t *testing.T) {
	f := newFill(t)
	body := f.body("good", goodBody)
	out, err := f.run(body, "STUB_MKDIR="+f.archive())
	if err == nil {
		t.Fatalf("fill succeeded although a directory took the archive path\n%s", out)
	}
	if !strings.Contains(out, f.archive()) || !strings.Contains(out, "became a directory") {
		t.Fatalf("output does not name the late directory:\n%s", out)
	}
	f.requireObstructingDirectory()
}

func TestInterruptedCachePublication(t *testing.T) {
	for _, tc := range []struct {
		name       string
		signal     string
		code       int
		obstructed bool
	}{
		{"INT/published", "INT", 130, false},
		{"INT/obstructed", "INT", 130, true},
		{"TERM/published", "TERM", 143, false},
		{"TERM/obstructed", "TERM", 143, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFill(t)
			mv, err := exec.LookPath("mv")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.stub, "mv"), []byte(stubSignalMove), 0o755); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(f.stub, "move-done")
			env := []string{"STUB_REAL_MV=" + mv, "STUB_MOVE_DONE=" + marker, "STUB_SIGNAL=" + tc.signal}
			if tc.obstructed {
				env = append(env, "STUB_MKDIR="+f.archive())
			}

			out, err := f.run(f.body("good", goodBody), env...)
			if _, statErr := os.Stat(marker); statErr != nil {
				t.Fatalf("native mv did not return: %v\n%s", statErr, out)
			}
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != tc.code {
				t.Fatalf("fill exit = %v, want status %d\n%s", err, tc.code, out)
			}
			if tc.obstructed {
				f.requireObstructingDirectory()
			} else {
				f.requireArchive(goodBody)
				f.requireArchiveMode(0o644)
			}
		})
	}
}

func TestFailedDownloadLeavesTheCacheUntouched(t *testing.T) {
	f := newFill(t)
	stale := []byte("a stale archive")
	f.seed(stale)
	body := f.body("good", goodBody)
	out, err := f.run(body, "STUB_FAIL=1")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 56 {
		t.Fatalf("want curl exit status 56 after it writes a complete body, got %v\n%s", err, out)
	}
	f.requireArchive(stale)
}

func TestFetchKernelSourceCancelsActiveDownload(t *testing.T) {
	for _, tc := range downloadInterruptions {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFill(t)
			stale := []byte("a stale archive")
			if tc.seeded {
				f.seed(stale)
			}
			requireInterruptedDownload(t, f.command(""), f.stub, tc.signal, tc.status)
			if tc.seeded {
				f.requireArchive(stale)
			} else {
				if _, err := os.Lstat(f.archive()); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("archive path after interruption: %v, want absent", err)
				}
				f.requireNoLeftovers()
			}
		})
	}
}

// stubStageMktemp runs the native mktemp, which creates the staging
// directory, and then reports readiness and blocks until the test releases it.
// The helper has then called mktemp but not yet stored its result, so a signal
// sent in between reaches it while only the traps installed before the stage
// exists can clean up. STUB_MKTEMP_MKDIR makes the stub also create a
// directory with a sentinel, as another build would, before it reports readiness.
const stubStageMktemp = `#!/usr/bin/env bash
dir="$("$STUB_REAL_MKTEMP" "$@")" || exit $?
if [ -n "${STUB_MKTEMP_MKDIR:-}" ]; then
  mkdir -p "$STUB_MKTEMP_MKDIR" || exit $?
  printf keep > "$STUB_MKTEMP_MKDIR/sentinel" || exit $?
fi
printf '%s\n' "$dir" > "$STUB_STAGE_READY"
for _ in $(seq 1 600); do
  [ -f "$STUB_STAGE_RELEASE" ] && break
  sleep 0.1
done
if [ ! -f "$STUB_STAGE_RELEASE" ]; then
  echo "timed out waiting for the test to release mktemp" >&2
  exit 1
fi
printf '%s\n' "$dir"
`

// stageCreationStub is a helper run that has called the stub mktemp. The stub
// holds the helper in the stage creation until the test writes the release file.
type stageCreationStub struct {
	cmd     *exec.Cmd
	fixture *imageFixtureProcess
	output  *bytes.Buffer
	stage   string // the directory that mktemp created
	release string // the file whose creation lets mktemp return
}

// startStageCreationStub starts the helper with the stub mktemp and returns
// once mktemp has created the stage. extraEnv holds more environment variables
// for the stub; extraFiles reach the helper and its children from descriptor 3.
//
// From the moment the stage path arrives, the stub polls files under the
// test's temporary directory for about a minute and the marker names no PID,
// so a failing test could not stop it by PID. The fixture therefore stops the
// whole process group of the helper and joins the helper before the temporary
// directory cleanup runs, and the original test failure stays the reported one.
func startStageCreationStub(t *testing.T, f *fill, extraEnv []string, extraFiles ...*os.File) *stageCreationStub {
	t.Helper()
	mktemp, err := exec.LookPath("mktemp")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.stub, "mktemp"), []byte(stubStageMktemp), 0o755); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(f.stub, "stage-ready")
	release := filepath.Join(f.stub, "stage-release")
	env := []string{"STUB_REAL_MKTEMP=" + mktemp, "STUB_STAGE_READY=" + ready, "STUB_STAGE_RELEASE=" + release}
	env = append(env, extraEnv...)
	output := new(bytes.Buffer)
	cmd := f.command("", env...)
	cmd.Stdout, cmd.Stderr = output, output
	cmd.ExtraFiles = extraFiles
	cmd.WaitDelay = time.Second
	fixture := startImageFixtureProcess(t, cmd)

	const deadline = 5 * time.Second
	timeout := time.NewTimer(deadline)
	defer timeout.Stop()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	var stage string
	for stage == "" {
		data, err := os.ReadFile(ready)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if line, ok := strings.CutSuffix(string(data), "\n"); ok {
			stage = line
			break
		}
		select {
		case <-fixture.done:
			t.Fatalf("helper exited before mktemp created the stage: %v\n%s", fixture.waitErr, output)
		case <-timeout.C:
			t.Fatal("mktemp did not create the stage")
		case <-poll.C:
		}
	}
	fixture.ready = true
	fixture.stopGroup = true
	return &stageCreationStub{cmd: cmd, fixture: fixture, output: output, stage: stage, release: release}
}

// A signal that arrives while mktemp is creating the stage must not leave the
// stage behind. The helper installs its handlers before it creates the stage,
// so Bash runs the EXIT cleanup once mktemp returns.
func TestFetchKernelSourceInterruptedDuringStageCreationLeavesNoStage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		signal syscall.Signal
		code   int
		seed   bool // a stale archive that the failed run must not touch
		mkdir  bool // a directory that appears at the archive path
	}{
		{"TERM/empty", syscall.SIGTERM, 143, false, false},
		{"INT/empty", syscall.SIGINT, 130, false, false},
		{"TERM/stale", syscall.SIGTERM, 143, true, false},
		{"TERM/obstructed", syscall.SIGTERM, 143, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFill(t)
			var env []string
			stale := []byte("a stale archive")
			if tc.seed {
				f.seed(stale)
			}
			if tc.mkdir {
				env = append(env, "STUB_MKTEMP_MKDIR="+f.archive())
			}
			stub := startStageCreationStub(t, f, env)
			cmd, fixture, release, stage := stub.cmd, stub.fixture, stub.release, stub.stage
			output := stub.output
			const deadline = 5 * time.Second
			if info, err := os.Stat(stage); err != nil || !info.IsDir() {
				t.Fatalf("the stage %q is missing before the signal: %v", stage, err)
			}

			if err := cmd.Process.Signal(tc.signal); err != nil {
				t.Fatal(err)
			}
			// Let mktemp return. A helper without early handlers has already
			// died by now, and the release does not rescue its stage.
			if err := os.WriteFile(release, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			select {
			case <-fixture.done:
				var exit *exec.ExitError
				if !errors.As(fixture.waitErr, &exit) || exit.ExitCode() != tc.code {
					t.Fatalf("helper exit = %v, want status %d\n%s", fixture.waitErr, tc.code, output)
				}
			case <-time.After(deadline):
				t.Fatalf("helper did not exit after %v", tc.signal)
			}
			if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the stage %q after the interruption: %v, want removed", stage, err)
			}
			if got := f.callCount(); got != 0 {
				t.Fatalf("downloader calls = %d, want 0", got)
			}
			switch {
			case tc.mkdir:
				f.requireObstructingDirectory()
			case tc.seed:
				f.requireArchive(stale)
			default:
				if _, err := os.Lstat(f.archive()); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("archive path after interruption: %v, want absent", err)
				}
				f.requireNoLeftovers()
			}
		})
	}
}

// A failure after the stage marker arrives must stop the stub that holds the
// stage creation, and the fixture must join the helper before the temporary
// directory is removed. The release path is a directory, so the release write
// fails as the setup failure of the signal cases would. A pipe that the test
// opens independently of the fixture is open in the helper and every child of
// it, so its EOF shows that the whole group has exited.
func TestImageFixtureCleanupAfterStageMarkerStopsTheStub(t *testing.T) {
	alive, aliveWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer alive.Close()
	defer aliveWrite.Close()

	var stub *stageCreationStub
	var joinedBeforeTempDirCleanup bool
	var stubStopped error
	if !t.Run("setup", func(t *testing.T) {
		f := newFill(t)
		// Cleanups run last-in first-out, so this one runs after the fixture
		// cleanup and before the TempDir cleanup that newFill registered.
		t.Cleanup(func() {
			if stub == nil {
				// startStageCreationStub failed before it returned: it has
				// reported the failure and its own cleanup stops and joins the
				// helper, and nothing here may hide that failure with a nil
				// dereference.
				return
			}
			select {
			case <-stub.fixture.done:
				joinedBeforeTempDirCleanup = true
			default:
			}
			if err := alive.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				stubStopped = err
				return
			}
			if n, err := alive.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
				stubStopped = fmt.Errorf("read %d bytes, error %v, want EOF", n, err)
			}
		})
		stub = startStageCreationStub(t, f, nil, aliveWrite)
		if err := aliveWrite.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(stub.release, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stub.release, nil, 0o644); err == nil {
			t.Fatal("writing the release file into a directory succeeded")
		}
		// Ending the subtest runs the cleanups, as a Fatal call would.
	}) {
		return
	}
	if stub == nil {
		// newFill skipped the setup subtest because a prerequisite is missing
		// (Windows, bash, or a coreutils tool). A skipped subtest makes t.Run
		// return true, so the parent has to follow it; the assertions below
		// need a started stub.
		t.Skip("the setup subtest was skipped: a prerequisite of the fixture is missing")
	}

	if !joinedBeforeTempDirCleanup {
		t.Error("the helper was still running when the TempDir cleanup started")
	}
	if stubStopped != nil {
		t.Errorf("the stage creation stub did not exit during the cleanup: %v", stubStopped)
	}
	var exit *exec.ExitError
	if !errors.As(stub.fixture.waitErr, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Errorf("helper exit = %v, want SIGKILL\n%s", stub.fixture.waitErr, stub.output)
	}
}

func TestOverlappingColdFillsBothEndWithTheVerifiedArchive(t *testing.T) {
	f := newFill(t)
	body := f.body("good", goodBody)
	barrier := t.TempDir()
	var wg sync.WaitGroup
	outputs := make([]string, 2)
	errs := make([]error, 2)
	for i := range outputs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outputs[i], errs[i] = f.run(body, "STUB_BARRIER="+barrier)
		}()
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("fill %d: %v\n%s", i, errs[i], outputs[i])
		}
	}
	f.requirePublishedArchive(goodBody)
	if got := f.callCount(); got != 2 {
		t.Fatalf("downloader calls = %d, want 2 (both fills downloaded at once)", got)
	}
}

func TestFailedFillNeverReplacesAnArchiveAnotherFillPublished(t *testing.T) {
	f := newFill(t)
	good := f.body("good", goodBody)
	bad := f.body("bad", []byte("wrong bytes"))
	out, err := runOverlappingKernelDownloads(t, f.run, good, bad, f.archive(), goodBody)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(out, "does not match SHA-256 "+f.sum) {
		t.Fatalf("the fill with the wrong download: want a checksum failure, got %v\n%s", err, out)
	}
	f.requirePublishedArchive(goodBody)
}
