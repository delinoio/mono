// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The Docker fixture stores create arguments until start attaches, then leaves
// the image or kernel fixture to simulate the container's build command.
func withDockerLifecycle(body string) string {
	const lifecycle = `set -e
case "$1" in
  create)
    [ "$2" = --pull=never ]
    if [ "${STUB_HOLD_DOCKER_CREATE:-}" = yes ]; then
      # Never answer, like a Docker daemon that stopped responding.
      printf '%s\n' "$$" > "$STUB_LOG_DIR/docker-create.pid"
      sleep 600 &
      printf '%s\n' "$!" > "$STUB_LOG_DIR/docker-create.child"
      wait
    fi
    # The wrapper must pick the container's identity before it asks for the create.
    want_platform=
    label=
    name=
    prev=
    for arg in "${@:3}"; do
      case "$prev" in
        --platform) want_platform="$arg" ;;
        --label) label="$arg" ;;
        --name) name="$arg" ;;
      esac
      prev="$arg"
    done
    # Docker rejects a name that a container already holds.
    if [ -n "$name" ]; then
      for file in "$STUB_LOG_DIR"/container-*.name; do
        if [ -e "$file" ] && [ "$(< "$file")" = "$name" ]; then
          echo "the container name $name is already in use" >&2
          exit 1
        fi
      done
    fi
    if [ "${STUB_MISSING_DOCKER_IMAGE:-}" = yes ] && [ ! -f "$STUB_LOG_DIR/docker.pull" ]; then
      echo "image is missing" >&2
      exit 1
    fi
    if [ "${STUB_FAIL_DOCKER_CREATE:-}" = yes ]; then
      echo "the daemon rejected the create" >&2
      exit 1
    fi
    # STUB_DOCKER_CACHED_PLATFORM models the cached image: a create with an
    # explicit platform needs a match, and an unqualified create takes it.
    cached="${STUB_DOCKER_CACHED_PLATFORM:-}"
    [ ! -f "$STUB_LOG_DIR/docker.cached" ] || cached="$(< "$STUB_LOG_DIR/docker.cached")"
    if [ -n "$cached" ] && [ -n "$want_platform" ] && [ "${cached%/v*}" != "${want_platform%/v*}" ]; then
      echo "image platform $cached does not match the requested platform $want_platform" >&2
      exit 1
    fi
    id="container-$$"
    printf '%s\0' "${@:3}" > "$STUB_LOG_DIR/$id.args"
    printf '%s\n' "${want_platform:-$cached}" > "$STUB_LOG_DIR/$id.platform"
    printf '%s\n' "$label" > "$STUB_LOG_DIR/$id.label"
    printf '%s\n' "$name" > "$STUB_LOG_DIR/$id.name"
    printf '%s\n' "$id" >> "$STUB_LOG_DIR/docker.created"
    if [ "${STUB_HOLD_DOCKER_CREATE:-}" = created ]; then
      # The daemon created the container, then the client stopped answering.
      printf '%s\n' "$$" > "$STUB_LOG_DIR/docker-create.pid"
      sleep 600 &
      printf '%s\n' "$!" > "$STUB_LOG_DIR/docker-create.child"
      wait
    fi
    # The daemon created the container, but the client never reports it.
    if [ "${STUB_CREATE_UNREPORTED:-}" = always ] ||
      { [ "${STUB_CREATE_UNREPORTED:-}" = first ] && [ ! -f "$STUB_LOG_DIR/docker.pull" ]; }; then
      echo "lost the create response" >&2
      exit 1
    fi
    printf '%s\n' "$id"
    exit
    ;;
  start)
    [ "$2" = --attach ]
    id="$3"
    if [ -n "${STUB_DOCKER_NATIVE_PLATFORM:-}" ] && [ "${STUB_DOCKER_EMULATION:-}" != yes ] && [ -s "$STUB_LOG_DIR/$id.platform" ]; then
      IFS= read -r created < "$STUB_LOG_DIR/$id.platform"
      if [ "${created%/v*}" != "${STUB_DOCKER_NATIVE_PLATFORM%/v*}" ]; then
        echo "exec format error: $created container on a $STUB_DOCKER_NATIVE_PLATFORM host" >&2
        exit 126
      fi
    fi
    set --
    kind=rootfs
    out_mount=
    cache_mount=
    stage_tag=
    stage_owner=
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
    while IFS= read -r -d '' arg; do
      case "$arg" in
        OUT_NAME=*) kind=kernel ;;
        OWNSAND_STAGE_TAG=*) stage_tag="${arg#OWNSAND_STAGE_TAG=}" ;;
        OWNSAND_STAGE_OWNER=*) stage_owner="${arg#OWNSAND_STAGE_OWNER=}" ;;
        *,target=/cache) cache_mount="$(mount_source "$arg")" ;;
        *,target=/out) out_mount="$(mount_source "$arg")" ;;
      esac
      set -- "$@" "$arg"
    done < "$STUB_LOG_DIR/$id.args"
    if [ "${STUB_HOLD_DOCKER:-}" = "$kind" ]; then
      # The wrapper may stop this process at any point, and docker rm treats the
      # .pid file as the proof that the mount record exists. Publish the mount
      # record first and the .pid file last, each by an atomic rename, so a worker
      # that dies between the writes never leaves a .pid file without its record.
      printf '%s\0' "$out_mount" > "$STUB_LOG_DIR/$id.mount.tmp"
      mv -f -- "$STUB_LOG_DIR/$id.mount.tmp" "$STUB_LOG_DIR/$id.mount"
      printf '%s\n' "$stage_owner" > "$STUB_LOG_DIR/stage-owner"
      printf '%s\n' "$$" > "$STUB_LOG_DIR/$id.pid.tmp"
      mv -f -- "$STUB_LOG_DIR/$id.pid.tmp" "$STUB_LOG_DIR/$id.pid"
      # STUB_LEAVE_STAGE models the private stage that a worker killed mid-build
      # leaves behind: removable by the caller, or stuck because a directory
      # without write permission holds a file (a root-owned 0700 stage that the
      # caller cannot traverse fails the same way). The other-build stage and the
      # published archive of the cache must survive the wrapper's cleanup.
      if [ -n "${STUB_LEAVE_STAGE:-}" ]; then
        if [ "$kind" = kernel ]; then
          stage="$cache_mount/linux-1.2.3.tar.xz.download.$stage_tag.leftover"
          mkdir -p "$cache_mount/linux-1.2.3.tar.xz.download.other-build.leftover"
          : > "$cache_mount/linux-1.2.3.tar.xz.download.other-build.leftover/partial"
          : > "$cache_mount/linux-1.2.3.tar.xz"
        else
          stage="$out_mount/.ownsand-rootfs-stage.leftover"
        fi
        mkdir "$stage"
        : > "$stage/rootfs.ext4"
        if [ "$STUB_LEAVE_STAGE" = stuck ]; then
          chmod 0500 "$stage"
        fi
      fi
      printf 'ready\n'
      read -r release || true
      exit 92
    fi
    ;;
  ps)
    [ "$2" = --all ] && [ "$3" = --quiet ] && [ "$4" = --no-trunc ] && [ "$5" = --filter ]
    if [ "${STUB_FAIL_DOCKER_PS:-}" = yes ]; then
      echo "cannot list containers" >&2
      exit 98
    fi
    for file in "$STUB_LOG_DIR"/container-*.label; do
      [ -e "$file" ] || continue
      if [ "label=$(< "$file")" = "$6" ]; then
        file="${file##*/}"
        printf '%s\n' "${file%.label}"
      fi
    done
    exit
    ;;
  rm)
    [ "$2" = --force ] && [ "$3" = --volumes ]
    id="$4"
    if [ "${STUB_HOLD_DOCKER_REMOVE:-}" = yes ]; then
      printf '%s\n' "$$" > "$STUB_LOG_DIR/docker-rm.pid"
      sleep 600 &
      printf '%s\n' "$!" > "$STUB_LOG_DIR/docker-rm.child"
      wait
    fi
    if [ "${STUB_FAIL_DOCKER_REMOVE_ALL:-}" = yes ]; then
      echo "cannot remove $id" >&2
      exit 99
    fi
    if [ -f "$STUB_LOG_DIR/$id.pid" ]; then
      IFS= read -r pid < "$STUB_LOG_DIR/$id.pid"
      if kill -0 "$pid" 2>/dev/null; then
        echo "worker still active during removal" >&2
        exit 93
      fi
      IFS= read -r -d '' mount < "$STUB_LOG_DIR/$id.mount"
      [ -d "$mount" ] || exit 94
      if [ "${STUB_FAIL_DOCKER_REMOVE:-}" = yes ]; then
        exit 95
      fi
      printf 'removed\n' > "$STUB_LOG_DIR/docker.removed"
    fi
    rm -f -- "$STUB_LOG_DIR/$id.args" "$STUB_LOG_DIR/$id.label" "$STUB_LOG_DIR/$id.name"
    exit
    ;;
  image)
    [ "$2" = inspect ]
    if [ "${STUB_HOLD_DOCKER_INSPECT:-}" = yes ]; then
      printf '%s\n' "$$" > "$STUB_LOG_DIR/docker-inspect.pid"
      sleep 600 &
      printf '%s\n' "$!" > "$STUB_LOG_DIR/docker-inspect.child"
      wait
    fi
    cached="${STUB_DOCKER_CACHED_PLATFORM:-}"
    [ ! -f "$STUB_LOG_DIR/docker.cached" ] || cached="$(< "$STUB_LOG_DIR/docker.cached")"
    if [ -n "$cached" ]; then
      printf '%s\n' "$cached"
      exit
    fi
    [ -n "${STUB_DOCKER_LOCAL_PLATFORM:-}" ]
    printf '%s\n' "$STUB_DOCKER_LOCAL_PLATFORM"
    exit
    ;;
  version)
    if [ "${STUB_HOLD_DOCKER_VERSION:-}" = yes ]; then
      printf '%s\n' "$$" > "$STUB_LOG_DIR/docker-version.pid"
      sleep 600 &
      printf '%s\n' "$!" > "$STUB_LOG_DIR/docker-version.child"
      wait
    fi
    [ -n "${STUB_DOCKER_NATIVE_PLATFORM:-}" ] || exit 1
    printf '%s\n' "$STUB_DOCKER_NATIVE_PLATFORM"
    exit
    ;;
  pull)
    printf '%s\n' "${@:2}" > "$STUB_LOG_DIR/docker.pull"
    if [ "$2" = --platform ]; then
      printf '%s\n' "$3" > "$STUB_LOG_DIR/docker.cached"
    fi
    exit
    ;;
  *) exit 96 ;;
esac
`
	return strings.Replace(body, "\n", "\n"+lifecycle, 1)
}

