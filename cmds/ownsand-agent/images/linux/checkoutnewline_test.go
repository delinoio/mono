// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// stubGoRecordsCwd answers the host platform queries, which the scripts run
// in the caller's directory, records the working directory of every other call
// and then fails the build. Each record ends in a NUL byte, which a path cannot
// contain, so a trailing newline or a period in the directory name is part of
// the observation and never splits a record.
const stubGoRecordsCwd = `#!/usr/bin/env bash
case "$*" in
  "env GOHOSTOS") echo linux; exit 0 ;;
  "env GOHOSTARCH") echo amd64; exit 0 ;;
esac
printf '%s\0' "$PWD" >>"$STUB_LOG_DIR/go.cwd"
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

// checkGoCwd reports an error unless every Go call of the scripts ran in the
// checkout. It compares each NUL-terminated record byte for byte.
func checkGoCwd(logs, checkout string) error {
	data, err := os.ReadFile(filepath.Join(logs, "go.cwd"))
	if err != nil {
		return fmt.Errorf("the go command did not run in the checkout %q: %w", checkout, err)
	}
	records := strings.Split(string(data), "\x00")
	// The last record is empty because every record ends in a NUL byte.
	if records[len(records)-1] != "" {
		return fmt.Errorf("the go log %q does not end in a NUL byte", data)
	}
	records = records[:len(records)-1]
	if len(records) == 0 {
		return fmt.Errorf("the go command did not run in the checkout %q: the log has no record", checkout)
	}
	for _, got := range records {
		if got != checkout {
			return fmt.Errorf("the go command ran in %q, want %q", got, checkout)
		}
	}
	return nil
}

// requireGoCwd checks that every Go call of the scripts ran in the checkout.
func requireGoCwd(t *testing.T, logs, checkout string) {
	t.Helper()
	if err := checkGoCwd(logs, checkout); err != nil {
		t.Fatal(err)
	}
}

func TestCheckGoCwdComparesWholeRecords(t *testing.T) {
	t.Parallel()
	checkout := "/tmp/dotted.dir/checkout\n"
	for name, tc := range map[string]struct {
		log     string
		wantErr bool
	}{
		"correct records with periods and a newline": {log: checkout + "\x00" + checkout + "\x00"},
		"wrong directory":          {log: checkout + "\x00/tmp/dotted.dir/other\n\x00", wantErr: true},
		"missing trailing newline": {log: "/tmp/dotted.dir/checkout\x00", wantErr: true},
		"unterminated record":      {log: checkout, wantErr: true},
		"empty log":                {log: "", wantErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			logs := t.TempDir()
			if err := os.WriteFile(filepath.Join(logs, "go.cwd"), []byte(tc.log), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := checkGoCwd(logs, checkout); (err != nil) != tc.wantErr {
				t.Fatalf("checkGoCwd error = %v, want error: %t", err, tc.wantErr)
			}
		})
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
