// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
)

// stubGo replaces only the guest build so publication uses the real lock helper.
// It records $GOARCH and writes a fixture binary or fails with $STUB_GO_STATUS.
const stubGo = `#!/usr/bin/env bash
if [[ "${@: -1}" != ./cmds/ownsand-guest ]]; then
  exec "$STUB_REAL_GO" "$@"
fi
out=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "-o" ]; then out="$arg"; fi
  prev="$arg"
done
if [ -n "${STUB_STALL_GUEST:-}" ]; then
  # Stall like a contender that never returns. The background sleep keeps the
  # inherited output pipes open, so the fixture must bound the output drain too.
  sleep 300 &
  printf '%s\n' "$!" >"$STUB_LOG_DIR/stalled.pid"
  wait
fi
printf '%s\n' "$GOARCH" >"$STUB_LOG_DIR/go.goarch"
printf 'built' >"$out"
exit "${STUB_GO_STATUS:-0}"
`

// stubDocker replaces docker. It records its arguments, each followed by a
// NUL byte so that an argument holding a line feed keeps its boundary, and
// reads what the container would see: the guest helper behind the
// read-only /stage mount. When $STUB_DOCKER_STATUS is 0, it also writes the
// root file system into the /out mount, like build-rootfs.sh does; otherwise
// it fails with that status.
const stubDocker = `#!/usr/bin/env bash
printf '%s\0' "$@" >"$STUB_LOG_DIR/docker.args"
stage=""
out=""
arch=""
mount_source() {
  local v="${1#type=bind,}"
  v="${v%,readonly}"
  v="${v%,target=*}"
  case "$v" in
    \"*) v="${v#\"source=}"; v="${v%\"}"; v="${v//\"\"/\"}" ;;
    *) v="${v#source=}" ;;
  esac
  printf '%s' "$v"
}
for arg in "$@"; do
  case "$arg" in
    OUT_NAME=*) exec "$STUB_LOG_DIR/kernel-docker" "$@" ;;
    *,target=/stage,readonly) stage="$(mount_source "$arg")" ;;
    *,target=/out) out="$(mount_source "$arg")" ;;
    linux/*) arch="${arg#linux/}" ;;
  esac
done
cp "$stage/ownsand-guest" "$STUB_LOG_DIR/staged.bin"
cp "$stage/LICENSE" "$STUB_LOG_DIR/staged.license"
printf '%s\n' "$stage" >"$STUB_LOG_DIR/stage.path"
if [ "${STUB_DOCKER_STATUS:-0}" != 0 ]; then
  printf 'partial' >"$out/rootfs.ext4"
  exit "$STUB_DOCKER_STATUS"
fi
if [ -n "${STUB_ROOTFS_SCRIPT:-}" ]; then
  # Run the real build-rootfs.sh with the environment that the wrapper passes to
  # the container, so its output is forwarded like that of the container.
  vars=()
  prev=""
  for arg in "$@"; do
    if [ "$prev" = "-e" ]; then vars+=("$arg"); fi
    prev="$arg"
  done
  exec env "${vars[@]}" GUEST_BINARY="$stage/ownsand-guest" GUEST_LICENSE="$stage/LICENSE" \
    BUSYBOX="$STUB_BUSYBOX" bash "$STUB_ROOTFS_SCRIPT" "$out/rootfs.ext4" 8
fi
printf 'rootfs-%s' "$arch" >"$out/rootfs.ext4"
`

// stubMkfs replaces mkfs.ext4 and writes the same content as stubDocker into
// the image, which is its last argument.
const stubMkfs = `#!/usr/bin/env bash
printf 'rootfs-%s' "$GOARCH" >"${@: -1}"
`

// stubKernel replaces build-kernel.sh. It writes the kernel and its config,
// or fails with $STUB_KERNEL_STATUS before writing the config.
const stubKernel = `#!/usr/bin/env bash
printf '%s\n' "$1" >"$STUB_LOG_DIR/kernel.arch"
printf 'kernel-%s' "$1" >"$2"
if [ "${STUB_KERNEL_STATUS:-0}" != 0 ]; then
  exit "$STUB_KERNEL_STATUS"
fi
printf 'config-%s' "$1" >"$2.config"
`

// fakeGuestLicense is the content of the license in the fake checkout.
const fakeGuestLicense = "guest helper license\n"

// imageBuild is one prepared run of build-image.sh in a fake repository that
// has stub go, docker and build-kernel.sh.
type imageBuild struct {
	t      *testing.T
	script string
	dir    string
	out    string
	logs   string
	tmp    string
	env    []string
}

func newImageBuild(t *testing.T) *imageBuild {
	t.Helper()
	return newImageBuildIn(t, "")
}

// newImageBuildIn prepares the fake repository, stubs and output directory
// with the repository and output directory in a directory of the given name
// below the test's temporary directory; an empty name uses the temporary
// directory itself.
func newImageBuildIn(t *testing.T, name string) *imageBuild {
	t.Helper()
	return newImageBuildAt(t, name, "repo")
}

// newImageBuildAt is newImageBuildIn with the name of the fake checkout
// directory chosen by the caller.
func newImageBuildAt(t *testing.T, name, checkout string) *imageBuild {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the image build runs on Linux and macOS hosts")
	}
	for _, tool := range []string{"bash", "mktemp", "cp"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not available: %v", tool, err)
		}
	}
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Skipf("go is not available: %v", err)
	}
	real, err := os.ReadFile("build-image.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := realPath(t, t.TempDir())
	// The stub directory stays outside root because a colon would split PATH.
	root := dir
	if name != "" {
		root = filepath.Join(dir, name)
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	scripts := filepath.Join(root, checkout, "cmds", "ownsand-agent", "images", "linux")
	if err := os.MkdirAll(scripts, 0o755); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(scripts, "build-image.sh")
	if err := os.WriteFile(script, real, 0o755); err != nil {
		t.Fatal(err)
	}
	// build-image.sh stages the license of the guest helper from the checkout.
	if err := os.MkdirAll(filepath.Join(root, checkout, "cmds", "ownsand-guest"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, checkout, "cmds", "ownsand-guest", "LICENSE"), []byte(fakeGuestLicense), 0o644); err != nil {
		t.Fatal(err)
	}
	worker, err := os.ReadFile("build-worker.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scripts, "build-worker.sh"), worker, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scripts, "build-kernel.sh"), []byte(stubKernel), 0o755); err != nil {
		t.Fatal(err)
	}
	lockSource := filepath.Join("publishlock", "main.go")
	helper, err := os.ReadFile(lockSource)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(scripts, "publishlock"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scripts, lockSource), helper, 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "bin")
	logs := filepath.Join(dir, "logs")
	tmp := filepath.Join(dir, "tmp")
	for _, d := range []string{bin, logs, tmp} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"go": stubGo, "docker": withDockerLifecycle(stubDocker)} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &imageBuild{
		t:      t,
		script: script,
		dir:    dir,
		out:    filepath.Join(root, "out"),
		logs:   logs,
		tmp:    tmp,
		env: []string{
			"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"STUB_LOG_DIR=" + logs,
			"STUB_REAL_GO=" + realGo,
			"TMPDIR=" + tmp,
		},
	}
}

func (b *imageBuild) command(arch string, extra ...string) *exec.Cmd {
	cmd := exec.Command("bash", b.script, arch, b.out)
	cmd.Env = append(append(os.Environ(), b.env...), extra...)
	return cmd
}

func (b *imageBuild) run(arch string, extra ...string) (string, error) {
	out, err := b.command(arch, extra...).CombinedOutput()
	return string(out), err
}

const (
	// imageContenderTimeout bounds a competing publisher. A normal contender
	// fails fast on the held lock, so the deadline is far above its runtime and
	// a loaded machine does not trip it, and far below the Go test timeout.
	imageContenderTimeout = 60 * time.Second
	// imageContenderWaitDelay bounds the output drain after a contender exits
	// or is killed while a descendant still holds its output pipes.
	imageContenderWaitDelay = 2 * time.Second
)