func terminateHeldBuild(t *testing.T, cmd *exec.Cmd, logs string) {
	t.Helper()
	logPath := filepath.Join(logs, "termination.log")
	release, _ := startPublicationMutator(t, cmd, logPath)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 143 {
			log, _ := os.ReadFile(logPath)
			t.Fatalf("want exit 143, got %v\n%s", err, log)
		}
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
		_ = release.Close()
		<-done
		log, _ := os.ReadFile(logPath)
		t.Fatalf("wrapper did not exit after TERM\n%s", log)
	}
}

func TestBuildImageTerminateReapsRootfsAndNestedKernelWorkers(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"rootfs", "kernel"} {
		t.Run(kind, func(t *testing.T) {
			b := newImageBuild(t)
			b.seedImage("amd64")
			b.installKernelBuilder()
			cmd := b.command("arm64", "STUB_HOLD_DOCKER="+kind, "OWNSAND_KERNEL_CACHE="+filepath.Join(b.tmp, "cache"))
			terminateHeldBuild(t, cmd, b.logs)
			if got := b.readLog("docker.removed"); got != "removed\n" {
				t.Fatalf("container removal: got %q", got)
			}
			b.requireImage("amd64")
			b.requireNoStage()
		})
	}
}

func TestBuildImagePullsMissingImageForGuestArchitecture(t *testing.T) {
	t.Parallel()
	b := newImageBuild(t)
	if out, err := b.run("arm64", "STUB_MISSING_DOCKER_IMAGE=yes"); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	if got := b.readLog("docker.pull"); !strings.HasPrefix(got, "--platform\nlinux/arm64\n") {
		t.Fatalf("want pull for linux/arm64, got %q", got)
	}
	b.requireImage("arm64")
	b.requireNoStage()
}

