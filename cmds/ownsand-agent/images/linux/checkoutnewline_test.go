// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// stubGoRecordsCwd answers the host platform queries, which the scripts run
// in the caller's directory, records the working directory of every other call and then fails the build. The record ends in a "." marker
// so a trailing newline in the directory name is part of the observation.
const stubGoRecordsCwd = `#!/usr/bin/env bash
case "$*" in
  "env GOHOSTOS") echo linux; exit 0 ;;
  "env GOHOSTARCH") echo amd64; exit 0 ;;
esac
printf '%s.' "$PWD" >>"$STUB_LOG_DIR/go.cwd"
if [ "${1:-}" = env ]; then
  echo amd64
  exit 0
fi
exit 1
`

// newlineCheckout copies the build scripts into a fake checkout whose
// directory name ends in a newline and returns the checkout root and the
// directory of the copied scripts.
func newlineCheckout(t *testing.T) (checkout, scripts string) {
	t.Helper()
	checkout = filepath.Join(realPath(t, t.TempDir()), "checkout\n")
	scripts = filepath.Join(checkout, "cmds", "ownsand-agent", "images", "linux")
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(scripts, path)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
	// The root file system build installs the license of the guest helper
	// from the checkout.
	license, err := os.ReadFile(guestLicenseSource)
	if err != nil {
		t.Fatal(err)
	}
	guestDir := filepath.Join(checkout, "cmds", "ownsand-guest")
	if err := os.MkdirAll(guestDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(guestDir, "LICENSE"), license, 0o644); err != nil {
		t.Fatal(err)
	}
	return checkout, scripts
}

// requireGoCwd checks that every Go call of the scripts ran in the checkout.
func requireGoCwd(t *testing.T, logs, checkout string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(logs, "go.cwd"))
	if err != nil {
		t.Fatalf("Go did not run in the checkout %q: %v", checkout, err)
	}
	want := checkout + "."
	for _, got := range strings.SplitAfter(string(data), ".") {
		if got != "" && got != want {
			t.Fatalf("Go ran in %q, want %q", got, want)
		}
	}
}

func TestBuildImageUsesCheckoutNamedWithTrailingNewline(t *testing.T) {
	t.Parallel()
	checkout := "checkout\n"
	b := newImageBuildAt(t, "", checkout)
	if err := os.WriteFile(filepath.Join(b.dir, "bin", "go"), []byte(stubGoRecordsCwd), 0o755); err != nil {
		t.Fatal(err)
	}
	b.run("amd64", "STUB_LOG_DIR="+b.logs)
	requireGoCwd(t, b.logs, filepath.Join(b.dir, checkout))
}

func TestBuildKernelUsesCheckoutNamedWithTrailingNewline(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	checkout, scripts := newlineCheckout(t)
	b.script = filepath.Join(scripts, "build-kernel.sh")
	goStub := filepath.Join(b.stub, "go")
	if err := os.Remove(goStub); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goStub, []byte(stubGoRecordsCwd), 0o755); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(b.home, "cache")
	b.run(&cache)
	requireGoCwd(t, b.logs, checkout)
}

func TestBuildRootfsUsesCheckoutNamedWithTrailingNewline(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the root file system build runs on Linux")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skipf("bash is not available: %v", err)
	}
	b := newRootfsBuild(t)
	checkout, scripts := newlineCheckout(t)
	b.script = filepath.Join(scripts, "build-rootfs.sh")
	logs := filepath.Join(b.dir, "logs")
	if err := os.Mkdir(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b.dir, "bin", "go"), []byte(stubGoRecordsCwd), 0o755); err != nil {
		t.Fatal(err)
	}
	// An empty GOARCH makes the script ask Go in the checkout.
	b.run("GOARCH=", "STUB_LOG_DIR="+logs)
	requireGoCwd(t, logs, checkout)
}
