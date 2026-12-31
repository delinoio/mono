// SPDX-License-Identifier: FSL-1.1-ALv2

package packaging

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/service"
)

// Exercise the real Apple plist utility without authorizing a system install.
// Redirect all installation paths and replace the administrator tools in
// this test's private copy. Production has no test path or PATH override.
func TestPostinstallAdoptsServiceAndPreservesState(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("this test runs without privileges")
	}
	root := t.TempDir()
	lib := filepath.Join(root, "Library")
	state := filepath.Join(root, "custom state")
	helpers := filepath.Join(lib, "PrivilegedHelperTools")
	bin := filepath.Join(root, "bin")
	for _, dir := range []string{state, helpers, bin, filepath.Join(lib, "LaunchDaemons")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, content string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	stub := func(name, body string) { write(filepath.Join(bin, name), "#!/bin/bash\nset -eu\n"+body+"\n", 0700) }
	stub("uname", "echo arm64")
	stub("launchctl", `case "$1" in print) exit 1;; enable|bootstrap) ;; *) exit 1;; esac`)
	stub("stat", `if [[ "$3" == /dev/console ]]; then echo 501; elif [[ "$2" == %u ]]; then echo 0; else /usr/bin/stat "$@"; fi`)
	stub("codesign", `if [[ "$1" == -dv ]]; then echo TeamIdentifier=ABCD123456; fi`)
	write(filepath.Join(root, "ownsand-agent"), "#!/bin/bash\necho 0.9.0\n", 0700)
	write(filepath.Join(root, "uninstall"), "#!/bin/bash\nexit 1\n", 0700)
	plist := filepath.Join(lib, "LaunchDaemons", service.LaunchdLabel+".plist")
	definition, err := service.LaunchdDaemon(filepath.Join(root, "old"), []string{"OWNSAND_AGENT_STATE_DIR=" + state})
	if err != nil {
		t.Fatal(err)
	}
	write(plist, definition, 0600)
	write(filepath.Join(state, "identity.json"), "preserve", 0600)
	raw, err := os.ReadFile("macos/postinstall")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.NewReplacer("/Library/", "$FIXTURE/Library/", "PATH=/usr/bin", "PATH=$FIXTURE/bin:/usr/bin").Replace(string(raw))
	post := filepath.Join(root, "postinstall")
	write(post, script, 0700)
	run := func(allowed bool) {
		t.Helper()
		cmd := exec.Command(post, "-", "-", "/")
		cmd.Env = append(os.Environ(), "FIXTURE="+root)
		output, err := cmd.CombinedOutput()
		if (err == nil) != allowed {
			t.Fatalf("allowed=%v: %v %s", allowed, err, output)
		}
	}
	run(true)
	owner := filepath.Join(state, "desktop-owner")
	if b, err := os.ReadFile(owner); err != nil || string(b) != "501\n" {
		t.Fatalf("initial grant %q: %v", b, err)
	}
	write(owner, "502\n", 0600)
	run(true)
	if err := os.Remove(plist); err != nil {
		t.Fatal(err)
	}
	run(true)
	for path, want := range map[string]string{owner: "502\n", filepath.Join(state, "identity.json"): "preserve"} {
		if b, err := os.ReadFile(path); err != nil || string(b) != want {
			t.Fatalf("%s: %q, %v", path, b, err)
		}
	}
	// An indexed plist replacement can shift the old executable to argv[1].
	args, err := exec.Command("/usr/bin/plutil", "-extract", "ProgramArguments.1", "raw", plist).Output()
	if err != nil || strings.TrimSpace(string(args)) != "run" {
		t.Fatalf("invalid daemon arguments %q: %v", args, err)
	}
	write(filepath.Join(state, "status.json"), `{"agent_version":"0.10.0"}`, 0600)
	run(false)
}
