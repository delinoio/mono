// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/go/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

func TestRunDirectorySkipsUnpermittedWindowsVolumes(t *testing.T) {
	policy := Policy{directories: []permittedDirectory{
		{configured: `C:\work`, resolved: `C:\work`},
		{configured: `\\workspace.invalid\allowed\work`, resolved: `\\workspace.invalid\allowed\work`},
	}}
	for name, path := range map[string]string{
		"UNC":            `\\workspace.invalid\other\work`,
		"UNC slashes":    `//workspace.invalid/other/work`,
		"UNC device":     `\\?\UNC\workspace.invalid\other\work`,
		"local device":   `\\.\C:\work`,
		"extended drive": `\\?\C:\work`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := policy.requestDirectory(path, func(string) (string, error) {
				t.Fatal("unpermitted volume called the resolver")
				return "", nil
			})
			if got := agent.ProtoError(err).GetCode(); got != byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED {
				t.Errorf("got %v, want DIRECTORY_NOT_ALLOWED", got)
			}
		})
	}
}

func TestRunDirectoryResolvesPermittedWindowsVolumes(t *testing.T) {
	directory := permittedDirectory{
		configured: `\\alias.invalid\share\work`,
		resolved:   `\\workspace.invalid\share\work`,
	}
	policy := Policy{directories: []permittedDirectory{directory}}
	for _, path := range []string{`//ALIAS.invalid/share/work`, directory.resolved} {
		got, err := policy.requestDirectory(path, func(input string) (string, error) {
			if input != path {
				t.Errorf("resolved %q, want %q", input, path)
			}
			return directory.resolved, nil
		})
		if err != nil || got != directory.resolved {
			t.Errorf("%q: got (%q, %v), want (%q, nil)", path, got, err, directory.resolved)
		}
	}
}

func TestRunDirectoryChecksShareInWindowsDeviceVolumes(t *testing.T) {
	for _, prefix := range []string{`\\.\UNC`, `\\?\UNC`, `\??\UNC`} {
		t.Run(prefix, func(t *testing.T) {
			const allowed = `\workspace.invalid\allowed\work`
			configured := prefix + allowed
			policy := Policy{directories: []permittedDirectory{{configured: configured, resolved: `C:\work`}}}
			for _, suffix := range []string{`\workspace.invalid\other\work`, `\other.invalid\allowed\work`} {
				_, err := policy.requestDirectory(prefix+suffix, func(string) (string, error) {
					t.Fatal("unpermitted device UNC volume called the resolver")
					return "", nil
				})
				if got := agent.ProtoError(err).GetCode(); got != byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED {
					t.Errorf("got %v, want DIRECTORY_NOT_ALLOWED", got)
				}
			}
			for _, path := range []string{configured, filepath.ToSlash(configured), `D:\alias`} {
				got, err := policy.requestDirectory(path, func(input string) (string, error) {
					if input != path {
						t.Errorf("resolved %q, want %q", input, path)
					}
					return `C:\work`, nil
				})
				if err != nil || got != `C:\work` {
					t.Errorf("%q: got (%q, %v), want resolved directory", path, got, err)
				}
			}
		})
	}
}
