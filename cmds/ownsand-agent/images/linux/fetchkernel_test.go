// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fetchKernelBody is the content of the fixture kernel.
var fetchKernelBody = []byte("the pinned guest kernel")

// fetchKernelStubCurl is a curl replacement. It appends the -o path of each
// call to $STUB_OUTS, optionally waits until two stubs run at the same time
// ($STUB_BARRIER: each creates a marker file and waits for the second one, so
// the overlap does not depend on timing), then writes $STUB_BODY to the -o
// file. With STUB_FAIL set, it writes the full body before returning a curl
// error so that a matching checksum cannot hide an ignored exit status.
// STUB_DESTINATION_DIRECTORY makes the destination a directory during the download.
// STUB_RELEASE delays writing the body until the named file exists.
const fetchKernelStubCurl = `#!/usr/bin/env bash
set -e
out=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift ;;
  esac
  shift
done
printf '%s\0' "$out" >> "$STUB_OUTS"
` + waitForDownloadBarrier + waitForDownloadRelease + `
if [ -n "${STUB_DESTINATION_DIRECTORY:-}" ]; then
  mkdir "$STUB_DESTINATION_DIRECTORY"
  cp "$STUB_BODY" "$STUB_DESTINATION_DIRECTORY/sentinel"
fi
cp "$STUB_BODY" "$out"
if [ -n "${STUB_FAIL:-}" ]; then
  exit 56
fi
`

// fetchKernelStubUname reports the architecture in $STUB_ARCH, so the tests
// also run on a host that is not x86_64.
const fetchKernelStubUname = `#!/usr/bin/env bash
echo "${STUB_ARCH:-x86_64}"
`

type kernelFetch struct {
	t          *testing.T
	script     string // temporary copy of fetch-kernel.sh pinned to the fixture
	stub       string // directory with the stub curl and uname
	outDir     string
	kernelName string
	outputs    string // file that records the -o path of every download
	sum        string // SHA-256 of the fixture kernel
}

