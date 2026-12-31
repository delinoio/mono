// SPDX-License-Identifier: Apache-2.0

package serve

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/go/byoa/agent"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"golang.org/x/sys/windows"
)

func TestRunPolicyWindowsJunctions(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	permitted := filepath.Join(root, "work")
	inside := filepath.Join(permitted, "inside")
	for _, path := range []string{inside, filepath.Join(root, "outside")} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, junction := range []struct{ link, target string }{
		{`work\inside-link`, `work\inside`},
		{`work\outside-link`, `outside`},
		{`configured-link`, `work`},
	} {
		cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/j", junction.link, junction.target)
		cmd.Dir = root
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("create junction %s: %v\n%s", junction.link, err, output)
		}
	}

	for _, base := range []string{permitted, filepath.Join(root, "configured-link")} {
		policy, err := NewPolicy([]string{base}, false)
		if err != nil {
			t.Fatal(err)
		}
		c := connect(t, policy).hello()
		c.send(startRun("outside", filepath.Join(permitted, "outside-link"), "ASK", "x", ""))
		c.expectError("outside", byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED)
		c.send(startRun("inside", filepath.Join(permitted, "inside-link"), "ASK", "x", ""))
		if got := c.receive().GetRunEvent().GetStarted(); got == nil {
			t.Fatal("did not start a run in the permitted junction target")
		}
		if got := c.receive().GetRun().GetOutcome(); got != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
			t.Fatalf("outcome = %v, want completed", got)
		}
		want, err := filepath.EvalSymlinks(inside)
		if err != nil {
			t.Fatal(err)
		}
		if got := c.driver.request.Directory; got != want {
			t.Errorf("driver directory = %q, want %q", got, want)
		}
	}
}

func TestRunPolicyWindowsDirectoryCase(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	permitted := filepath.Join(root, "work")
	distinct := filepath.Join(root, "wor\u212a")
	for _, path := range []string{permitted, distinct} {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	policy, err := NewPolicy([]string{permitted}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := connect(t, policy).hello()
	c.send(startRun("distinct", distinct, "ASK", "x", ""))
	c.expectError("distinct", byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED)
	c.send(startRun("case-alias", filepath.Join(root, "WORK"), "ASK", "x", ""))
	if got := c.receive().GetRunEvent().GetStarted(); got == nil {
		t.Fatal("did not start a run through a case variant of the permitted directory")
	}
	if got := c.receive().GetRun().GetOutcome(); got != byoav1.RunOutcome_RUN_OUTCOME_COMPLETED {
		t.Fatalf("outcome = %v, want completed", got)
	}
}

func TestRunDirectorySkipsUnpermittedWindowsVolumes(t *testing.T) {
	t.Parallel()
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
			_, err := policy.requestDirectory(path, func(string) (resolvedDirectory, error) {
				t.Fatal("unpermitted volume called the resolver")
				return resolvedDirectory{}, nil
			})
			if got := agent.ProtoError(err).GetCode(); got != byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED {
				t.Errorf("got %v, want DIRECTORY_NOT_ALLOWED", got)
			}
		})
	}
}

func TestRunDirectoryResolvesPermittedWindowsVolumes(t *testing.T) {
	t.Parallel()
	directory := permittedDirectory{
		configured: `\\alias.invalid\share\work`,
		resolved:   `\\workspace.invalid\share\work`,
	}
	policy := Policy{directories: []permittedDirectory{directory}}
	for _, path := range []string{`//ALIAS.invalid/share/work`, directory.resolved} {
		got, err := policy.requestDirectory(path, func(input string) (resolvedDirectory, error) {
			if input != path {
				t.Errorf("resolved %q, want %q", input, path)
			}
			return resolvedDirectory{canonical: directory.resolved, driverPath: directory.resolved}, nil
		})
		if err != nil || got != directory.resolved {
			t.Errorf("%q: got (%q, %v), want (%q, nil)", path, got, err, directory.resolved)
		}
	}
}