func TestBuildImageTerminateRetainsStageWhenNestedContainerRemovalFails(t *testing.T) {
	t.Parallel()
	b := newImageBuild(t)
	b.seedImage("amd64")
	b.installKernelBuilder()
	cmd := b.command("arm64", "STUB_HOLD_DOCKER=kernel", "STUB_FAIL_DOCKER_REMOVE=yes", "OWNSAND_KERNEL_CACHE="+filepath.Join(b.tmp, "cache"))
	terminateHeldBuild(t, cmd, b.logs)
	stages := pathsWithPrefix(t, b.out, ".ownsand-image-stage.")
	if len(stages) != 1 {
		t.Fatalf("want one retained image stage, got %v", stages)
	}
	nested := pathsWithPrefix(t, filepath.Join(stages[0], "out"), ".ownsand-kernel-stage.")
	if len(nested) != 1 {
		t.Fatalf("want one retained kernel stage, got %v", nested)
	}
	b.requireImage("amd64")
}

func TestBuildKernelTerminateReapsWorkerBeforeRemovingStage(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	b.writeOutput("vmlinux", "previous kernel")
	b.writeOutput("vmlinux.config", "previous config")
	cmd := b.command(t.Context(), "./vmlinux", nil, "STUB_HOLD_DOCKER=kernel")
	terminateHeldBuild(t, cmd, b.logs)
	if got, err := os.ReadFile(filepath.Join(b.logs, "docker.removed")); string(got) != "removed\n" || err != nil {
		t.Fatalf("container removal: got %q, %v", got, err)
	}
	b.requireOutputPair("previous kernel", "previous config")
	b.requireNoStage()
}

func TestBuildKernelPullsMissingHostPlatformVariant(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	out, err := b.run(nil,
		"DOCKER_DEFAULT_PLATFORM=linux/arm/v7",
		"STUB_MISSING_DOCKER_IMAGE=yes",
		"STUB_DOCKER_LOCAL_PLATFORM=linux/arm/v6",
	)
	if err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(b.logs, "docker.pull"))
	if err != nil || !strings.HasPrefix(string(got), "--platform\nlinux/arm/v7\n") {
		t.Fatalf("want pull for linux/arm/v7, got %q, %v", got, err)
	}
	b.requireOutputPair("kernel", "config")
	b.requireNoStage()
}

// dockerTimeoutEnv shortens the bound on one Docker client request so a stalled
// stub ends within a second.
const dockerTimeoutEnv = "OWNSAND_BUILD_DOCKER_TIMEOUT=1"

// stalledDockerBound is how long a test lets the wrapper take after the stalled
// request begins. The bound itself is one second; the rest is room for a busy
// test host.
const stalledDockerBound = 20 * time.Second

func readLogFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(data)
}