// newKernelFetch copies fetch-kernel.sh and replaces its pinned URL and
// digest lines with the fixture values, so the production script needs no
// test hook. The test fails when the script no longer has these two lines.
func newKernelFetch(t *testing.T) *kernelFetch {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fetch script runs in a Linux container, not on Windows")
	}
	for _, tool := range []string{"bash", "sha256sum", "mktemp", "seq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not available: %v", tool, err)
		}
	}
	original, err := os.ReadFile("fetch-kernel.sh")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(fetchKernelBody)
	digest := hex.EncodeToString(sum[:])
	replaced := 0
	lines := strings.Split(string(original), "\n")
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "url="):
			lines[i] = `url="https://downloads.invalid/vmlinux"`
			replaced++
		case strings.HasPrefix(line, "sha256="):
			lines[i] = `sha256="` + digest + `"`
			replaced++
		}
	}
	if replaced != 2 {
		t.Fatalf("fetch-kernel.sh has %d pinned url/sha256 lines, want 2", replaced)
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fetch-kernel.sh")
	if err := writeFixtureScript(script, []byte(strings.Join(lines, "\n")), 0o755); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(dir, "bin")
	if err := os.Mkdir(stub, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"curl": fetchKernelStubCurl, "uname": fetchKernelStubUname} {
		if err := writeFixtureScript(filepath.Join(stub, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	outDir := filepath.Join(dir, "out")
	if err := os.Mkdir(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	return &kernelFetch{
		t:          t,
		script:     script,
		stub:       stub,
		outDir:     outDir,
		kernelName: "vmlinux",
		outputs:    filepath.Join(dir, "outputs"),
		sum:        digest,
	}
}

func (k *kernelFetch) kernel() string { return filepath.Join(k.outDir, k.kernelName) }

// body writes a download body next to the stub and returns its path.
func (k *kernelFetch) body(name string, data []byte) string {
	k.t.Helper()
	path := filepath.Join(k.stub, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		k.t.Fatal(err)
	}
	return path
}

func (k *kernelFetch) seed(data []byte) {
	k.t.Helper()
	if err := os.WriteFile(k.kernel(), data, 0o644); err != nil {
		k.t.Fatal(err)
	}
	// Set the fixture mode explicitly because the umask can narrow it on creation.
	if err := os.Chmod(k.kernel(), 0o644); err != nil {
		k.t.Fatal(err)
	}
}

// command builds one helper run; extra holds more environment variables.
func (k *kernelFetch) command(body string, extra ...string) *exec.Cmd {
	cmd := exec.Command("bash", k.script, k.kernel())
	cmd.Env = append(os.Environ(),
		"PATH="+k.stub+string(os.PathListSeparator)+os.Getenv("PATH"),
		"STUB_OUTS="+k.outputs,
		"STUB_BODY="+body,
	)
	cmd.Env = append(cmd.Env, extra...)
	return cmd
}

func (k *kernelFetch) run(body string, extra ...string) (string, error) {
	out, err := k.command(body, extra...).CombinedOutput()
	return string(out), err
}

// downloads returns the staging path of each download in start order.
func (k *kernelFetch) downloads() []string {
	k.t.Helper()
	data, err := os.ReadFile(k.outputs)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		k.t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}

// requireKernel checks that the published kernel holds exactly want, is
// world readable and that the output directory holds nothing else (no
// staging file is left).
func (k *kernelFetch) requireKernel(want []byte) {
	k.t.Helper()
	got, err := os.ReadFile(k.kernel())
	if err != nil {
		k.t.Fatalf("read the published kernel: %v", err)
	}
	if string(got) != string(want) {
		k.t.Fatalf("the published kernel holds %q, want %q", got, want)
	}
	info, err := os.Stat(k.kernel())
	if err != nil {
		k.t.Fatal(err)
	}
	if info.Mode().Perm()&0o444 != 0o444 {
		k.t.Fatalf("the published kernel has mode %v, want it world readable", info.Mode().Perm())
	}
	k.requireNoLeftovers()
}

func (k *kernelFetch) requireNoLeftovers() {
	k.t.Helper()
	entries, err := os.ReadDir(k.outDir)
	if err != nil {
		k.t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != filepath.Base(k.kernel()) {
			k.t.Fatalf("the output directory holds %q besides the kernel", entry.Name())
		}
	}
}

func TestFetchKernelSinglePublishesReadableKernel(t *testing.T) {
	t.Parallel()
	k := newKernelFetch(t)
	body := k.body("good", fetchKernelBody)
	if out, err := k.run(body); err != nil {
		t.Fatalf("fetch: %v\n%s", err, out)
	}
	k.requireKernel(fetchKernelBody)
	if got := k.downloads(); len(got) != 1 {
		t.Fatalf("downloads = %v, want 1", got)
	}
}

func TestFetchKernelPublishesAtPathsWithNewlines(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name       string
		outDir     string
		kernelName string
	}{
		{name: "parent directory", outDir: "out\npath", kernelName: "vmlinux"},
		{name: "basename", outDir: "out", kernelName: "vmlinux\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			k := newKernelFetch(t)
			k.outDir = filepath.Join(filepath.Dir(k.outDir), test.outDir)
			k.kernelName = test.kernelName
			if err := os.MkdirAll(k.outDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if out, err := k.run(k.body("good", fetchKernelBody)); err != nil {
				t.Fatalf("fetch: %v\n%s", err, out)
			}
			k.requireKernel(fetchKernelBody)
			if got := k.downloads(); len(got) != 1 {
				t.Fatalf("downloads = %q, want 1", got)
			}
		})
	}
}

func TestFetchKernelReplacesAnOlderKernelWithALongName(t *testing.T) {
	t.Parallel()
	for _, length := range []int{239, 240, 255} {
		t.Run(strconv.Itoa(length), func(t *testing.T) {
			k := newKernelFetch(t)
			k.kernelName = strings.Repeat("a", length)
			k.seed([]byte("an older kernel"))
			body := k.body("good", fetchKernelBody)
			if out, err := k.run(body); err != nil {
				t.Fatalf("fetch: %v\n%s", err, out)
			}
			k.requireKernel(fetchKernelBody)
			info, err := os.Stat(k.kernel())
			if err != nil {
				t.Fatal(err)
			}
			if mode := info.Mode().Perm(); mode != 0o644 {
				t.Fatalf("kernel mode = %04o, want 0644", mode)
			}
		})
	}
}

func TestFetchKernelRejectsDirectoryDestination(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name          string
		wantDownloads int
	}{
		{name: "before download", wantDownloads: 0},
		{name: "during download", wantDownloads: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			k := newKernelFetch(t)
			body := k.body("good", fetchKernelBody)
			sentinel := filepath.Join(k.kernel(), "sentinel")
			var extra []string
			if test.wantDownloads == 0 {
				if err := os.Mkdir(k.kernel(), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(sentinel, fetchKernelBody, 0o644); err != nil {
					t.Fatal(err)
				}
			} else {
				extra = append(extra, "STUB_DESTINATION_DIRECTORY="+k.kernel())
			}
			out, err := k.run(body, extra...)
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("fetch with a directory destination: err = %v, want nonzero exit\n%s", err, out)
			}
			if !strings.Contains(out, k.kernel()) || !strings.Contains(out, "is a directory") {
				t.Errorf("output does not identify the destination as a directory:\n%s", out)
			}
			if strings.Contains(out, "wrote "+k.kernel()) {
				t.Errorf("fetch reported success:\n%s", out)
			}
			if got := k.downloads(); len(got) != test.wantDownloads {
				t.Errorf("downloads = %v, want %d", got, test.wantDownloads)
			}
			got, err := os.ReadFile(sentinel)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(fetchKernelBody) {
				t.Errorf("sentinel contents = %q, want %q", got, fetchKernelBody)
			}
			entries, err := os.ReadDir(k.kernel())
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "sentinel" {
				t.Errorf("destination entries = %v, want only sentinel", entries)
			}
			k.requireNoLeftovers()
		})
	}
}

func TestFetchKernelOverlappingFetchesUseOwnStagingFiles(t *testing.T) {
	t.Parallel()
	k := newKernelFetch(t)
	body := k.body("good", fetchKernelBody)
	barrier := t.TempDir()
	var wg sync.WaitGroup
	outputs := make([]string, 2)
	errs := make([]error, 2)
	for i := range outputs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outputs[i], errs[i] = k.run(body, "STUB_BARRIER="+barrier)
		}()
	}
	wg.Wait()
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("fetch %d: %v\n%s", i, errs[i], outputs[i])
		}
	}
	k.requireKernel(fetchKernelBody)
	staging := k.downloads()
	if len(staging) != 2 {
		t.Fatalf("downloads = %v, want 2 (both fetches downloaded at once)", staging)
	}
	if dir := filepath.Dir(staging[0]); dir == filepath.Dir(staging[1]) {
		t.Fatalf("both fetches used the same staging directory %q", dir)
	}
	for _, path := range staging {
		if filepath.Dir(filepath.Dir(path)) != k.outDir || filepath.Base(path) != k.kernelName {
			t.Fatalf("staging file %q must be named %q in a temporary directory beside %q", path, k.kernelName, k.kernel())
		}
	}
}

