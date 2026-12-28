// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// incompatibleModule is a go.mod that no installed toolchain satisfies. With
// GOTOOLCHAIN=local, every go command that runs in a directory below it fails.
const incompatibleModule = "module caller.example\n\ngo 1.999.0\n"

// callerToolchainEnv keeps the caller's module the only thing that can change
// which Go answers: it forbids toolchain downloads and a surrounding workspace.
var callerToolchainEnv = []string{"GOTOOLCHAIN=path", "GOWORK=off", "GOPROXY=off"}

// stubGoFailingHostQuery fails every go env call with status 7 while
// $STUB_FAIL_HOST_QUERY is set. It otherwise behaves like stubGo.
const stubGoFailingHostQuery = `#!/usr/bin/env bash
if [ "${1:-}" = env ] && [ -n "${STUB_FAIL_HOST_QUERY:-}" ]; then
  echo "stub go: cannot query the host platform" >&2
  exit 7
fi
` + "\n" // stubGo follows in installFailingHostQuery.

// installIncompatibleCaller writes a go.mod that the toolchain rejects into a
// new directory and returns it.
func installIncompatibleCaller(t *testing.T) string {
	t.Helper()
	caller := filepath.Join(realPath(t, t.TempDir()), "caller")
	if err := os.Mkdir(caller, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(caller, "go.mod"), []byte(incompatibleModule), 0o644); err != nil {
		t.Fatal(err)
	}
	// The fixture is only meaningful when the module really blocks go.
	probe := exec.Command("go", "env", "GOHOSTOS")
	probe.Dir = caller
	probe.Env = append(os.Environ(), callerToolchainEnv...)
	if out, err := probe.CombinedOutput(); err == nil {
		t.Fatalf("the caller module does not block go: %s", out)
	}
	return caller
}

func TestBuildImageIgnoresTheModuleOfTheCallerDirectory(t *testing.T) {
	t.Parallel()
	b := newImageBuild(t)
	caller := installIncompatibleCaller(t)
	cmd := b.command("arm64", callerToolchainEnv...)
	cmd.Dir = caller
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the build failed because of the module of the caller directory: %v\n%s", err, out)
	}
	b.requireImage("arm64")
	// The guest helper is built for the guest architecture, and the lock
	// helper, which the real go built, ran on the host.
	if got := strings.TrimSpace(b.readLog("go.goarch")); got != "arm64" {
		t.Fatalf("guest GOARCH = %q, want arm64", got)
	}
}

func TestBuildImageFailedHostQueryFailsBeforePublication(t *testing.T) {
	t.Parallel()
	b := newImageBuild(t)
	installFailingHostQuery(t, filepath.Join(b.dir, "bin", "go"), stubGo)
	sentinel := []byte("pre-existing\x00bytes\n")
	b.seedGuest(sentinel)
	b.seedImage("amd64")
	out, err := b.run("arm64", "STUB_FAIL_HOST_QUERY=yes")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("the build did not fail with the status of the query: %v\n%s", err, out)
	}
	if strings.Contains(out, "wrote ") {
		t.Fatalf("the failed build reported success:\n%s", out)
	}
	b.requireGuest(sentinel)
	b.requireImage("amd64")
	b.requireNoStage()
}

func TestBuildKernelIgnoresTheModuleOfTheCallerDirectory(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	// The relative output path and the relative cache path resolve against the
	// caller directory, not against the checkout that the query runs in.
	b.work = installIncompatibleCaller(t)
	out, err := b.runOutput("./vmlinux", nil, append([]string{"OWNSAND_KERNEL_CACHE=./cache"}, callerToolchainEnv...)...)
	if err != nil {
		t.Fatalf("the build failed because of the module of the caller directory: %v\n%s", err, out)
	}
	for _, name := range []string{"vmlinux", "vmlinux.config", "cache"} {
		if _, err := os.Stat(filepath.Join(b.work, name)); err != nil {
			t.Fatalf("the caller directory has no %s: %v", name, err)
		}
	}
}

func TestBuildKernelFailedHostQueryFailsBeforePublication(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	goStub := filepath.Join(b.stub, "go")
	realGo, err := os.Readlink(goStub)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(goStub); err != nil {
		t.Fatal(err)
	}
	installFailingHostQuery(t, goStub, "#!/usr/bin/env bash\nexec "+shellQuote(realGo)+" \"$@\"\n")
	b.writeOutput("vmlinux", "old-kernel")
	b.writeOutput("vmlinux.config", "old-config")
	out, err := b.run(nil, "STUB_FAIL_HOST_QUERY=yes")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("the build did not fail with the status of the query: %v\n%s", err, out)
	}
	if strings.Contains(out, "wrote ") {
		t.Fatalf("the failed build reported success:\n%s", out)
	}
	b.requireOutputPair("old-kernel", "old-config")
	b.requireNoStage()
}

// installFailingHostQuery writes at path a go command that fails the host
// platform query while $STUB_FAIL_HOST_QUERY is set and otherwise runs body,
// the script of the go command it replaces.
func installFailingHostQuery(t *testing.T, path, body string) {
	t.Helper()
	script := stubGoFailingHostQuery + strings.TrimPrefix(body, "#!/usr/bin/env bash\n")
	if err := writeFixtureScript(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// shellQuote quotes s as one word for a POSIX shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
