// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// TestMain removes every STUB_* variable from the test process environment.
// The helpers in this package start bash scripts against stub commands that
// read their scenario from STUB_* variables, and they build the script
// environment from os.Environ(). A STUB_* variable exported in the caller's
// shell would otherwise leak into every scenario and change its outcome. Each
// test selects its scenario by passing its own STUB_* values to the helper, so
// clearing the inherited ones here leaves the explicit scenarios unchanged.
// Doing it once for the package also covers a helper that a later change adds.
func TestMain(m *testing.M) {
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "STUB_") {
			if err := os.Unsetenv(name); err != nil {
				panic("unset inherited stub control: " + name)
			}
		}
	}
	os.Exit(m.Run())
}

// writeFixtureScript is os.WriteFile for a file that a test then executes.
//
// Executing a file that any process holds open for writing fails with ETXTBSY
// ("text file busy"). The write descriptor is close-on-exec, but a fork that
// a parallel test makes during the write copies it into a child that keeps it
// until its own exec. os/exec holds syscall.ForkLock for writing across each
// fork, so holding it for reading across open, write and close keeps every
// fork of this process out of that interval.
func writeFixtureScript(path string, data []byte, mode os.FileMode) error {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	return os.WriteFile(path, data, mode)
}

// On macOS the first launch of a new executable script can take several
// seconds, longer than the simulated Docker timeout or a signal fixture's
// readiness deadline. Run the fixture's no-op before starting those clocks.
// Remove this warm-up when first launch reliably fits the shortest deadline.
func warmImageStub(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS != "darwin" {
		return
	}
	if out, err := exec.CommandContext(t.Context(), path, "--warm-up").CombinedOutput(); err != nil {
		t.Fatalf("warm up %s: %v\n%s", path, err, out)
	}
}