// While a fetch with the right download overlaps one with a wrong download,
// the wrong one must fail without touching what the other one publishes.
func TestFetchKernelFailedFetchNeverReplacesAKernelAnotherFetchPublished(t *testing.T) {
	t.Parallel()
	k := newKernelFetch(t)
	good := k.body("good", fetchKernelBody)
	bad := k.body("bad", []byte("wrong bytes"))
	out, err := runOverlappingKernelDownloads(t, k.run, good, bad, k.kernel(), fetchKernelBody)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(out, "could not verify the downloaded kernel against SHA-256 "+k.sum) {
		t.Fatalf("the fetch with the wrong download: want a checksum failure, got %v\n%s", err, out)
	}
	k.requireKernel(fetchKernelBody)
}

func TestFetchKernelVerificationFailureLeavesAnExistingKernel(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		body     []byte
		hashFail bool
	}{
		{name: "digest mismatch", body: []byte("wrong bytes")},
		{name: "hash command fails", body: fetchKernelBody, hashFail: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			k := newKernelFetch(t)
			k.kernelName = "vm\nlinux"
			older := []byte("an older kernel")
			k.seed(older)
			if test.hashFail {
				writeFailingSHA256Sum(t, k.stub, k.sum)
			}
			out, err := k.run(k.body("fixture", test.body))
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("fetch with failed verification: err = %v, want nonzero exit\n%s", err, out)
			}
			k.requireKernel(older)
		})
	}
}