// errImageContenderStalled marks a contender that the fixture had to kill
// because it did not finish before its deadline.
var errImageContenderStalled = errors.New("contender did not finish before its deadline")

// runImageContender runs a competing publisher with its own execution
// deadline and output drain bound, independent of the holder. A contender
// that outlives timeout is killed with its process group. The result then
// wraps errImageContenderStalled and the output ends with a fixture
// diagnostic, so the caller can release and reap the holder and report.
func runImageContender(cmd *exec.Cmd, timeout, waitDelay time.Duration) (string, error) {
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.WaitDelay = waitDelay
	procgroup.Set(cmd)
	if err := cmd.Start(); err != nil {
		return "", err
	}
	var stalled atomic.Bool
	timer := time.AfterFunc(timeout, func() {
		stalled.Store(true)
		_ = procgroup.Signal(cmd.Process, syscall.SIGKILL)
	})
	err := cmd.Wait()
	timer.Stop()
	if err != nil && stalled.Load() {
		return out.String() + fmt.Sprintf("\nfixture: contender %v did not finish within %v; killed its process group\n",
			cmd.Args, timeout), fmt.Errorf("%w: %w", errImageContenderStalled, err)
	}
	return out.String(), err
}

// runContender runs a competing build of the same destination with the
// default contender deadline.
func (b *imageBuild) runContender(arch string, extra ...string) (string, error) {
	return runImageContender(b.command(arch, extra...), imageContenderTimeout, imageContenderWaitDelay)
}

// seedGuest puts a file at <output-dir>/ownsand-guest that the build must not
// touch.
func (b *imageBuild) seedGuest(data []byte) {
	b.t.Helper()
	if err := os.MkdirAll(b.out, 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.out, "ownsand-guest"), data, 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *imageBuild) readLog(name string) string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.logs, name))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}

// dockerArgs returns the arguments of the recorded docker call, or nil when
// docker did not run. The stub ends each argument with a NUL byte, so an
// argument that holds a line feed keeps its boundary.
func (b *imageBuild) dockerArgs() []string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.logs, "docker.args"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		b.t.Fatal(err)
	}
	return splitNULArgs(string(data))
}

// splitNULArgs splits a log of NUL-terminated arguments.
func splitNULArgs(log string) []string {
	if log == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(log, "\x00"), "\x00")
}

func TestSplitNULArgsKeepsLineFeedsAndEmptyArguments(t *testing.T) {
	t.Parallel()
	got := splitNULArgs("a\nb\x00\x00--flag\x00")
	want := []string{"a\nb", "", "--flag"}
	if !slices.Equal(got, want) {
		t.Fatalf("splitNULArgs = %q, want %q", got, want)
	}
	if got := splitNULArgs(""); got != nil {
		t.Fatalf("splitNULArgs of an empty log = %q, want nil", got)
	}
}

// requireGuest checks that <output-dir>/ownsand-guest holds want, or does not
// exist when want is nil.
func (b *imageBuild) requireGuest(want []byte) {
	b.t.Helper()
	got, err := os.ReadFile(filepath.Join(b.out, "ownsand-guest"))
	if want == nil {
		if !errors.Is(err, os.ErrNotExist) {
			b.t.Fatalf("the build left an ownsand-guest file behind (read error is nil: %t)", err == nil)
		}
		return
	}
	if err != nil {
		b.t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		b.t.Fatalf("ownsand-guest changed: got %q, want %q", got, want)
	}
}

func imageOutputs(arch string) map[string]string {
	return map[string]string{
		"vmlinux":        "kernel-" + arch,
		"vmlinux.config": "config-" + arch,
		"rootfs.ext4":    "rootfs-" + arch,
	}
}

func (b *imageBuild) seedImage(arch string) {
	b.t.Helper()
	if err := os.MkdirAll(b.out, 0o755); err != nil {
		b.t.Fatal(err)
	}
	for name, data := range imageOutputs(arch) {
		if err := os.WriteFile(filepath.Join(b.out, name), []byte(data), 0o644); err != nil {
			b.t.Fatal(err)
		}
	}
}

// An empty arch means that none of the final image paths should exist.
func (b *imageBuild) requireImage(arch string) {
	b.t.Helper()
	if arch == "" {
		for name := range imageOutputs(arch) {
			if _, err := os.Lstat(filepath.Join(b.out, name)); !errors.Is(err, os.ErrNotExist) {
				b.t.Fatalf("%s: want an absent path, got stat error %v", name, err)
			}
		}
		return
	}
	b.requireImageContents(imageOutputs(arch))
}

func (b *imageBuild) requireImageContents(outputs map[string]string) {
	b.t.Helper()
	for name, want := range outputs {
		path := filepath.Join(b.out, name)
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			b.t.Fatalf("%s: got %q, want %q (read error: %v)", name, got, want, err)
		}
	}
}

// requireNoStage checks that no staging directory is left in the output
// directory and that no scratch is left in TMPDIR.
func (b *imageBuild) requireNoStage() {
	b.t.Helper()
	for _, dir := range []string{b.out, b.tmp} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			b.t.Fatal(err)
		}
		for _, e := range entries {
			if strings.Contains(e.Name(), "stage") {
				b.t.Fatalf("the build left %q in %s", e.Name(), filepath.Base(dir))
			}
		}
	}
}

func TestSuccessfulBuildPreservesAnExistingGuestFile(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			b := newImageBuild(t)
			sentinel := []byte("pre-existing\x00bytes\n")
			b.seedGuest(sentinel)
			if out, err := b.run(arch); err != nil {
				t.Fatalf("build failed: %v\n%s", err, out)
			}
			b.requireGuest(sentinel)
			b.requireNoStage()
			b.requireImage(arch)
			if got := strings.TrimSpace(b.readLog("go.goarch")); got != arch {
				t.Fatalf("go built for %q, want %q", got, arch)
			}
			if got := strings.TrimSpace(b.readLog("kernel.arch")); got != arch {
				t.Fatalf("kernel built for %q, want %q", got, arch)
			}
		})
	}
}

func TestSuccessfulBuildUsesTheRequestedOutputDirectory(t *testing.T) {
	for _, c := range []struct {
		name        string
		outputName  string
		seedSibling bool
	}{
		{"trailing newlines with a sibling", "out\n\n", true},
		{"trailing newlines without a sibling", "out\n\n", false},
		{"interior space", "image output", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newImageBuild(t)
			sibling := *b
			b.out = filepath.Join(b.dir, c.outputName)
			b.seedImage("arm64")
			if c.seedSibling {
				sibling.seedImage("sibling")
			}

			out, err := b.run("amd64")
			if err != nil {
				t.Fatalf("build failed: %v\n%s", err, out)
			}
			b.requireImage("amd64")
			b.requireRegularLock()
			b.requireNoStage()
			guestStage := strings.TrimSuffix(b.readLog("stage.path"), "\n")
			if got := filepath.Dir(filepath.Dir(guestStage)); got != b.out {
				t.Fatalf("stage parent: got %q, want %q", got, b.out)
			}
			want := "wrote " + b.out + "/vmlinux, " + b.out + "/vmlinux.config and " + b.out + "/rootfs.ext4\n"
			if out != want {
				t.Fatalf("success message: got %q, want %q", out, want)
			}
			if c.seedSibling {
				sibling.requireImage("sibling")
				entries, err := os.ReadDir(sibling.out)
				if err != nil || len(entries) != len(imageOutputs("sibling")) {
					t.Fatalf("unexpected sibling entries: %v (read error: %v)", entries, err)
				}
			} else if _, err := os.Lstat(sibling.out); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("want the sibling directory to stay absent, got stat error %v", err)
			}
		})
	}
}