func TestRunDirectoryChecksShareInWindowsDeviceVolumes(t *testing.T) {
	t.Parallel()
	for _, prefix := range []string{`\\.\UNC`, `\\?\UNC`, `\??\UNC`} {
		t.Run(prefix, func(t *testing.T) {
			const allowed = `\workspace.invalid\allowed\work`
			configured := prefix + allowed
			policy := Policy{directories: []permittedDirectory{{configured: configured, resolved: `C:\work`}}}
			for _, suffix := range []string{`\workspace.invalid\other\work`, `\other.invalid\allowed\work`} {
				_, err := policy.requestDirectory(prefix+suffix, func(string) (resolvedDirectory, error) {
					t.Fatal("unpermitted device UNC volume called the resolver")
					return resolvedDirectory{}, nil
				})
				if got := agent.ProtoError(err).GetCode(); got != byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED {
					t.Errorf("got %v, want DIRECTORY_NOT_ALLOWED", got)
				}
			}
			for _, path := range []string{configured, filepath.ToSlash(configured), `D:\alias`} {
				got, err := policy.requestDirectory(path, func(input string) (resolvedDirectory, error) {
					if input != path {
						t.Errorf("resolved %q, want %q", input, path)
					}
					return resolvedDirectory{canonical: `C:\work`, driverPath: `C:\work`}, nil
				})
				if err != nil || got != `C:\work` {
					t.Errorf("%q: got (%q, %v), want resolved directory", path, got, err)
				}
			}
		})
	}
}

func TestWindowsDirectoryPaths(t *testing.T) {
	t.Parallel()
	const mapped = `Z:\work`
	for _, test := range []struct {
		finalPath string
		want      resolvedDirectory
	}{
		{`\\?\C:\work`, resolvedDirectory{canonical: `C:\work`, driverPath: `C:\work`}},
		{`\\?\C:\work.\child`, resolvedDirectory{canonical: `C:\work.\child`, driverPath: `\\?\C:\work.\child`}},
		{`\\?\UNC\workspace.invalid\share\work`, resolvedDirectory{canonical: `\\workspace.invalid\share\work`, driverPath: mapped}},
	} {
		got, err := windowsDirectoryPaths(test.finalPath, mapped)
		if err != nil || got != test.want {
			t.Errorf("%q: got (%+v, %v), want (%+v, nil)", test.finalPath, got, err, test.want)
		}
	}
}

func TestWindowsDirectoryResolutionUsesVolumeGUIDWhenDOSPathIsMissing(t *testing.T) {
	t.Parallel()
	const volume = `\\?\Volume{27cfe145-3685-4b73-a738-8cb5dd9ed67b}\`
	const otherVolume = `\\?\Volume{8c761c1e-4d9c-42af-bfa8-d88a14d6543b}\`
	const resolved = `Z:\work-link`
	const canonical = volume + "Work"
	calls := 0
	got, err := resolveWindowsDirectoryPaths(resolved, func(mode uint32) (string, error) {
		calls++
		switch {
		case calls == 1 && mode == normalizedDOSPath:
			return "", windows.ERROR_PATH_NOT_FOUND
		case calls == 2 && mode == normalizedGUIDPath:
			return canonical, nil
		default:
			t.Fatalf("unexpected final path call %d with flags %#x", calls, mode)
			return "", nil
		}
	})
	want := resolvedDirectory{canonical: canonical, driverPath: resolved}
	if err != nil || got != want {
		t.Fatalf("got (%+v, %v), want (%+v, nil)", got, err, want)
	}
	if !containsDirectory(volume, got.canonical) || containsDirectory(otherVolume, got.canonical) {
		t.Fatalf("incorrect volume containment for %q", got.canonical)
	}
}

func TestRunDirectoryRejectsWindowsNormalizationAccessDenied(t *testing.T) {
	t.Parallel()
	const mapped = `Z:\work`
	const canonical = `\\workspace.invalid\share\work`
	policy := Policy{directories: []permittedDirectory{{configured: mapped, resolved: canonical}}}
	for _, test := range []struct {
		path    string
		code    byoav1.ErrorCode
		message string
	}{
		{
			mapped,
			byoav1.ErrorCode_ERROR_CODE_INVALID_REQUEST,
			"working directory: Windows denied access while resolving the final directory path",
		},
		{
			`Z:\work-other`,
			byoav1.ErrorCode_ERROR_CODE_DIRECTORY_NOT_ALLOWED,
			"the host application does not permit this working directory",
		},
	} {
		got, err := policy.requestDirectory(test.path, func(path string) (resolvedDirectory, error) {
			return resolveWindowsDirectoryPaths(path, func(mode uint32) (string, error) {
				if mode != normalizedDOSPath {
					t.Fatalf("retried access denial with flags %#x", mode)
				}
				return "", windows.ERROR_ACCESS_DENIED
			})
		})
		failure := agent.ProtoError(err)
		if got != "" || failure.GetCode() != test.code || failure.GetMessage() != test.message {
			t.Errorf("%q: got (%q, %v), want %v with %q", test.path, got, failure, test.code, test.message)
		}
	}
}