func TestFetchKernelChecksumMismatchPublishesNothing(t *testing.T) {
	t.Parallel()
	k := newKernelFetch(t)
	body := k.body("bad", []byte("wrong bytes"))
	if out, err := k.run(body); err == nil {
		t.Fatalf("fetch succeeded with a wrong download\n%s", out)
	}
	if _, err := os.Stat(k.kernel()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the kernel path exists after a failed verification: %v", err)
	}
	k.requireNoLeftovers()
}

func TestFetchKernelFailedDownloadLeavesAnExistingKernel(t *testing.T) {
	t.Parallel()
	k := newKernelFetch(t)
	older := []byte("an older kernel")
	k.seed(older)
	body := k.body("good", fetchKernelBody)
	out, err := k.run(body, "STUB_FAIL=1")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 56 {
		t.Fatalf("want curl exit status 56 after it writes a complete body, got %v\n%s", err, out)
	}
	k.requireKernel(older)
}

func TestFetchKernelCancelsActiveDownload(t *testing.T) {
	t.Parallel()
	for _, tc := range downloadInterruptions {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			k := newKernelFetch(t)
			older := []byte("an older kernel")
			if tc.seeded {
				k.seed(older)
			}
			requireInterruptedDownload(t, k.command(""), k.stub, tc.signal, tc.status)
			if tc.seeded {
				k.requireKernel(older)
			} else {
				if _, err := os.Lstat(k.kernel()); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("kernel path after interruption: %v, want absent", err)
				}
				k.requireNoLeftovers()
			}
		})
	}
}

var downloadInterruptions = []struct {
	name   string
	signal syscall.Signal
	status int
	seeded bool
}{
	{"TERM/seeded", syscall.SIGTERM, 143, true},
	{"TERM/empty", syscall.SIGTERM, 143, false},
	{"INT/seeded", syscall.SIGINT, 130, true},
	{"INT/empty", syscall.SIGINT, 130, false},
}

// blockingCurl ignores TERM to model a child that receives a signal before
// Bash resets its handlers. exec keeps the recorded PID as the only transfer.
const blockingCurl = `#!/usr/bin/env bash
if [ "$1" = --warm-up ]; then exit 0; fi
set -eu
trap '' TERM
[ "$2" = "-o" ]
printf partial > "$3"
printf '%s\n' "$$" > "$STUB_READY"
exec sleep 60
`

func requireInterruptedDownload(t *testing.T, cmd *exec.Cmd, stub string, signal syscall.Signal, status int) {
	t.Helper()
	if err := writeFixtureScript(filepath.Join(stub, "curl"), []byte(blockingCurl), 0o755); err != nil {
		t.Fatal(err)
	}
	warmImageStub(t, filepath.Join(stub, "curl"))
	ready := filepath.Join(stub, "ready")
	cmd.Env = append(cmd.Env, "STUB_READY="+ready)
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.WaitDelay = time.Second
	// Start Bash directly so it can trap INT. An asynchronous shell launch
	// can pass down an ignored INT disposition when job control is off.
	fixture := startImageFixtureProcess(t, cmd)
	var transfer *os.Process
	defer func() {
		if transfer != nil {
			_ = transfer.Kill()
			_ = transfer.Release()
		}
	}()

	const deadline = 5 * time.Second
	readyTimeout := time.NewTimer(deadline)
	defer readyTimeout.Stop()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for transfer == nil {
		data, err := os.ReadFile(ready)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if line, ok := strings.CutSuffix(string(data), "\n"); ok {
			pid, err := strconv.Atoi(line)
			if err != nil || pid <= 1 {
				t.Fatalf("invalid curl PID %q", line)
			}
			transfer, err = os.FindProcess(pid)
			if err != nil {
				t.Fatal(err)
			}
			fixture.ready = true
			break
		}
		select {
		case <-fixture.done:
			t.Fatalf("helper exited before curl was ready: %v\n%s", fixture.waitErr, &output)
		case <-readyTimeout.C:
			t.Fatal("curl did not start writing the staged download")
		case <-poll.C:
		}
	}

	if err := cmd.Process.Signal(signal); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fixture.done:
		var exit *exec.ExitError
		if !errors.As(fixture.waitErr, &exit) || exit.ExitCode() != status {
			t.Fatalf("helper exit = %v, want status %d\n%s", fixture.waitErr, status, &output)
		}
	case <-time.After(deadline):
		t.Fatalf("helper did not exit after %v", signal)
	}
	if err := transfer.Signal(syscall.Signal(0)); !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("check curl PID %d after helper exits: %v, want reaped", transfer.Pid, err)
	}
	_ = transfer.Release()
	transfer = nil
}