func TestSuccessfulBuildResolvesRelativeOutputDirectory(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		argument string
		target   string
		oldpwd   bool
	}{
		{"symlink before parent", "link/../out", "physical/out", false},
		{"dash with OLDPWD unset", "-", "-", false},
		{"dash with OLDPWD set", "-", "-", true},
		{"hyphen prefix", "-output", "-output", false},
		{"ordinary relative path", "out", "out", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newImageBuild(t)
			unrelated := *b
			unrelated.out = filepath.Join(b.dir, "elsewhere")
			if c.argument == "link/../out" {
				child := filepath.Join(b.dir, "physical", "child")
				if err := os.MkdirAll(child, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(child, filepath.Join(b.dir, "link")); err != nil {
					t.Fatal(err)
				}
				unrelated.out = b.out
			}
			unrelated.seedImage("sentinel")
			searchDir := t.TempDir()
			if err := os.Mkdir(filepath.Join(searchDir, "out"), 0o755); err != nil {
				t.Fatal(err)
			}

			cmd := b.command("amd64", "CDPATH="+searchDir)
			cmd.Dir = b.dir
			cmd.Args[len(cmd.Args)-1] = c.argument
			cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
				return strings.HasPrefix(entry, "OLDPWD=")
			})
			if c.oldpwd {
				cmd.Env = append(cmd.Env, "OLDPWD="+unrelated.out)
			}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("build failed: %v\n%s", err, out)
			}

			b.out = filepath.Join(b.dir, c.target)
			b.requireImage("amd64")
			b.requireRegularLock()
			b.requireNoStage()
			guestStage := strings.TrimSuffix(b.readLog("stage.path"), "\n")
			if got, want := filepath.Dir(filepath.Dir(guestStage)), realPath(t, b.out); got != want {
				t.Fatalf("stage parent: got %q, want %q", got, want)
			}
			unrelated.requireImage("sentinel")
			entries, err := os.ReadDir(unrelated.out)
			if err != nil || len(entries) != len(imageOutputs("sentinel")) {
				t.Fatalf("unexpected entries in unrelated directory: %v (read error: %v)", entries, err)
			}
		})
	}
}

func TestSuccessfulBuildLeavesNoGuestFileWhenThereWasNone(t *testing.T) {
	b := newImageBuild(t)
	if out, err := b.run("amd64"); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	b.requireGuest(nil)
	b.requireNoStage()
}

func TestRootfsContainerReadsTheGuestFromAReadOnlyStage(t *testing.T) {
	b := newImageBuild(t)
	b.seedGuest([]byte("pre-existing"))
	if out, err := b.run("arm64"); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	args := b.dockerArgs()
	if got := containerEnvValues(args, "GOARCH"); !slices.Equal(got, []string{"arm64"}) {
		t.Fatalf("docker run received the guest architecture environment %q, want exactly [arm64]:\n%s",
			got, strings.Join(args, "\n"))
	}
	guestEnv := rootfsScriptHasGuestBinary(args)
	stage := mountAt(t, args, "/stage")
	outMount := mountAt(t, args, "/out")
	scripts := mountAt(t, args, "/scripts")
	if !stage.readOnly || outMount.readOnly || !scripts.readOnly || !guestEnv {
		t.Fatalf("docker run arguments: stage %+v, output %+v, scripts %+v, guest from /stage %t\n%s",
			stage, outMount, scripts, guestEnv, strings.Join(args, "\n"))
	}
	if got := b.readLog("staged.bin"); got != "built" {
		t.Fatalf("the container saw the guest helper %q, want the freshly built one", got)
	}
	stagePath := strings.TrimSpace(b.readLog("stage.path"))
	if filepath.Dir(stagePath) == stagePath || stagePath == b.out || filepath.Base(stagePath) == "ownsand-guest" {
		t.Fatalf("the stage directory %q is not a dedicated directory", stagePath)
	}
}

// imageIndex returns the index of the image argument of a recorded docker run,
// which is the argument before the "bash -euo pipefail -c" command, or -1.
func imageIndex(args []string) int {
	for i := 1; i+3 < len(args); i++ {
		if args[i] == "bash" && args[i+1] == "-euo" && args[i+2] == "pipefail" && args[i+3] == "-c" {
			return i - 1
		}
	}
	return -1
}

// containerEnvValues returns the values that docker run sets for the
// environment variable name through "-e name=value" or "--env name=value"
// before the image. A value that follows another option, such as --label,
// does not count.
func containerEnvValues(args []string, name string) []string {
	var values []string
	image := imageIndex(args)
	for i := 0; i+1 < image; i++ {
		if args[i] != "-e" && args[i] != "--env" {
			continue
		}
		if value, ok := strings.CutPrefix(args[i+1], name+"="); ok {
			values = append(values, value)
		}
	}
	return values
}

// rootfsScriptHasGuestBinary reports whether the shell script that docker runs
// sets GUEST_BINARY=/stage/ownsand-guest, as an exact token, on the logical
// line that invokes build-rootfs.sh. A backslash-newline continues a line.
func rootfsScriptHasGuestBinary(args []string) bool {
	if len(args) == 0 {
		return false
	}
	script := strings.ReplaceAll(args[len(args)-1], "\\\n", " ")
	for _, line := range strings.Split(script, "\n") {
		fields := strings.Fields(line)
		if slices.ContainsFunc(fields, func(f string) bool { return strings.HasSuffix(f, "/build-rootfs.sh") }) &&
			slices.Contains(fields, "GUEST_BINARY=/stage/ownsand-guest") {
			return true
		}
	}
	return false
}

