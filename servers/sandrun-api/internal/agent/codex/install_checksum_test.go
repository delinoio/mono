// SPDX-License-Identifier: FSL-1.1-ALv2

package codex

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// TestInstallScriptChecksumTool runs the Node.js bootstrap with only the
// checksum tool of each case on PATH. A guest without a tool must not be
// reported as an archive mismatch, and nothing may be extracted or installed
// unless the digest matches the pinned value.
func TestInstallScriptChecksumTool(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("installer fixture requires /bin/sh on a POSIX host")
	}
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skipf("installer fixture requires /bin/sh: %v", err)
	}
	// Redirect the loader paths so the script does not read the host's /lib.
	script := strings.ReplaceAll(InstallScript(sandrunv1.GuestOs_GUEST_OS_LINUX),
		"/lib/ld-musl-", `"$HOME"/ld-musl-`)
	sum := nodeSHA256["linux-x64"]
	wrong := strings.Repeat("0", len(sum))
	sha256sum := func(digest string) string { return `echo "` + digest + `  $1"` }
	shasum := func(digest string) string {
		return `[ "$1" = -a ] && [ "$2" = 256 ] || exit 8; echo "` + digest + `  $3"`
	}
	cases := map[string]struct {
		tool, body string
		code       int
		installed  bool
	}{
		"no checksum tool":   {code: 19},
		"sha256sum mismatch": {tool: "sha256sum", body: sha256sum(wrong), code: 13},
		"shasum mismatch":    {tool: "shasum", body: shasum(wrong), code: 13},
		"sha256sum match":    {tool: "sha256sum", body: sha256sum(sum), installed: true},
		"shasum match":       {tool: "shasum", body: shasum(sum), installed: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			tools := filepath.Join(home, "tools")
			if err := os.MkdirAll(tools, 0o755); err != nil {
				t.Fatal(err)
			}
			// The fixture PATH holds only these host tools and stubs.
			for _, name := range []string{"cut", "mktemp", "rm", "mkdir", "mv", "chmod"} {
				p, err := exec.LookPath(name)
				if err != nil {
					t.Skipf("installer fixture requires host tool %s: %v", name, err)
				}
				if err := os.Symlink(p, filepath.Join(tools, name)); err != nil {
					t.Fatal(err)
				}
			}
			stubs := map[string]string{
				"uname": `case "$1" in -s) echo Linux ;; -m) echo x86_64 ;; *) exit 1 ;; esac`,
				"curl":  `[ "$4" = -o ] || exit 8; : > "$5"`,
				"tar": `: > "$HOME/extracted"
mkdir -p "$4/bin" || exit 1
printf '#!/bin/sh\necho 24\n' > "$4/bin/node"
printf '#!/bin/sh\n: > "$HOME/installed"\nprintf "#!/bin/sh\\nexit 0\\n" > "$HOME/tools/codex"\nchmod +x "$HOME/tools/codex"\n' > "$4/bin/npm"
chmod +x "$4/bin/node" "$4/bin/npm"`,
			}
			if tc.tool != "" {
				stubs[tc.tool] = tc.body
			}
			for name, body := range stubs {
				if err := os.WriteFile(filepath.Join(tools, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("/bin/sh", "-c", script)
			cmd.Env = []string{"HOME=" + home, "PATH=" + tools, "TMPDIR=" + home}
			out, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if err != nil && !errors.As(err, &exitErr) {
				t.Fatalf("run installer fixture: %v", err)
			}
			if code := cmd.ProcessState.ExitCode(); code != tc.code || len(out) != 0 {
				t.Errorf("exit %d with output %q, want exit %d without output", code, out, tc.code)
			}
			for _, marker := range []string{"extracted", "installed"} {
				_, err := os.Stat(filepath.Join(home, marker))
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Fatal(err)
				}
				if got := err == nil; got != tc.installed {
					t.Errorf("%s = %t, want %t", marker, got, tc.installed)
				}
			}
		})
	}
	if msg := installCodes[19]; !strings.Contains(msg, "sha256sum") || !strings.Contains(msg, "shasum") {
		t.Errorf("message of exit 19 = %q, want one that names the missing tools", msg)
	}
}