// waitForPIDFile waits for a stub Docker client to record its process ID.
func waitForPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if data, err := os.ReadFile(path); err == nil && strings.HasSuffix(string(data), "\n") {
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("stub Docker client did not record %s", filepath.Base(path))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func requireProcessGone(t *testing.T, name string, pid int) {
	t.Helper()
	// os.FindProcess and Process.Signal keep this file buildable on Windows,
	// where syscall.Kill does not exist; the tests that call it skip there.
	proc, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := proc.Signal(syscall.Signal(0)); errors.Is(err, os.ErrProcessDone) {
			return
		}
		if time.Now().After(deadline) {
			_ = proc.Kill()
			t.Fatalf("%s process %d is still running", name, pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// requireStalledClientKilled checks that the wrapper killed both the stub
// Docker client and the sleep it was blocked in.
func requireStalledClientKilled(t *testing.T, logs, prefix string) {
	t.Helper()
	requireProcessGone(t, prefix+" client", waitForPIDFile(t, filepath.Join(logs, prefix+".pid")))
	requireProcessGone(t, prefix+" child", waitForPIDFile(t, filepath.Join(logs, prefix+".child")))
}

// startLogged starts cmd with its output in a file, so a stray child that keeps
// a descriptor open cannot stall the wait.
func startLogged(t *testing.T, cmd *exec.Cmd, logPath string) {
	t.Helper()
	log, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
}

// requireExitCode waits for cmd and checks its exit status and that it ended
// within the bound.
func requireExitCode(t *testing.T, cmd *exec.Cmd, logPath string, want int) {
	t.Helper()
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != want {
			t.Fatalf("want exit %d, got %v\n%s", want, err, readLogFile(t, logPath))
		}
		if elapsed := time.Since(start); elapsed > stalledDockerBound {
			t.Fatalf("wrapper took %v to exit", elapsed)
		}
	case <-time.After(stalledDockerBound):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("wrapper did not exit within %v\n%s", stalledDockerBound, readLogFile(t, logPath))
	}
}

func requireOutputContains(t *testing.T, logPath string, wants ...string) {
	t.Helper()
	log := readLogFile(t, logPath)
	for _, want := range wants {
		if !strings.Contains(log, want) {
			t.Fatalf("output lacks %q:\n%s", want, log)
		}
	}
}

var terminationSignals = []struct {
	name   string
	signal syscall.Signal
	status int
}{
	{"HUP", syscall.SIGHUP, 129},
	{"INT", syscall.SIGINT, 130},
	{"TERM", syscall.SIGTERM, 143},
}

// stalledCreateModes are the two ways a create request can stall: the daemon
// never got it, or it created the container and the client never reported it.
// The wrapper chooses the label before it asks, so cleanup finds either case.
var stalledCreateModes = []string{"yes", "created"}

func TestBuildImageSignalDuringStalledDockerCreateRemovesLabeledContainer(t *testing.T) {
	t.Parallel()
	for _, mode := range stalledCreateModes {
		for _, sig := range terminationSignals {
			t.Run(mode+"/"+sig.name, func(t *testing.T) {
				t.Parallel()
				b := newImageBuild(t)
				cmd := b.command("amd64", "STUB_HOLD_DOCKER_CREATE="+mode, dockerTimeoutEnv)
				logPath := filepath.Join(b.logs, "wrapper.log")
				startLogged(t, cmd, logPath)
				waitForPIDFile(t, filepath.Join(b.logs, "docker-create.pid"))
				if err := cmd.Process.Signal(sig.signal); err != nil {
					t.Fatal(err)
				}
				requireExitCode(t, cmd, logPath, sig.status)
				requireStalledClientKilled(t, b.logs, "docker-create")
				requireOutputContains(t, logPath, "docker create did not finish within 1s")
				if left := containersLeft(t, b.logs); len(left) != 0 {
					t.Fatalf("the build left containers: %v", left)
				}
				b.requireNoStage()
			})
		}
	}
}

func TestBuildKernelSignalDuringStalledDockerCreateRemovesLabeledContainer(t *testing.T) {
	t.Parallel()
	for _, mode := range stalledCreateModes {
		for _, sig := range terminationSignals {
			t.Run(mode+"/"+sig.name, func(t *testing.T) {
				t.Parallel()
				b := newKernelBuild(t)
				b.writeOutput("vmlinux", "previous kernel")
				b.writeOutput("vmlinux.config", "previous config")
				cmd := b.command(t.Context(), "./vmlinux", nil, "STUB_HOLD_DOCKER_CREATE="+mode, dockerTimeoutEnv)
				logPath := filepath.Join(b.logs, "wrapper.log")
				startLogged(t, cmd, logPath)
				waitForPIDFile(t, filepath.Join(b.logs, "docker-create.pid"))
				if err := cmd.Process.Signal(sig.signal); err != nil {
					t.Fatal(err)
				}
				requireExitCode(t, cmd, logPath, sig.status)
				requireStalledClientKilled(t, b.logs, "docker-create")
				requireOutputContains(t, logPath, "docker create did not finish within 1s")
				if left := containersLeft(t, b.logs); len(left) != 0 {
					t.Fatalf("the build left containers: %v", left)
				}
				b.requireNoStage()
				b.requireOutputPair("previous kernel", "previous config")
			})
		}
	}
}

func TestBuildImageSignalDuringStalledDockerRemoveRetainsStage(t *testing.T) {
	t.Parallel()
	for _, sig := range terminationSignals {
		t.Run(sig.name, func(t *testing.T) {
			t.Parallel()
			b := newImageBuild(t)
			b.seedImage("amd64")
			cmd := b.command("arm64", "STUB_HOLD_DOCKER=rootfs", "STUB_HOLD_DOCKER_REMOVE=yes", dockerTimeoutEnv)
			logPath := filepath.Join(b.logs, "wrapper.log")
			release, _ := startPublicationMutator(t, cmd, logPath)
			t.Cleanup(func() { _ = release.Close() })
			if err := cmd.Process.Signal(sig.signal); err != nil {
				t.Fatal(err)
			}
			requireExitCode(t, cmd, logPath, sig.status)
			requireStalledClientKilled(t, b.logs, "docker-rm")
			requireOutputContains(t, logPath,
				"docker rm did not finish within 1s; container container-",
				"could not remove the root file system build container; retaining",
			)
			stages := pathsWithPrefix(t, b.out, ".ownsand-image-stage.")
			if len(stages) != 1 {
				t.Fatalf("want one retained image stage, got %v", stages)
			}
			// The retained ID lets an operator remove the container by hand.
			if id := readLogFile(t, filepath.Join(stages[0], "container-id")); !strings.HasPrefix(id, "container-") {
				t.Fatalf("retained container ID: got %q", id)
			}
			b.requireImage("amd64")
		})
	}
}

func TestBuildKernelStalledDockerRemoveRetainsStageWithoutSignal(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	b.writeOutput("vmlinux", "previous kernel")
	b.writeOutput("vmlinux.config", "previous config")
	cmd := b.command(t.Context(), "./vmlinux", nil, "STUB_HOLD_DOCKER_REMOVE=yes", dockerTimeoutEnv)
	logPath := filepath.Join(b.logs, "wrapper.log")
	startLogged(t, cmd, logPath)
	// A request that outlives the bound fails the build and retains the stage,
	// without a second wait during cleanup.
	requireExitCode(t, cmd, logPath, 124)
	requireStalledClientKilled(t, b.logs, "docker-rm")
	requireOutputContains(t, logPath,
		"docker rm did not finish within 1s",
		"could not remove the kernel build container; retaining",
	)
	if stages := pathsWithPrefix(t, b.work, ".ownsand-kernel-stage."); len(stages) != 1 {
		t.Fatalf("want one retained kernel stage, got %v", stages)
	}
	b.requireOutputPair("previous kernel", "previous config")
}

func TestBuildImageStalledDockerImageInspectDoesNotPull(t *testing.T) {
	t.Parallel()
	b := newImageBuild(t)
	out, err := b.run("arm64", "STUB_MISSING_DOCKER_IMAGE=yes", "STUB_HOLD_DOCKER_INSPECT=yes", dockerTimeoutEnv)
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 124 {
		t.Fatalf("want exit 124, got %v\n%s", err, out)
	}
	if !strings.Contains(out, "docker image inspect did not finish within 1s") {
		t.Fatalf("missing inspect diagnostic:\n%s", out)
	}
	if got := readLogFile(t, filepath.Join(b.logs, "docker.pull")); got != "" {
		t.Fatalf("a stalled inspect must not start a pull, got %q", got)
	}
	requireStalledClientKilled(t, b.logs, "docker-inspect")
	b.requireNoStage()
}

// invalidDockerTimeouts are values of OWNSAND_BUILD_DOCKER_TIMEOUT that both
// wrappers reject: not a positive decimal number of whole seconds, or above the
// cap of 3600 seconds.
var invalidDockerTimeouts = []string{
	"0", "00", "0000", "-1", "1.5", "soon", "1e3", "5s", "3601", "03601",
	"99999999999999999999", "000099999999999999999999",
}

// requireInvalidDockerTimeoutDiagnostic fails unless the wrapper exited with
// status 2 and named the variable.
func requireInvalidDockerTimeoutDiagnostic(t *testing.T, out string, err error) {
	t.Helper()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("want exit 2, got %v\n%s", err, out)
	}
	if !strings.Contains(out, "OWNSAND_BUILD_DOCKER_TIMEOUT must be a positive number of seconds") {
		t.Fatalf("missing diagnostic:\n%s", out)
	}
}

// requireNoDockerRequest fails when the Docker stub recorded anything, because
// a rejected timeout must exit before the wrapper asks Docker for anything.
func requireNoDockerRequest(t *testing.T, logs string) {
	t.Helper()
	entries, err := os.ReadDir(logs)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("a rejected timeout must not reach Docker, but the stubs recorded %v", names)
	}
}

func TestBuildImageRejectsInvalidDockerTimeout(t *testing.T) {
	t.Parallel()
	for _, value := range invalidDockerTimeouts {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			b := newImageBuild(t)
			out, err := b.run("amd64", "OWNSAND_BUILD_DOCKER_TIMEOUT="+value)
			requireInvalidDockerTimeoutDiagnostic(t, out, err)
			requireNoDockerRequest(t, b.logs)
			b.requireNoStage()
		})
	}
}