func TestContainerEnvValuesPairsTheOptionWithItsValue(t *testing.T) {
	t.Parallel()
	image := []string{"debian", "bash", "-euo", "pipefail", "-c", "script"}
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"short option", append([]string{"run", "-e", "GOARCH=arm64"}, image...), []string{"arm64"}},
		{"long option", append([]string{"run", "--env", "GOARCH=arm64"}, image...), []string{"arm64"}},
		{"label", append([]string{"run", "--label", "GOARCH=arm64"}, image...), nil},
		{"missing", append([]string{"run", "-e", "SIZE_MIB=1"}, image...), nil},
		{"other architecture", append([]string{"run", "-e", "GOARCH=amd64"}, image...), []string{"amd64"}},
		{"after the image", []string{"run", "debian", "bash", "-euo", "pipefail", "-c", "-e", "GOARCH=arm64"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := containerEnvValues(tc.args, "GOARCH"); !slices.Equal(got, tc.want) {
				t.Fatalf("containerEnvValues = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRootfsScriptHasGuestBinaryChecksTheInvocationLine(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		script string
		want   bool
	}{
		{"continued invocation", "GUEST_BINARY=/stage/ownsand-guest BUSYBOX=/bin/busybox \\\n  /work/build-rootfs.sh /out", true},
		{"same line", "GUEST_BINARY=/stage/ownsand-guest /work/build-rootfs.sh /out", true},
		{"missing", "BUSYBOX=/bin/busybox \\\n  /work/build-rootfs.sh /out", false},
		{"suffixed", "GUEST_BINARY=/stage/ownsand-guest.bad \\\n  /work/build-rootfs.sh /out", false},
		{"moved off the invocation", "GUEST_BINARY=/stage/ownsand-guest\n/work/build-rootfs.sh /out", false},
		{"in a comment only", "# GUEST_BINARY=/stage/ownsand-guest\n/work/build-rootfs.sh /out", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := rootfsScriptHasGuestBinary([]string{"debian", "bash", "-euo", "pipefail", "-c", tc.script}); got != tc.want {
				t.Fatalf("rootfsScriptHasGuestBinary = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestRootfsContainerReceivesTheGuestLicense(t *testing.T) {
	b := newImageBuild(t)
	if out, err := b.run("amd64"); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	args := b.dockerArgs()
	var licenseEnv bool
	for _, arg := range args {
		if strings.Contains(arg, "GUEST_LICENSE=/stage/LICENSE") {
			licenseEnv = true
		}
	}
	if !licenseEnv {
		t.Fatalf("docker run did not name the staged license:\n%s", strings.Join(args, "\n"))
	}
	if got := b.readLog("staged.license"); got != fakeGuestLicense {
		t.Fatalf("the container saw the license %q, want %q", got, fakeGuestLicense)
	}
}

func TestBuildKeepsTheStageOfAnotherRun(t *testing.T) {
	b := newImageBuild(t)
	// A build that runs at once in the same output directory owns a stage
	// directory of its own; this build must neither reuse nor remove it.
	other := filepath.Join(b.out, ".ownsand-image-stage.other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "ownsand-guest"), []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := b.run("amd64"); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(other, "ownsand-guest"))
	if err != nil || string(got) != "other" {
		t.Fatalf("the stage of the other run: got %q (read error is nil: %t)", got, err == nil)
	}
	if got := b.readLog("staged.bin"); got != "built" {
		t.Fatalf("the container saw %q, want the freshly built guest helper", got)
	}
	if stagePath := strings.TrimSpace(b.readLog("stage.path")); filepath.Dir(stagePath) == other {
		t.Fatal("the build reused the stage directory of another run")
	}
}

func TestFailedStepsPreserveThePreviousOutputs(t *testing.T) {
	cases := []struct {
		name          string
		env           string
		status        int
		kernelStarted bool
	}{
		{"go build", "STUB_GO_STATUS=7", 7, false},
		{"root file system container", "STUB_DOCKER_STATUS=23", 23, false},
		{"kernel build", "STUB_KERNEL_STATUS=9", 9, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newImageBuild(t)
			sentinel := []byte("pre-existing\x00bytes\n")
			b.seedGuest(sentinel)
			b.seedImage("amd64")
			out, err := b.run("arm64", c.env)
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("the build did not fail with an exit status: %v\n%s", err, out)
			}
			if exit.ExitCode() != c.status {
				t.Fatalf("exit status %d, want %d\n%s", exit.ExitCode(), c.status, out)
			}
			if strings.Contains(out, "wrote ") {
				t.Fatalf("the failed build reported success:\n%s", out)
			}
			if !c.kernelStarted {
				if _, err := os.Stat(filepath.Join(b.logs, "kernel.arch")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("want no kernel build record, got stat error %v", err)
				}
			}
			b.requireGuest(sentinel)
			b.requireImage("amd64")
			b.requireNoStage()
		})
	}
}

// installRootfsBuilder makes the container of the fixture run the real
// build-rootfs.sh, with stub tools that describe amd64 executables.
func (b *imageBuild) installRootfsBuilder() {
	b.t.Helper()
	if _, err := exec.LookPath("truncate"); err != nil {
		b.t.Skipf("truncate is not available: %v", err)
	}
	rootfs, err := os.ReadFile("build-rootfs.sh")
	if err != nil {
		b.t.Fatal(err)
	}
	script := filepath.Join(filepath.Dir(b.script), "build-rootfs.sh")
	if err := os.WriteFile(script, rootfs, 0o755); err != nil {
		b.t.Fatal(err)
	}
	bin := filepath.Join(b.dir, "bin")
	for name, body := range map[string]string{"busybox": stubBusybox, "file": stubFile, "mkfs.ext4": stubMkfs} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			b.t.Fatal(err)
		}
	}
	b.env = append(b.env,
		"STUB_ROOTFS_SCRIPT="+script,
		"STUB_BUSYBOX="+filepath.Join(bin, "busybox"),
		"STUB_APPLETS=sh",
	)
}

func (b *imageBuild) installKernelBuilder() {
	b.t.Helper()
	kernel, err := os.ReadFile("build-kernel.sh")
	if err != nil {
		b.t.Fatal(err)
	}
	for path, contents := range map[string][]byte{
		filepath.Join(filepath.Dir(b.script), "build-kernel.sh"): kernel,
		filepath.Join(b.logs, "kernel-docker"):                   []byte(stubKernelDocker),
	} {
		if err := os.WriteFile(path, contents, 0o755); err != nil {
			b.t.Fatal(err)
		}
	}
}

func TestSuccessfulBuildWithKernelPublicationInPrivateStage(t *testing.T) {
	b := newImageBuild(t)
	b.installKernelBuilder()
	b.seedImage("amd64")
	if out, err := b.run("arm64", "OWNSAND_KERNEL_CACHE="+filepath.Join(b.tmp, "cache")); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	for name, want := range map[string]string{
		"vmlinux": "kernel", "vmlinux.config": "config", "rootfs.ext4": "rootfs-arm64",
	} {
		got, err := os.ReadFile(filepath.Join(b.out, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v, want %q", name, got, err, want)
		}
	}
	b.requireRegularLock()
	b.requireNoStage()
}

// stubPauseConfigMove replaces mv. While $STUB_PAUSE_CONFIG is yes, the
// publication of the kernel config into $STUB_FINAL_DIR reports ready, waits
// for "go" on stdin and then fails when $STUB_FAIL_CONFIG is yes.
const stubPauseConfigMove = `#!/usr/bin/env bash
if [[ "$3" == */out/vmlinux.config && "$4" -ef "$STUB_FINAL_DIR" && "${STUB_PAUSE_CONFIG:-}" == yes ]]; then
  printf 'ready\n'
  read -r release && [ "$release" = go ] || exit 89
  if [ "${STUB_FAIL_CONFIG:-}" = yes ]; then
    exit 87
  fi
fi
exec "$STUB_REAL_MV" "$@"
`

func TestFullAndStandaloneKernelPublicationsShareLock(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name             string
		standaloneHolds  bool
		failConfigRename bool
	}{
		{name: "full image publishes"},
		{name: "full image rolls back", failConfigRename: true},
		{name: "standalone kernel publishes", standaloneHolds: true},
		{name: "standalone kernel rolls back", standaloneHolds: true, failConfigRename: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := newImageBuild(t)
			b.installKernelBuilder()
			b.seedImage("amd64")

			// Invoke both builders through a symlink to the shared directory.
			lock := filepath.Join(realPath(t, b.out), kernelLockName)
			logicalDir := filepath.Join(b.dir, "linked-output")
			if err := os.Symlink(b.out, logicalDir); err != nil {
				t.Fatal(err)
			}
			b.out = logicalDir

			realMV, err := exec.LookPath("mv")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(b.dir, "bin", "mv"), []byte(stubPauseConfigMove), 0o755); err != nil {
				t.Fatal(err)
			}
			b.env = append(b.env, "STUB_REAL_MV="+realMV, "STUB_FINAL_DIR="+b.out,
				"OWNSAND_KERNEL_CACHE="+filepath.Join(b.tmp, "cache"))
			full := b.command("arm64", "STUB_KERNEL_GENERATION=-full")
			standalone := exec.Command("bash", filepath.Join(filepath.Dir(b.script), "build-kernel.sh"),
				"amd64", filepath.Join(b.out, "vmlinux"))
			standalone.Env = append(append(os.Environ(), b.env...), "STUB_KERNEL_GENERATION=-standalone")

			holder, contender := full, standalone
			holderGeneration := "full"
			if tc.standaloneHolds {
				holder, contender = standalone, full
				holderGeneration = "standalone"
			}
			holder.Env = append(holder.Env, "STUB_PAUSE_CONFIG=yes")
			if tc.failConfigRename {
				holder.Env = append(holder.Env, "STUB_FAIL_CONFIG=yes")
			}
			logPath := filepath.Join(b.logs, "publisher.log")
			release, _ := startPublicationMutator(t, holder, logPath)
			intermediate := imageOutputs("amd64")
			intermediate["vmlinux"] = "kernel-" + holderGeneration
			b.requireImageContents(intermediate)

			out, err := runImageContender(contender, imageContenderTimeout, imageContenderWaitDelay)
			if err == nil || !strings.Contains(out, lock+": another publisher holds the lock") {
				t.Fatalf("want contention while the config rename is paused, got %v\n%s", err, out)
			}
			b.requireImageContents(intermediate)

			if _, err := io.WriteString(release, "go\n"); err != nil {
				t.Fatal(err)
			}
			err = holder.Wait()
			if tc.failConfigRename {
				if err == nil {
					t.Fatal("the publisher succeeded after the config rename failed")
				}
				b.requireImage("amd64")
			} else {
				if err != nil {
					t.Fatalf("publisher failed: %v\n%s", err, b.readLog("publisher.log"))
				}
				final := imageOutputs("amd64")
				final["vmlinux"] = "kernel-" + holderGeneration
				final["vmlinux.config"] = "config-" + holderGeneration
				if !tc.standaloneHolds {
					final["rootfs.ext4"] = "rootfs-arm64"
				}
				b.requireImageContents(final)
			}
			b.requireNoStage()
		})
	}
}

// TestStalledPublicationContenderIsBounded stalls a contender through the
// command seam while a holder owns the lock. The contender must end at its own
// deadline with a fixture diagnostic and a bounded output drain, and the
// holder must then release, publish and be reaped.
func TestStalledPublicationContenderIsBounded(t *testing.T) {
	b := newImageBuild(t)
	b.installKernelBuilder()
	b.seedImage("amd64")
	realMV, err := exec.LookPath("mv")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.dir, "bin", "mv"), []byte(stubPauseConfigMove), 0o755); err != nil {
		t.Fatal(err)
	}
	b.env = append(b.env, "STUB_REAL_MV="+realMV, "STUB_FINAL_DIR="+b.out,
		"OWNSAND_KERNEL_CACHE="+filepath.Join(b.tmp, "cache"))
	holder := b.command("arm64", "STUB_KERNEL_GENERATION=-full", "STUB_PAUSE_CONFIG=yes")
	release, _ := startPublicationMutator(t, holder, filepath.Join(b.logs, "publisher.log"))

	// The stalled stub go leaves a background sleep that holds the contender's
	// output pipes outside the killed process group.
	stalledPID := filepath.Join(b.logs, "stalled.pid")
	t.Cleanup(func() {
		if data, err := os.ReadFile(stalledPID); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 1 {
				// os.Process.Kill is portable: syscall.Kill does not exist on Windows.
				if proc, err := os.FindProcess(pid); err == nil {
					_ = proc.Kill()
					_ = proc.Release()
				}
			}
		}
	})
	const timeout, waitDelay = 500 * time.Millisecond, 500 * time.Millisecond
	contender := b.command("arm64", "STUB_KERNEL_GENERATION=-full", "STUB_STALL_GUEST=yes")
	started := time.Now()
	out, err := runImageContender(contender, timeout, waitDelay)
	elapsed := time.Since(started)

	if !errors.Is(err, errImageContenderStalled) {
		t.Fatalf("want a stalled contender error, got %v\n%s", err, out)
	}
	if !strings.Contains(out, "fixture: contender") || !strings.Contains(out, "did not finish within "+timeout.String()) {
		t.Fatalf("want a fixture diagnostic, got:\n%s", out)
	}
	if limit := timeout + waitDelay + 10*time.Second; elapsed > limit {
		t.Fatalf("stalled contender took %v, want at most %v", elapsed, limit)
	}
	if contender.ProcessState == nil {
		t.Fatal("the stalled contender was not reaped")
	}
	if _, err := os.Stat(stalledPID); err != nil {
		t.Fatalf("the contender never reached the stall: %v\n%s", err, out)
	}

	// The holder is still paused with the lock. Release and reap it.
	if _, err := io.WriteString(release, "go\n"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- holder.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("holder failed after release: %v\n%s", err, b.readLog("publisher.log"))
		}
	case <-time.After(30 * time.Second):
		_ = holder.Process.Kill()
		<-done
		t.Fatalf("holder did not exit after release\n%s", b.readLog("publisher.log"))
	}
	final := imageOutputs("amd64")
	final["vmlinux"] = "kernel-full"
	final["vmlinux.config"] = "config-full"
	final["rootfs.ext4"] = "rootfs-arm64"
	b.requireImageContents(final)
	// The holder removed its stage. SIGKILL gives the contender no chance to
	// remove its own, so exactly that one stage remains.
	if stages := pathsWithPrefix(t, b.out, ".ownsand-image-stage."); len(stages) != 1 {
		t.Fatalf("want only the killed contender's stage, got %v", stages)
	}
}

