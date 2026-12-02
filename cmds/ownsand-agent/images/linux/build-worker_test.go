// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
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