// A signal that arrives while mktemp is creating the stage must not leave the
// stage behind. The helper installs its handlers before it creates the stage,
// so Bash runs the EXIT cleanup once mktemp returns. The test also guards the
// handlers against reading $! before any background job exists, which aborts
// Bash 3.2 under set -u.
func TestFetchKernelInterruptedDuringStageCreationLeavesNoStage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		signal syscall.Signal
		code   int
		seed   bool // an existing kernel that the failed run must not touch
	}{
		{"TERM/empty", syscall.SIGTERM, 143, false},
		{"INT/empty", syscall.SIGINT, 130, false},
		{"TERM/seeded", syscall.SIGTERM, 143, true},
		{"INT/seeded", syscall.SIGINT, 130, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			k := newKernelFetch(t)
			mktemp, err := exec.LookPath("mktemp")
			if err != nil {
				t.Fatal(err)
			}
			if err := writeFixtureScript(filepath.Join(k.stub, "mktemp"), []byte(stubStageMktemp), 0o755); err != nil {
				t.Fatal(err)
			}
			warmImageStub(t, filepath.Join(k.stub, "mktemp"))
			ready := filepath.Join(k.stub, "stage-ready")
			release := filepath.Join(k.stub, "stage-release")
			env := []string{"STUB_REAL_MKTEMP=" + mktemp, "STUB_STAGE_READY=" + ready, "STUB_STAGE_RELEASE=" + release}
			older := []byte("an older kernel")
			if tc.seed {
				k.seed(older)
			}
			var output bytes.Buffer
			cmd := k.command("", env...)
			cmd.Stdout, cmd.Stderr = &output, &output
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
					t.Fatalf("helper exited before mktemp created the stage: %v\n%s", fixture.waitErr, &output)
				case <-timeout.C:
					t.Fatal("mktemp did not create the stage")
				case <-poll.C:
				}
			}
			fixture.ready = true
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
					t.Fatalf("helper exit = %v, want status %d\n%s", fixture.waitErr, tc.code, &output)
				}
			case <-time.After(deadline):
				t.Fatalf("helper did not exit after %v", tc.signal)
			}
			if strings.Contains(output.String(), "unbound variable") {
				t.Fatalf("helper aborted on an unbound variable:\n%s", &output)
			}
			if _, err := os.Lstat(stage); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the stage %q after the interruption: %v, want removed", stage, err)
			}
			if got := k.downloads(); len(got) != 0 {
				t.Fatalf("downloads = %v, want none", got)
			}
			if tc.seed {
				k.requireKernel(older)
			} else {
				if _, err := os.Lstat(k.kernel()); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("kernel path after interruption: %v, want absent", err)
				}
				k.requireNoLeftovers()
			}
		})
	}
}

func TestFetchKernelRejectsOtherArchitecturesBeforeDownloading(t *testing.T) {
	t.Parallel()
	k := newKernelFetch(t)
	body := k.body("good", fetchKernelBody)
	out, err := k.run(body, "STUB_ARCH=aarch64")
	if err == nil {
		t.Fatalf("fetch succeeded on a non-x86_64 host\n%s", out)
	}
	if !strings.Contains(out, "only the x86_64 kernel is pinned") {
		t.Fatalf("output does not report the architecture:\n%s", out)
	}
	if got := k.downloads(); len(got) != 0 {
		t.Fatalf("downloads = %v, want none", got)
	}
	k.requireNoLeftovers()
}

func TestFetchKernelRequiresExactlyOneArgument(t *testing.T) {
	t.Parallel()
	k := newKernelFetch(t)
	cmd := exec.Command("bash", k.script)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Fatalf("fetch without an argument: err = %T, want exit status 2\n%s", err, out)
	}
	if !strings.Contains(string(out), "usage:") {
		t.Fatalf("output has no usage line:\n%s", out)
	}
}