func TestFailedStepsRejectKernelChecksumFailure(t *testing.T) {
	b := newImageBuild(t)
	b.installKernelBuilder()
	b.seedImage("amd64")
	if err := os.WriteFile(filepath.Join(b.dir, "bin", "shasum"), []byte(stubFailedShasum), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := b.run("arm64", "OWNSAND_KERNEL_CACHE="+filepath.Join(b.tmp, "cache"))
	if err == nil || !strings.Contains(out, "could not compute SHA-256") || strings.Contains(out, "wrote ") {
		t.Fatalf("want a checksum failure with no success message, got %v\n%s", err, out)
	}
	b.requireImage("amd64")
	b.requireNoStage()
}

// A failure after the nested root file system build must not leave a nested
// success line in the output, and the failing status must reach the caller.
func TestFailureAfterRootfsBuildPrintsNoSuccessLine(t *testing.T) {
	cases := []struct {
		name        string
		env         string
		lockSymlink bool
		status      int
	}{
		{"kernel build", "STUB_KERNEL_BUILD_STATUS=23", false, 23},
		{"publication", "", true, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newImageBuild(t)
			b.installRootfsBuilder()
			b.installKernelBuilder()
			b.seedImage("arm64")
			if c.lockSymlink {
				if err := os.Symlink("vmlinux", b.lockPath()); err != nil {
					t.Fatal(err)
				}
			}
			out, err := b.run("amd64", "OWNSAND_KERNEL_CACHE="+filepath.Join(b.tmp, "cache"), c.env)
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != c.status {
				t.Fatalf("want exit status %d, got %v\n%s", c.status, err, out)
			}
			if strings.Contains(out, "wrote ") {
				t.Fatalf("the failed build reported success:\n%s", out)
			}
			if want := "image publication lock path is not a regular file: " + b.lockPath(); c.lockSymlink && !strings.Contains(out, want) {
				t.Fatalf("want the publication failure, got:\n%s", out)
			}
			b.requireImage("arm64")
			b.requireNoStage()
		})
	}
}

// The successful full build prints one summary after publication: the nested
// root file system and kernel builders stay quiet.
func TestSuccessfulFullBuildPrintsOnlyThePublicationSummary(t *testing.T) {
	b := newImageBuild(t)
	b.installRootfsBuilder()
	b.installKernelBuilder()
	b.seedImage("arm64")
	cmd := b.command("amd64", "OWNSAND_KERNEL_CACHE="+filepath.Join(b.tmp, "cache"))
	var stdout strings.Builder
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, stdout.String())
	}
	want := "wrote " + b.out + "/vmlinux, " + b.out + "/vmlinux.config and " + b.out + "/rootfs.ext4\n"
	if stdout.String() != want {
		t.Fatalf("standard output = %q, want only %q", stdout.String(), want)
	}
	if got, err := os.ReadFile(filepath.Join(b.out, "rootfs.ext4")); err != nil || string(got) != "rootfs-amd64" {
		t.Fatalf("rootfs.ext4 = %q, %v", got, err)
	}
}

func TestFailedFirstBuildLeavesNoOutputs(t *testing.T) {
	for _, env := range []string{"STUB_GO_STATUS=7", "STUB_DOCKER_STATUS=23", "STUB_KERNEL_STATUS=9"} {
		t.Run(env, func(t *testing.T) {
			b := newImageBuild(t)
			if _, err := b.run("arm64", env); err == nil {
				t.Fatal("the build succeeded, want a failure")
			}
			b.requireGuest(nil)
			b.requireImage("")
			b.requireNoStage()
		})
	}
}