func TestBuildKernelRejectsInvalidDockerTimeout(t *testing.T) {
	t.Parallel()
	for _, value := range invalidDockerTimeouts {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			b := newKernelBuild(t)
			out, err := b.run(nil, "OWNSAND_BUILD_DOCKER_TIMEOUT="+value)
			requireInvalidDockerTimeoutDiagnostic(t, out, err)
			requireNoDockerRequest(t, b.logs)
			b.requireNoStage()
		})
	}
}

// TestDockerTimeoutIsParsedAsDecimalSeconds sources build-worker.sh, as both
// wrappers do, and reads the bound that run_docker_request would apply. Bash
// arithmetic reads a leading zero as octal, so 08 and 09 once aborted the
// wrapper and 010 once meant 8 seconds.
func TestDockerTimeoutIsParsedAsDecimalSeconds(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skipf("bash is not available: %v", err)
	}
	worker, err := filepath.Abs("build-worker.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, value, want string }{
		{"default", "", "60"},
		{"ordinary", "45", "45"},
		{"one", "1", "1"},
		{"leading zero eight", "08", "8"},
		{"leading zero nine", "09", "9"},
		{"leading zero ten", "010", "10"},
		{"many leading zeros", "0000060", "60"},
		{"cap", "3600", "3600"},
		{"cap with leading zero", "03600", "3600"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd := exec.Command("bash", "-c", `set -euo pipefail; source "$1"; printf '%s' "$docker_request_timeout"`, "bash", worker)
			cmd.Env = append(os.Environ(), "OWNSAND_BUILD_DOCKER_TIMEOUT="+tc.value)
			out, err := cmd.CombinedOutput()
			if err != nil || string(out) != tc.want {
				t.Fatalf("want %q, got %q (%v)", tc.want, out, err)
			}
		})
	}
}

func TestBuildAcceptsDecimalDockerTimeoutWithLeadingZeros(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"08", "09", "010"} {
		t.Run("image "+value, func(t *testing.T) {
			t.Parallel()
			b := newImageBuild(t)
			if out, err := b.run("amd64", "OWNSAND_BUILD_DOCKER_TIMEOUT="+value); err != nil {
				t.Fatalf("build failed: %v\n%s", err, out)
			}
			b.requireImage("amd64")
			b.requireNoStage()
		})
		t.Run("kernel "+value, func(t *testing.T) {
			t.Parallel()
			b := newKernelBuild(t)
			if out, err := b.run(nil, "OWNSAND_BUILD_DOCKER_TIMEOUT="+value); err != nil {
				t.Fatalf("build failed: %v\n%s", err, out)
			}
			b.requireOutputPair("kernel", "config")
			b.requireNoStage()
		})
	}
}

// signalAtRegistrationHook is a BASH_ENV file for the wrapper under test. It
// delivers a signal to the wrapper at the one point where a worker exists and
// build_worker_pid does not yet name it: a DEBUG trap fires before the
// assignment that registers the PID, so the trapped signal is handled right
// there, as when a signal arrives between the fork and the assignment. The
// trap records the PID of the fresh job in $INJECT_PID_FILE first. $INJECT_AT
// is the text of the assignment and $INJECT_NTH selects the n-th time it
// runs. The file removes BASH_ENV from the environment, so only the wrapper
// itself, not the scripts and workers that it starts, carries the trap.
const signalAtRegistrationHook = `unset BASH_ENV
__inject_count=0
__inject_at_registration() {
  case "$BASH_COMMAND" in
    "$INJECT_AT")
      __inject_count=$((__inject_count + 1))
      if [ "$__inject_count" -eq "$INJECT_NTH" ]; then
        printf '%s\n' "$!" > "$INJECT_PID_FILE"
        kill -"$INJECT_SIGNAL" "$$"
      fi
      ;;
  esac
  return 0
}
set -T
trap __inject_at_registration DEBUG
`

// Commands that register a worker, as Bash reports them to a DEBUG trap.
const (
	registerBuildWorker   = "build_worker_pid=$!"
	registerDockerRequest = `build_worker_pid="$pid"`
)

// signalAtRegistration returns the environment that makes the wrapper receive
// the signal when it is about to register the nth worker that the assignment
// at registers, and the file that receives the PID of that worker.
func signalAtRegistration(t *testing.T, at string, nth int, sig syscall.Signal) (env []string, pidFile string) {
	t.Helper()
	dir := t.TempDir()
	hook := filepath.Join(dir, "hook.sh")
	if err := os.WriteFile(hook, []byte(signalAtRegistrationHook), 0o644); err != nil {
		t.Fatal(err)
	}
	pidFile = filepath.Join(dir, "unregistered.pid")
	// A wrapper that fails to stop the worker must not leave it running after
	// the test, whether the test failed on the wrapper's exit or on the worker.
	t.Cleanup(func() {
		data, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil {
			if proc, err := os.FindProcess(pid); err == nil {
				_ = proc.Kill()
			}
		}
	})
	return []string{
		"BASH_ENV=" + hook,
		"INJECT_AT=" + at,
		"INJECT_NTH=" + strconv.Itoa(nth),
		"INJECT_SIGNAL=" + strconv.Itoa(int(sig)),
		"INJECT_PID_FILE=" + pidFile,
	}, pidFile
}

