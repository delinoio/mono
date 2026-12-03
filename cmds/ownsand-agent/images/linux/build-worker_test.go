// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"errors"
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
    if [ "${STUB_MISSING_DOCKER_IMAGE:-}" = yes ] && [ ! -f "$STUB_LOG_DIR/docker.pull" ]; then
      echo "image is missing" >&2
      exit 1
    fi
    id="container-$$"
    printf '%s\0' "${@:3}" > "$STUB_LOG_DIR/$id.args"
    printf '%s\n' "$id"
    exit
    ;;
  start)
    [ "$2" = --attach ]
    id="$3"
    set --
    kind=rootfs
    out_mount=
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
        *,target=/out) out_mount="$(mount_source "$arg")" ;;
      esac
      set -- "$@" "$arg"
    done < "$STUB_LOG_DIR/$id.args"
    if [ "${STUB_HOLD_DOCKER:-}" = "$kind" ]; then
      printf '%s\n' "$$" > "$STUB_LOG_DIR/$id.pid"
      printf '%s\0' "$out_mount" > "$STUB_LOG_DIR/$id.mount"
      printf 'ready\n'
      read -r release || true
      exit 92
    fi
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
    rm -- "$STUB_LOG_DIR/$id.args"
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
    [ -n "${STUB_DOCKER_LOCAL_PLATFORM:-}" ]
    printf '%s\n' "$STUB_DOCKER_LOCAL_PLATFORM"
    exit
    ;;
  pull)
    printf '%s\n' "${@:2}" > "$STUB_LOG_DIR/docker.pull"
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

func TestBuildImageSignalDuringStalledDockerCreateRetainsStage(t *testing.T) {
	t.Parallel()
	for _, sig := range terminationSignals {
		t.Run(sig.name, func(t *testing.T) {
			t.Parallel()
			b := newImageBuild(t)
			cmd := b.command("amd64", "STUB_HOLD_DOCKER_CREATE=yes", dockerTimeoutEnv)
			logPath := filepath.Join(b.logs, "wrapper.log")
			startLogged(t, cmd, logPath)
			waitForPIDFile(t, filepath.Join(b.logs, "docker-create.pid"))
			if err := cmd.Process.Signal(sig.signal); err != nil {
				t.Fatal(err)
			}
			requireExitCode(t, cmd, logPath, sig.status)
			requireStalledClientKilled(t, b.logs, "docker-create")
			requireOutputContains(t, logPath,
				"docker create did not finish within 1s",
				"could not remove the root file system build container; retaining",
			)
			if stages := pathsWithPrefix(t, b.out, ".ownsand-image-stage."); len(stages) != 1 {
				t.Fatalf("want one retained image stage, got %v", stages)
			}
		})
	}
}

func TestBuildKernelSignalDuringStalledDockerCreateRetainsStage(t *testing.T) {
	t.Parallel()
	for _, sig := range terminationSignals {
		t.Run(sig.name, func(t *testing.T) {
			t.Parallel()
			b := newKernelBuild(t)
			b.writeOutput("vmlinux", "previous kernel")
			b.writeOutput("vmlinux.config", "previous config")
			cmd := b.command(t.Context(), "./vmlinux", nil, "STUB_HOLD_DOCKER_CREATE=yes", dockerTimeoutEnv)
			logPath := filepath.Join(b.logs, "wrapper.log")
			startLogged(t, cmd, logPath)
			waitForPIDFile(t, filepath.Join(b.logs, "docker-create.pid"))
			if err := cmd.Process.Signal(sig.signal); err != nil {
				t.Fatal(err)
			}
			requireExitCode(t, cmd, logPath, sig.status)
			requireStalledClientKilled(t, b.logs, "docker-create")
			requireOutputContains(t, logPath,
				"docker create did not finish within 1s",
				"could not remove the kernel build container; retaining",
			)
			if stages := pathsWithPrefix(t, b.work, ".ownsand-kernel-stage."); len(stages) != 1 {
				t.Fatalf("want one retained kernel stage, got %v", stages)
			}
			b.requireOutputPair("previous kernel", "previous config")
		})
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

func TestBuildImageRejectsInvalidDockerTimeout(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"0", "-1", "1.5", "soon"} {
		t.Run(value, func(t *testing.T) {
			t.Parallel()
			b := newImageBuild(t)
			out, err := b.run("amd64", "OWNSAND_BUILD_DOCKER_TIMEOUT="+value)
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("want exit 2, got %v\n%s", err, out)
			}
			if !strings.Contains(out, "OWNSAND_BUILD_DOCKER_TIMEOUT must be a positive number of seconds") {
				t.Fatalf("missing diagnostic:\n%s", out)
			}
			b.requireNoStage()
		})
	}
}