func TestPublicationFailureRollsBackAndAllowsRetry(t *testing.T) {
	realMV, err := exec.LookPath("mv")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name         string
		arch         string
		outputSuffix string
	}{
		{"first build", "", ""},
		{"rebuild", "amd64", ""},
		{"rebuild with trailing newlines", "amd64", "\n\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newImageBuild(t)
			b.out += c.outputSuffix
			sentinel := []byte("unrelated")
			b.seedGuest(sentinel)
			if c.arch != "" {
				b.seedImage(c.arch)
			}
			stubPath := filepath.Join(b.dir, "bin", "mv")
			const fault = `#!/usr/bin/env bash
if [[ "$3" == */out/vmlinux.config ]]; then
  # Confirm the first rename completed before failing the second.
  if [ "$(cat "${4%/}/vmlinux")" != kernel-arm64 ]; then
    exit 86
  fi
  exit 87
fi
exec "$STUB_REAL_MV" "$@"
`
			if err := os.WriteFile(stubPath, []byte(fault), 0o755); err != nil {
				t.Fatal(err)
			}
			out, err := b.run("arm64", "STUB_REAL_MV="+realMV)
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 87 {
				t.Fatalf("want the second rename to fail with exit 87, got %v\n%s", err, out)
			}
			b.requireImage(c.arch)
			b.requireGuest(sentinel)
			b.requireNoStage()

			if err := os.Remove(stubPath); err != nil {
				t.Fatal(err)
			}
			if out, err := b.run("arm64"); err != nil {
				t.Fatalf("retry failed: %v\n%s", err, out)
			}
			b.requireImage("arm64")
			b.requireGuest(sentinel)
			b.requireNoStage()
		})
	}
}

func TestPublicationRejectsADirectoryAtAnOutputPath(t *testing.T) {
	b := newImageBuild(t)
	config := filepath.Join(b.out, "vmlinux.config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := b.run("arm64"); err == nil || !strings.Contains(out, "output path is a directory: "+config) {
		t.Fatalf("want an output directory error, got %v\n%s", err, out)
	}
	b.requireNoStage()
	b.requireRegularLock()
	entries, err := os.ReadDir(config)
	if err != nil || len(entries) != 0 {
		t.Fatalf("want the existing directory to stay empty, got %v (read error: %v)", entries, err)
	}
}

func (b *imageBuild) lockPath() string {
	return filepath.Join(b.out, kernelLockName)
}

func (b *imageBuild) requireRegularLock() os.FileInfo {
	b.t.Helper()
	info, err := os.Lstat(b.lockPath())
	if err != nil {
		b.t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		b.t.Fatalf("expected a regular lock file, got %v", info.Mode())
	}
	return info
}

func pathsWithPrefix(t *testing.T, dir, prefix string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	return paths
}

// errMarkerTimeout marks a PID marker that did not appear before its deadline.
var errMarkerTimeout = errors.New("the PID marker did not appear")

// waitForMarkerPID waits up to timeout for a stub to record its PID in path
// and returns that process. The marker counts only once it ends with a line
// feed, so a partial write is never read. A read error other than a missing
// file ends the wait at once.
func waitForMarkerPID(path string, timeout time.Duration) (*os.Process, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err == nil && len(data) > 0 && data[len(data)-1] == '\n' {
				return os.FindProcess(pid)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil, fmt.Errorf("%w within %v: %s", errMarkerTimeout, timeout, path)
}

// pausedBackupCopy replaces cp with a stub that records its PID and then waits
// for a gate file instead of copying the first backup. The wait ends by
// itself after a minute so a leaked stub cannot live on. The stub fails when
// it ends, so a wrapper that is still in the copy stops.
const pausedBackupCopy = `#!/usr/bin/env bash
if [[ -n "${STUB_PAUSE_BACKUP:-}" && "$3" == */vmlinux && "$4" == */previous/vmlinux ]]; then
  printf '%s\n' "$$" > "$STUB_PAUSE_BACKUP"
  n=0
  while [ ! -e "$STUB_PAUSE_GATE" ] && [ "$n" -lt 1200 ]; do
    sleep 0.05
    n=$((n + 1))
  done
  exit 99
fi
exec "$STUB_REAL_CP" "$@"
`

// blockedHelperBuild replaces go with a shim that holds the build of the
// publication lock helper at a gate and delegates everything else to the
// default stub in $STUB_BASE_GO. The helper build runs as a worker in its own
// process group, and $$ is the PID of that worker.
const blockedHelperBuild = `#!/usr/bin/env bash
if [[ -n "${STUB_BLOCK_HELPER:-}" && "${@: -1}" == */publishlock/main.go ]]; then
  printf '%s\n' "$$" > "$STUB_BLOCK_HELPER"
  n=0
  while [ ! -e "$STUB_BLOCK_HELPER_GATE" ] && [ "$n" -lt 1200 ]; do
    sleep 0.05
    n=$((n + 1))
  done
  exit 98
fi
exec "$STUB_BASE_GO" "$@"
`

// pausedPublisher is a publisher whose backup copy or helper build the test
// holds at a gate. Its teardown before readiness opens the gates, stops the
// wrapper through its own traps and joins it.
type pausedPublisher struct {
	cmd     *exec.Cmd
	fixture *imageFixtureProcess
	// backupPID and helperPID are the markers that the stubs write.
	backupPID, helperPID string
	// helperWorker is the PID of the helper build worker once the test has seen it.
	helperWorker atomic.Int64
}

// startPausedPublisher starts the image build with the backup copy paused and,
// when blockHelper is set, the helper build held before the backup copy.
func startPausedPublisher(t *testing.T, b *imageBuild, blockHelper bool) *pausedPublisher {
	t.Helper()
	realCP, err := exec.LookPath("cp")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.dir, "bin", "cp"), []byte(pausedBackupCopy), 0o755); err != nil {
		t.Fatal(err)
	}
	p := &pausedPublisher{
		backupPID: filepath.Join(b.logs, "backup.pid"),
		helperPID: filepath.Join(b.logs, "helper.pid"),
	}
	backupGate := filepath.Join(b.logs, "backup.gate")
	helperGate := filepath.Join(b.logs, "helper.gate")
	env := []string{"STUB_PAUSE_BACKUP=" + p.backupPID, "STUB_PAUSE_GATE=" + backupGate, "STUB_REAL_CP=" + realCP}
	if blockHelper {
		base := filepath.Join(b.dir, "go-base")
		if err := os.WriteFile(base, []byte(stubGo), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(b.dir, "bin", "go"), []byte(blockedHelperBuild), 0o755); err != nil {
			t.Fatal(err)
		}
		env = append(env, "STUB_BASE_GO="+base, "STUB_BLOCK_HELPER="+p.helperPID, "STUB_BLOCK_HELPER_GATE="+helperGate)
	}
	log, err := os.Create(filepath.Join(b.logs, "publisher.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	p.cmd = b.command("arm64", env...)
	p.cmd.Stdout, p.cmd.Stderr = log, log
	p.fixture = startImageFixtureProcessWithTeardown(t, p.cmd, &preReadinessTeardown{
		release: func() {
			for _, gate := range []string{backupGate, helperGate} {
				if err := os.WriteFile(gate, nil, 0o600); err != nil {
					t.Errorf("could not open the gate %s: %v", gate, err)
				}
			}
		},
		workers: func() []int {
			if pid := p.helperWorker.Load(); pid > 0 {
				return []int{int(pid)}
			}
			return nil
		},
	})
	return p
}

func TestPublicationLockReleasesAfterPublisherIsKilled(t *testing.T) {
	b := newImageBuild(t)
	b.seedImage("amd64")
	realCP, err := exec.LookPath("cp")
	if err != nil {
		t.Fatal(err)
	}
	holder := startPausedPublisher(t, b, false)
	fixture := holder.fixture

	child, err := waitForMarkerPID(holder.backupPID, 15*time.Second)
	if err != nil {
		t.Fatalf("publisher did not reach the first backup copy: %v\n%s", err, b.readLog("publisher.log"))
	}
	fixture.ready = true
	t.Cleanup(func() {
		_ = child.Kill()
		_ = child.Release()
	})
	lock := b.requireRegularLock()
	holderStage := filepath.Dir(b.readLog("stage.path"))

	if out, err := b.runContender("arm64", "STUB_REAL_CP="+realCP); err == nil ||
		!strings.Contains(out, b.lockPath()+": another publisher holds the lock") {
		t.Fatalf("want a publication lock contention error, got %v\n%s", err, out)
	}
	b.requireImage("amd64")
	stages := pathsWithPrefix(t, b.out, ".ownsand-image-stage.")
	if !slices.Equal(stages, []string{holderStage}) {
		t.Fatalf("want only the holder's stage, got %v", stages)
	}

	other := *b
	other.out = filepath.Join(b.dir, "independent-output")
	if out, err := other.run("arm64", "STUB_REAL_CP="+realCP); err != nil {
		t.Fatalf("an independent destination could not publish: %v\n%s", err, out)
	}
	other.requireImage("arm64")
	other.requireNoStage()

	if err := holder.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-fixture.done
	if fixture.waitErr == nil {
		t.Fatal("the killed publisher reported success")
	}
	b.requireImage("amd64")
	// Leave the paused copy alive during the retry to check descriptor inheritance.
	if out, err := b.run("arm64", "STUB_REAL_CP="+realCP); err != nil {
		t.Fatalf("retry failed while the old copy was still paused: %v\n%s", err, out)
	}
	b.requireImage("arm64")
	if !os.SameFile(lock, b.requireRegularLock()) {
		t.Fatal("the retry replaced the persistent lock file")
	}
	stages = pathsWithPrefix(t, b.out, ".ownsand-image-stage.")
	if !slices.Equal(stages, []string{holderStage}) {
		t.Fatalf("want only the killed publisher's stage, got %v", stages)
	}
}

// requireWrapperStoppedByTraps checks that the wrapper left through its own
// signal and exit traps, not through SIGKILL.
func requireWrapperStoppedByTraps(t *testing.T, fixture *imageFixtureProcess) {
	t.Helper()
	select {
	case <-fixture.done:
	default:
		t.Fatal("the teardown did not join the wrapper")
	}
	var exit *exec.ExitError
	if !errors.As(fixture.waitErr, &exit) {
		t.Fatalf("wrapper exit = %v, want a failure status", fixture.waitErr)
	}
	if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		t.Fatalf("wrapper was killed by %v, want an exit through its traps", status.Signal())
	}
}