// requireUnregisteredWorkerReaped checks, after the wrapper has exited, that
// the worker which the signal caught before registration ended with the
// wrapper. A worker left behind is the defect: it keeps running against a
// staging directory that the wrapper removed.
func requireUnregisteredWorkerReaped(t *testing.T, pidFile string) {
	t.Helper()
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("the signal never reached the wrapper at a worker registration: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("%s: %v", pidFile, err)
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	// The wrapper reaped the worker before it exited, so a live process is a
	// leak and no polling is needed. The short poll absorbs only the kernel
	// finishing the exit of a killed process group.
	deadline := time.Now().Add(2 * time.Second)
	for proc.Signal(syscall.Signal(0)) == nil {
		if time.Now().After(deadline) {
			_ = proc.Kill()
			t.Fatalf("the worker %d that was forked before its registration is still running", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// holdStdin gives cmd a standard input that stays open until the test ends. The
// Docker stub that holds a container waits for a line on it; an input that is
// already closed would release the worker on its own and hide a leak.
func holdStdin(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close() })
}

// TestSignalBetweenWorkerLaunchAndRegistrationReapsWorker delivers each
// termination signal after the wrapper forked a worker and before it stored the
// worker's PID. The wrapper must still stop and reap the worker before it
// removes staging, and exit with the documented signal status.
func TestSignalBetweenWorkerLaunchAndRegistrationReapsWorker(t *testing.T) {
	t.Parallel()
	for _, sig := range terminationSignals {
		t.Run("image guest build/"+sig.name, func(t *testing.T) {
			t.Parallel()
			b := newImageBuild(t)
			env, pidFile := signalAtRegistration(t, registerBuildWorker, 1, sig.signal)
			cmd := b.command("amd64", append(env, "STUB_STALL_GUEST=yes")...)
			logPath := filepath.Join(b.logs, "wrapper.log")
			startLogged(t, cmd, logPath)
			requireExitCode(t, cmd, logPath, sig.status)
			requireUnregisteredWorkerReaped(t, pidFile)
			b.requireNoStage()
		})
		t.Run("image nested kernel wrapper/"+sig.name, func(t *testing.T) {
			t.Parallel()
			b := newImageBuild(t)
			// A kernel wrapper that never finishes and does not touch the stage
			// keeps the test about the job table: a real wrapper would also end
			// by itself once the image wrapper removed the stage it writes to.
			held := "#!/usr/bin/env bash\nexec sleep 600\n"
			if err := os.WriteFile(filepath.Join(filepath.Dir(b.script), "build-kernel.sh"), []byte(held), 0o755); err != nil {
				t.Fatal(err)
			}
			// The guest build and the rootfs container come first; the third
			// worker is the nested kernel wrapper.
			env, pidFile := signalAtRegistration(t, registerBuildWorker, 3, sig.signal)
			cmd := b.command("arm64", env...)
			logPath := filepath.Join(b.logs, "wrapper.log")
			startLogged(t, cmd, logPath)
			requireExitCode(t, cmd, logPath, sig.status)
			requireUnregisteredWorkerReaped(t, pidFile)
			b.requireNoStage()
		})
		t.Run("kernel container start/"+sig.name, func(t *testing.T) {
			t.Parallel()
			b := newKernelBuild(t)
			b.writeOutput("vmlinux", "previous kernel")
			b.writeOutput("vmlinux.config", "previous config")
			env, pidFile := signalAtRegistration(t, registerBuildWorker, 1, sig.signal)
			cmd := b.command(t.Context(), "./vmlinux", nil, append(env, "STUB_HOLD_DOCKER=kernel")...)
			holdStdin(t, cmd)
			logPath := filepath.Join(b.logs, "wrapper.log")
			startLogged(t, cmd, logPath)
			requireExitCode(t, cmd, logPath, sig.status)
			requireUnregisteredWorkerReaped(t, pidFile)
			if left := containersLeft(t, b.logs); len(left) != 0 {
				t.Fatalf("the build left containers: %v\n%s", left, readLogFile(t, logPath))
			}
			b.requireOutputPair("previous kernel", "previous config")
			b.requireNoStage()
		})
		t.Run("kernel interruptible Docker request/"+sig.name, func(t *testing.T) {
			t.Parallel()
			b := newKernelBuild(t)
			env, pidFile := signalAtRegistration(t, registerDockerRequest, 1, sig.signal)
			cmd := b.command(t.Context(), "./vmlinux", nil, append(env, "STUB_HOLD_DOCKER_VERSION=yes")...)
			logPath := filepath.Join(b.logs, "wrapper.log")
			startLogged(t, cmd, logPath)
			requireExitCode(t, cmd, logPath, sig.status)
			requireUnregisteredWorkerReaped(t, pidFile)
			b.requireNoStage()
		})
	}
}

// containersLeft returns the stub containers that the daemon still holds. The
// Docker fixture keeps one .args file per created container and deletes it on
// removal.
func containersLeft(t *testing.T, logs string) []string {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(logs, "container-*.args"))
	if err != nil {
		t.Fatal(err)
	}
	return left
}

// requireBuildContainerIdentity fails unless the recorded create arguments
// name the container and label it with the same token, so cleanup can find it
// without the ID that create reports.
func requireBuildContainerIdentity(t *testing.T, args []string) {
	t.Helper()
	var name, label string
	for i, arg := range args {
		if i+1 >= len(args) {
			break
		}
		switch arg {
		case "--name":
			name = args[i+1]
		case "--label":
			label = args[i+1]
		}
	}
	if name == "" || label != "ownsand-build="+name {
		t.Fatalf("create needs a --name and a matching ownsand-build label, got name %q, label %q in %q", name, label, args)
	}
	if strings.HasPrefix(name, ".") || strings.ContainsAny(name, " /:") {
		t.Fatalf("container name %q is not a valid Docker name", name)
	}
}

func TestBuildKernelBuildContainerHasDurableIdentity(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	if out, err := b.run(nil); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	requireBuildContainerIdentity(t, b.dockerArgs())
	if left := containersLeft(t, b.logs); len(left) != 0 {
		t.Fatalf("the build left containers: %v", left)
	}
	b.requireNoStage()
}

func TestBuildKernelRemovesCreatedButUnreportedContainer(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	// The daemon creates the container, but its ID never reaches the wrapper.
	// The cached image matches, so the wrapper has no reason to retry.
	out, err := b.run(nil, "STUB_CREATE_UNREPORTED=always", "STUB_DOCKER_LOCAL_PLATFORM=linux/amd64")
	if err == nil || strings.Contains(out, "wrote ") {
		t.Fatalf("want a failed build, got %v\n%s", err, out)
	}
	if created := b.readCreated(); len(created) != 1 {
		t.Fatalf("want one create, got %v", created)
	}
	if left := containersLeft(t, b.logs); len(left) != 0 {
		t.Fatalf("the unreported container stayed behind: %v\n%s", left, out)
	}
	b.requireNoStage()
}

func TestBuildKernelRemovesUnreportedContainerBeforeCreateRetry(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	// The first create makes a container, loses the response and reports
	// failure, and the image lookup then says the image is missing. The retry
	// reuses the container name, which Docker accepts only after the first
	// container is gone.
	out, err := b.run(nil, "STUB_CREATE_UNREPORTED=first")
	if err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	if created := b.readCreated(); len(created) != 2 {
		t.Fatalf("want a create and a retry, got %v", created)
	}
	if left := containersLeft(t, b.logs); len(left) != 0 {
		t.Fatalf("the first container stayed behind: %v", left)
	}
	b.requireOutputPair("kernel", "config")
	b.requireNoStage()
}

func TestBuildKernelRetainsStageWhenContainerLookupFails(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	out, err := b.run(nil, "STUB_FAIL_DOCKER_PS=yes")
	requireBuildFailure(t, out, err, "could not remove the kernel build container; retaining ")
	stages := pathsWithPrefix(t, b.work, ".ownsand-kernel-stage.")
	if len(stages) != 1 {
		t.Fatalf("want one retained stage, got %v", stages)
	}
	// The retained stage keeps the identity that a later cleanup needs.
	if got, err := os.ReadFile(filepath.Join(stages[0], "container-label")); err != nil || !strings.HasPrefix(string(got), "ownsand-build-") {
		t.Fatalf("retained stage lacks the container identity: %q, %v", got, err)
	}
	if stage := physicalPath(t, stages[0]); !strings.Contains(out, stage) {
		t.Fatalf("the diagnostic does not name %s:\n%s", stage, out)
	}
}

func TestBuildKernelRetainsStageWhenUnreportedContainerCannotBeRemoved(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	out, err := b.run(nil, "STUB_CREATE_UNREPORTED=always", "STUB_DOCKER_LOCAL_PLATFORM=linux/amd64", "STUB_FAIL_DOCKER_REMOVE_ALL=yes")
	requireBuildFailure(t, out, err, "retaining ")
	if stages := pathsWithPrefix(t, b.work, ".ownsand-kernel-stage."); len(stages) != 1 {
		t.Fatalf("want one retained stage, got %v", stages)
	}
	if left := containersLeft(t, b.logs); len(left) != 1 {
		t.Fatalf("want the container still listed for a later cleanup, got %v", left)
	}
}

func TestBuildKernelLeavesNoStageWhenDockerCreateFailsCleanly(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	// A create that the daemon rejected leaves no labeled container, so the
	// wrapper can confirm the removal and drop the stage.
	out, err := b.run(nil, "STUB_DOCKER_LOCAL_PLATFORM=linux/amd64", "STUB_FAIL_DOCKER_CREATE=yes")
	if err == nil || strings.Contains(out, "wrote ") {
		t.Fatalf("want a failed build, got %v\n%s", err, out)
	}
	if left := containersLeft(t, b.logs); len(left) != 0 {
		t.Fatalf("a rejected create left containers: %v", left)
	}
	b.requireNoStage()
}

func TestBuildImageRemovesCreatedButUnreportedContainer(t *testing.T) {
	t.Parallel()
	b := newImageBuild(t)
	out, err := b.run("arm64", "STUB_CREATE_UNREPORTED=always", "STUB_DOCKER_LOCAL_PLATFORM=linux/arm64")
	if err == nil || strings.Contains(out, "wrote ") {
		t.Fatalf("want a failed build, got %v\n%s", err, out)
	}
	if left := containersLeft(t, b.logs); len(left) != 0 {
		t.Fatalf("the unreported container stayed behind: %v\n%s", left, out)
	}
	b.requireNoStage()
}

func TestBuildImageRetainsStageWhenContainerLookupFails(t *testing.T) {
	t.Parallel()
	b := newImageBuild(t)
	out, err := b.run("arm64", "STUB_FAIL_DOCKER_PS=yes")
	if err == nil || !strings.Contains(out, "could not remove the root file system build container; retaining ") {
		t.Fatalf("want the retained-stage diagnostic, got %v\n%s", err, out)
	}
	stages := pathsWithPrefix(t, b.out, ".ownsand-image-stage.")
	if len(stages) != 1 || !strings.Contains(out, stages[0]) {
		t.Fatalf("want one retained image stage named in the output, got %v\n%s", stages, out)
	}
}

func (b *kernelBuild) readCreated() []string {
	b.t.Helper()
	return readCreated(b.t, b.logs)
}

func readCreated(t *testing.T, logs string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(logs, "docker.created"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(data))
}

// withDaemonPlatform sets the platform of the Docker daemon and of the cached
// base image in the Docker fixture. The fixture refuses to start a container
// that it created for another platform, like a host without emulation.
func withDaemonPlatform(native, cached string, extra ...string) []string {
	return append([]string{"STUB_DOCKER_NATIVE_PLATFORM=" + native, "STUB_DOCKER_CACHED_PLATFORM=" + cached}, extra...)
}

func (b *kernelBuild) dockerArgText() string {
	b.t.Helper()
	return strings.Join(b.dockerArgs(), " ")
}

func TestBuildKernelWithoutPlatformReplacesForeignCachedImage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ native, cached string }{
		{"linux/amd64", "linux/arm64"},
		{"linux/arm64", "linux/amd64"},
		{"linux/amd64", "linux/arm/v7"},
	} {
		t.Run(strings.ReplaceAll(tc.native+"-"+tc.cached, "/", "_"), func(t *testing.T) {
			t.Parallel()
			b := newKernelBuild(t)
			// Without a requested platform, an unqualified create takes the
			// cached foreign image and its start fails without emulation.
			out, err := b.run(nil, withDaemonPlatform(tc.native, tc.cached)...)
			if err != nil {
				t.Fatalf("build failed: %v\n%s", err, out)
			}
			if got := b.readLog("docker.pull"); got != "--platform\n"+tc.native+"\ndebian:trixie-20261104\n" {
				t.Fatalf("want a pull of the daemon platform %s, got %q", tc.native, got)
			}
			if got := b.dockerArgText(); !strings.Contains(got, "--platform "+tc.native+" ") || !strings.Contains(got, "TARGET=amd64") {
				t.Fatalf("want a create for %s that still targets amd64, got %q", tc.native, got)
			}
			if !strings.Contains(out, "using "+tc.native) {
				t.Fatalf("want a note about the platform switch, got:\n%s", out)
			}
			b.requireOutputPair("kernel", "config")
			b.requireNoStage()
			if left := containersLeft(t, b.logs); len(left) != 0 {
				t.Fatalf("the build left containers: %v", left)
			}
		})
	}
}

