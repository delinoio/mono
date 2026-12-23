// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/internal/credstore"
)

// A filesystem error carries the configuration directory path as it is, so the
// cleanup warning must escape it like every other diagnostic.
func TestCleanupWarningEscapesNonprintableText(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Not run on Windows: the file system rejects control characters in a
		// name, and the credential load there also takes the lock.
		t.Skip("the fixture needs a control character in a path")
	}
	for command, args := range map[string]func(org string) []string{
		"org delete":   func(org string) []string { return []string{"org", "delete", org} },
		"member leave": func(org string) []string { return []string{"--org", org, "member", "leave"} },
	} {
		t.Run(command, func(t *testing.T) {
			f := newFixture(t)
			cfg := filepath.Join(t.TempDir(), "cfg\x1b[31m\u202e")
			if err := os.Rename(f.cfg, cfg); err != nil {
				t.Fatal(err)
			}
			f.cfg, f.env[EnvConfigDir] = cfg, cfg
			if command == "member leave" {
				becomeMember(t, f, f.org)
			}
			// A directory in place of the lock file makes the cleanup fail.
			lock := filepath.Join(cfg, credstore.LockFileName)
			if err := os.Remove(lock); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if err := os.Mkdir(lock, 0o700); err != nil {
				t.Fatal(err)
			}
			r := f.run("", args(f.org)...)
			if r.code != ExitOK {
				t.Fatalf("%s = %d, want %d: %q", command, r.code, ExitOK, r.stderr)
			}
			if !strings.Contains(r.stderr, "warning: could not clear the saved organization "+f.org+": ") ||
				!strings.Contains(r.stderr, `cfg\x1b[31m\u202e`) {
				t.Fatalf("stderr = %q, want the cleanup warning with the escaped path", r.stderr)
			}
			if strings.ContainsAny(r.stderr, "\x1b\u202e") {
				t.Fatalf("stderr = %q, want no raw nonprintable character", r.stderr)
			}
		})
	}
}