func TestPublicationTeardownStopsHelperBuildBeforeReadiness(t *testing.T) {
	b := newImageBuild(t)
	b.seedImage("amd64")
	var publisher *pausedPublisher
	var worker *os.Process
	// The subtest's cleanup runs the teardown while the checkout of the
	// parent test still exists, as the teardown of a real failure does.
	if !t.Run("setup", func(t *testing.T) {
		publisher = startPausedPublisher(t, b, true)
		var err error
		worker, err = waitForMarkerPID(publisher.helperPID, 15*time.Second)
		if err != nil {
			t.Fatalf("publisher did not reach the helper build: %v\n%s", err, b.readLog("publisher.log"))
		}
		publisher.helperWorker.Store(int64(worker.Pid))
		if err := worker.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("the helper build stopped before setup failed: %v", err)
		}
		// The backup copy follows the helper build, so the readiness marker
		// cannot appear: this is the setup failure that the test reports.
		if _, err := waitForMarkerPID(publisher.backupPID, 100*time.Millisecond); !errors.Is(err, errMarkerTimeout) {
			t.Fatalf("readiness check returned %v, want a timeout", err)
		}
	}) {
		return
	}

	requireWrapperStoppedByTraps(t, publisher.fixture)
	if !waitForProcessExit(worker.Pid, 5*time.Second) {
		t.Fatalf("helper build worker %d outlived the teardown", worker.Pid)
	}
	b.requireImage("amd64")
	b.requireNoStage()
}

func TestPublicationTeardownReleasesBackupCopyBeforeReadiness(t *testing.T) {
	b := newImageBuild(t)
	b.seedImage("amd64")
	var publisher *pausedPublisher
	var copyStub *os.Process
	if !t.Run("setup", func(t *testing.T) {
		publisher = startPausedPublisher(t, b, false)
		var err error
		copyStub, err = waitForMarkerPID(publisher.backupPID, 15*time.Second)
		if err != nil {
			t.Fatalf("publisher did not reach the first backup copy: %v\n%s", err, b.readLog("publisher.log"))
		}
		if err := copyStub.Signal(syscall.Signal(0)); err != nil {
			t.Fatalf("the backup copy stopped before setup failed: %v", err)
		}
		// Reading a directory as the marker fails after the copy has started
		// and before the test could use its PID.
		if _, err := waitForMarkerPID(t.TempDir(), time.Second); err == nil || errors.Is(err, errMarkerTimeout) {
			t.Fatalf("readiness check returned %v, want a marker read error", err)
		}
	}) {
		return
	}

	requireWrapperStoppedByTraps(t, publisher.fixture)
	if !waitForProcessExit(copyStub.Pid, 5*time.Second) {
		t.Fatalf("backup copy %d outlived the teardown", copyStub.Pid)
	}
	b.requireImage("amd64")
	b.requireNoStage()
}

func TestPublicationLockOutlivesWrapperDuringMutation(t *testing.T) {
	for _, operation := range []string{"publish", "restore", "remove"} {
		t.Run(operation, func(t *testing.T) {
			b := newImageBuild(t)
			initial := "amd64"
			if operation == "remove" {
				initial = ""
			} else {
				b.seedImage(initial)
			}
			const mutator = `#!/usr/bin/env bash
case "${STUB_PAUSE_MUTATOR:-}:${0##*/}:$3" in
  publish:mv:*/out/vmlinux|restore:mv:*/previous/vmlinux|remove:rm:*/vmlinux)
    printf 'ready\n'
    read -r release && [ "$release" = go ] || exit 89
    ;;
  restore:mv:*/out/vmlinux.config|remove:mv:*/out/vmlinux.config)
    exit 87
    ;;
esac
if [ "${0##*/}" = mv ]; then
  exec "$STUB_REAL_MV" "$@"
fi
exec "$STUB_REAL_RM" "$@"
`
			for _, tool := range []string{"mv", "rm"} {
				real, err := exec.LookPath(tool)
				if err != nil {
					t.Fatal(err)
				}
				b.env = append(b.env, "STUB_REAL_"+strings.ToUpper(tool)+"="+real)
				if err := os.WriteFile(filepath.Join(b.dir, "bin", tool), []byte(mutator), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			holder := b.command("arm64", "STUB_PAUSE_MUTATOR="+operation)
			release, notify := startPublicationMutator(t, holder, filepath.Join(b.logs, "publisher.log"))
			killPublisher(t, holder)
			lock := b.requireRegularLock()
			kernel := filepath.Join(b.out, "vmlinux")
			if operation == "publish" {
				b.requireImage(initial)
			} else if got, err := os.ReadFile(kernel); err != nil || string(got) != "kernel-arm64" {
				t.Fatalf("first rename should precede %s: got %q, %v", operation, got, err)
			}

			if out, err := b.runContender("arm64"); err == nil ||
				!strings.Contains(out, b.lockPath()+": another publisher holds the lock") {
				t.Fatalf("want contention after wrapper exit while %s is paused, got %v\n%s", operation, err, out)
			}
			if _, err := io.WriteString(release, "go\n"); err != nil {
				t.Fatal(err)
			}
			// The shim execs the real mutator. EOF means it has closed its
			// inherited writer, even though the wrapper already exited.
			if line, err := notify.ReadString('\n'); line != "" || err != io.EOF {
				t.Fatalf("waiting for %s to finish: got %q, %v", operation, line, err)
			}
			if operation == "publish" {
				if got, err := os.ReadFile(kernel); err != nil || string(got) != "kernel-arm64" {
					t.Fatalf("the orphaned rename did not complete: got %q, %v", got, err)
				}
			} else {
				b.requireImage(initial)
			}

			if out, err := b.run("arm64"); err != nil {
				t.Fatalf("retry after %s finished failed: %v\n%s", operation, err, out)
			}
			b.requireImage("arm64")
			if !os.SameFile(lock, b.requireRegularLock()) {
				t.Fatal("the retry replaced the persistent lock file")
			}
		})
	}
}

func TestPublicationHangupWaitsForRenameAndRollsBack(t *testing.T) {
	b := newImageBuild(t)
	b.seedImage("amd64")
	const move = `#!/usr/bin/env bash
case "$3" in
  */out/vmlinux.config)
    printf 'ready\n'
    read -r release && [ "$release" = go ] || exit 89
    "$STUB_REAL_MV" "$@" || exit
    printf 'renamed\n'
    ;;
  */previous/vmlinux)
    printf 'restoring\n'
    read -r release && [ "$release" = go ] || exit 89
    exec "$STUB_REAL_MV" "$@"
    ;;
  *) exec "$STUB_REAL_MV" "$@" ;;
esac
`
	real, err := exec.LookPath("mv")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.dir, "bin", "mv"), []byte(move), 0o755); err != nil {
		t.Fatal(err)
	}

	wrapper := b.command("arm64", "STUB_REAL_MV="+real)
	release, notify := startPublicationMutator(t, wrapper, filepath.Join(b.logs, "hangup.log"))
	if err := wrapper.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(release, "go\n"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"renamed\n", "restoring\n"} {
		if line, err := notify.ReadString('\n'); line != want || err != nil {
			t.Fatalf("want %q after hangup, got %q, %v", want, line, err)
		}
	}
	if err := wrapper.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(release, "go\n"); err != nil {
		t.Fatal(err)
	}
	var exitErr *exec.ExitError
	if err := wrapper.Wait(); !errors.As(err, &exitErr) || exitErr.ExitCode() != 129 {
		t.Fatalf("want exit 129, got %v", err)
	}
	b.requireImage("amd64")
	b.requireNoStage()
}