func TestBuildKernelWithoutPlatformKeepsRunnableCachedImage(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ native, cached string }{
		{"linux/amd64", "linux/amd64"},
		{"linux/arm64", "linux/arm64"},
		// Docker reports no variant for the daemon, so any arm variant is native.
		{"linux/arm", "linux/arm/v7"},
		// Some daemons report machine names; the fixture cannot compare those.
		{"linux/aarch64+emulated", "linux/arm64"},
		{"linux/x86_64+emulated", "linux/amd64"},
	} {
		t.Run(strings.NewReplacer("/", "_", "+", "_").Replace(tc.native+"-"+tc.cached), func(t *testing.T) {
			t.Parallel()
			b := newKernelBuild(t)
			native, emulated := strings.CutSuffix(tc.native, "+emulated")
			extra := withDaemonPlatform(native, tc.cached)
			if emulated {
				extra = append(extra, "STUB_DOCKER_EMULATION=yes")
			}
			out, err := b.run(nil, extra...)
			if err != nil {
				t.Fatalf("build failed: %v\n%s", err, out)
			}
			if err := requireMarkerAbsent(filepath.Join(b.logs, "docker.pull")); err != nil {
				t.Fatalf("want no pull because the cached image is native: %v", err)
			}
			if got := b.dockerArgText(); strings.Contains(got, "--platform") {
				t.Fatalf("want no platform when none was requested and the image is native, got %q", got)
			}
		})
	}
}

func TestBuildKernelWithoutPlatformFallsBackWhenDaemonPlatformIsUnknown(t *testing.T) {
	t.Parallel()
	for _, native := range []string{"windows/amd64", "linux/"} {
		t.Run(strings.ReplaceAll(native, "/", "_"), func(t *testing.T) {
			t.Parallel()
			b := newKernelBuild(t)
			// A daemon that is not a Linux platform gives no basis for a choice.
			out, err := b.run(nil, "STUB_DOCKER_EMULATION=yes", "STUB_DOCKER_NATIVE_PLATFORM="+native, "STUB_DOCKER_CACHED_PLATFORM=linux/arm64")
			if err != nil {
				t.Fatalf("build failed: %v\n%s", err, out)
			}
			if got := b.dockerArgText(); strings.Contains(got, "--platform") {
				t.Fatalf("want Docker's own platform choice, got %q", got)
			}
		})
	}
}

func TestBuildKernelPassesExplicitPlatformThroughUnchanged(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	// The caller asked for arm64 on an amd64 daemon, with emulation. The
	// cached image matches the request, so nothing is replaced or pulled.
	out, err := b.run(nil, withDaemonPlatform("linux/amd64", "linux/arm64", "DOCKER_DEFAULT_PLATFORM=linux/arm64", "STUB_DOCKER_EMULATION=yes")...)
	if err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	if got := b.dockerArgText(); !strings.Contains(got, "--platform linux/arm64 ") {
		t.Fatalf("want the explicit platform, got %q", got)
	}
	if err := requireMarkerAbsent(filepath.Join(b.logs, "docker.pull")); err != nil {
		t.Fatalf("want no pull because the explicit platform is cached: %v", err)
	}
	if strings.Contains(out, "using linux/amd64") {
		t.Fatalf("the wrapper replaced an explicit platform:\n%s", out)
	}
}

// requireMarkerAbsent returns nil only when the lookup proves that no file is
// at path. A lookup that fails for another reason leaves the answer unknown.
func requireMarkerAbsent(path string) error {
	_, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err == nil:
		return fmt.Errorf("the marker %s exists", path)
	default:
		return fmt.Errorf("cannot tell whether the marker exists: %w", err)
	}
}

func TestRequireMarkerAbsent(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	present := filepath.Join(dir, "present")
	if err := os.WriteFile(present, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := requireMarkerAbsent(filepath.Join(dir, "missing")); err != nil {
		t.Fatalf("an absent marker must pass: %v", err)
	}
	if err := requireMarkerAbsent(present); err == nil {
		t.Fatal("a present marker must fail")
	}
	// Every platform rejects a NUL byte with EINVAL. A path below a regular
	// file is not portable: Windows reports it as "not exist".
	err := requireMarkerAbsent(present + "\x00")
	if !errors.Is(err, syscall.EINVAL) {
		t.Fatalf("an inconclusive lookup must fail with its error, got %v", err)
	}
}

func (b *kernelBuild) readLog(name string) string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.logs, name))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(data)
}