func startPublicationMutator(t *testing.T, holder *exec.Cmd, logPath string) (*os.File, *bufio.Reader) {
	t.Helper()
	gateRead, gateWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { gateRead.Close(); gateWrite.Close() })
	notifyRead, notifyWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { notifyRead.Close(); notifyWrite.Close() })
	log, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })

	holder.Stdin, holder.Stdout, holder.Stderr = gateRead, notifyWrite, log
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	gateRead.Close()
	notifyWrite.Close()
	t.Cleanup(func() {
		_ = gateWrite.Close()
		if holder.ProcessState == nil {
			_ = holder.Process.Kill()
			_ = holder.Wait()
		}
		// A surviving descendant can keep the notify pipe open. Bound the drain.
		_ = notifyRead.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.Copy(io.Discard, notifyRead)
	})
	if err := notifyRead.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		t.Fatal(err)
	}
	notify := bufio.NewReader(notifyRead)
	for {
		line, err := notify.ReadString('\n')
		if err != nil {
			logData, _ := os.ReadFile(logPath)
			t.Fatalf("publisher did not reach the mutator: got %q, %v\n%s", line, err, logData)
		}
		if line == "ready\n" {
			return gateWrite, notify
		}
	}
}

func killPublisher(t *testing.T, holder *exec.Cmd) {
	t.Helper()
	if err := holder.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := holder.Wait(); err == nil {
		t.Fatal("the killed publisher reported success")
	}
}

func TestPublicationRejectsLegacyLockDirectory(t *testing.T) {
	b := newImageBuild(t)
	b.seedImage("amd64")
	lock := b.lockPath()
	if err := os.Mkdir(lock, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(lock, "keep")
	if err := os.WriteFile(sentinel, []byte("legacy"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := b.run("arm64")
	if err == nil || !strings.Contains(out, "legacy image publication lock directory: "+lock) ||
		!strings.Contains(out, "Confirm no older builder is active before removing the empty directory with rmdir.") {
		t.Fatalf("want legacy lock removal guidance, got %v\n%s", err, out)
	}
	b.requireImage("amd64")
	b.requireNoStage()
	if contents, err := os.ReadFile(sentinel); err != nil || string(contents) != "legacy" {
		t.Fatalf("legacy lock directory contents changed: %q (read error: %v)", contents, err)
	}
}

func TestPublicationRejectsSymbolicLinkAtLockPath(t *testing.T) {
	b := newImageBuild(t)
	b.seedImage("amd64")
	if err := os.Symlink("vmlinux", b.lockPath()); err != nil {
		t.Fatal(err)
	}
	out, err := b.run("arm64")
	if err == nil || !strings.Contains(out, "image publication lock path is not a regular file: "+b.lockPath()) {
		t.Fatalf("want an unsupported lock type error, got %v\n%s", err, out)
	}
	b.requireImage("amd64")
	b.requireNoStage()
	if target, err := os.Readlink(b.lockPath()); err != nil || target != "vmlinux" {
		t.Fatalf("lock path changed: target %q (read error: %v)", target, err)
	}
}

// The wrapper stops before docker runs when the stage itself needs an alias,
// because the alias would live in that stage.
func TestRootfsFailsBeforeDockerWhenOutputDirectoryHasCarriageReturn(t *testing.T) {
	t.Parallel()
	b := newImageBuildIn(t, "out\rdir")
	out, err := b.run("amd64")
	if err == nil || !strings.Contains(out, "cannot bind the path to Docker") {
		t.Fatalf("build with a carriage return in the output path: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(b.logs, "docker.args")); !os.IsNotExist(err) {
		t.Fatalf("docker ran: %v", err)
	}
}

// Docker must receive literal host paths: a colon would split a -v value, and
// a comma or double quote would split a --mount value unless it is quoted.
func TestRootfsContainerMountsHostPathsWithSpecialCharacters(t *testing.T) {
	for _, tc := range []struct {
		name, dir string
		// outParent, when set, is a directory name below the fixture
		// directory that holds the output directory instead of dir. The Go
		// tool rejects a line feed in the directory of the checkout, so a line
		// feed is exercised in the output path only.
		outParent string
	}{
		{name: "plain", dir: "plain"},
		{name: "colon", dir: "with:colon"},
		{name: "comma and quote", dir: `a:b,c"d`},
		{name: "line feed", outParent: "line\nfeed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := newImageBuildIn(t, tc.dir)
			if tc.outParent != "" {
				b.out = filepath.Join(b.dir, tc.outParent, "out")
			}
			if out, err := b.run("amd64"); err != nil {
				t.Fatalf("build failed: %v\n%s", err, out)
			}
			args := b.dockerArgs()
			scripts := mountAt(t, args, "/scripts")
			if want := filepath.Dir(b.script); scripts.source != want || !scripts.readOnly {
				t.Fatalf("scripts mount = %+v, want read-only %q", scripts, want)
			}
			stage := mountAt(t, args, "/stage")
			out := mountAt(t, args, "/out")
			if !stage.readOnly || out.readOnly {
				t.Fatalf("stage mount %+v and output mount %+v have the wrong read-only flags", stage, out)
			}
			if filepath.Base(stage.source) != "guest" || filepath.Base(out.source) != "out" ||
				filepath.Dir(stage.source) != filepath.Dir(out.source) || filepath.Dir(filepath.Dir(out.source)) != b.out {
				t.Fatalf("stage mount %q and output mount %q should be the guest and out directories of one stage in %q",
					stage.source, out.source, b.out)
			}
		})
	}
}

func TestExcessArgumentsAreRejectedBeforeAnyBuild(t *testing.T) {
	t.Parallel()
	b := newImageBuild(t)
	cmd := exec.Command("bash", b.script, "amd64", b.out, "256", "--unexpected")
	cmd.Env = append(os.Environ(), b.env...)
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Fatalf("error = %v, want exit status 2\n%s", err, out)
	}
	if !strings.HasPrefix(string(out), "usage: ") {
		t.Fatalf("output = %q, want usage", out)
	}
	if _, statErr := os.Lstat(b.out); !os.IsNotExist(statErr) {
		t.Fatalf("the rejected build created the output directory: %v", statErr)
	}
	entries, readErr := os.ReadDir(b.logs)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("the rejected build ran a build tool: %v", entries)
	}
}
