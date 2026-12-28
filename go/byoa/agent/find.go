// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/delinoio/mono/internal/semver"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// Executable is an installed program. Two values are equal as long as the file
// has not changed.
type Executable struct {
	Path     string
	size     int64
	modified time.Time
}

// Program finds the executable of an agent and reads its version.
type Program struct {
	Agent byoav1.Agent
	// Name is the command name without an extension.
	Name string
	// Minimum is the oldest supported version.
	Minimum string
	// Override is the path that the user selected. When it is set, no other
	// path is used.
	Override string
	Log      *slog.Logger

	mu      sync.Mutex
	known   Executable
	version string
}

// Find searches the selected path, PATH and the known installation
// directories, in this order.
func (p *Program) Find() (Executable, bool) {
	if p.Override != "" {
		return inspect(p.Override)
	}
	if found, ok := search(filepath.SplitList(os.Getenv("PATH")), p.Name); ok {
		return found, true
	}
	return search(installDirectories(), p.Name)
}

// search returns the first usable program with this name in the directories. It
// asks for one directory at a time: LookPath with a bare name stops at its first
// match, so a match in the current directory would hide all later ones.
func search(directories []string, name string) (Executable, bool) {
	for _, directory := range directories {
		// A relative or empty entry refers to the current directory, which must
		// not select a program.
		if !filepath.IsAbs(directory) {
			continue
		}
		// With a directory in the name, LookPath still checks that the file is
		// executable and applies PATHEXT on Windows.
		if path, err := exec.LookPath(filepath.Join(directory, name)); err == nil {
			if found, ok := inspect(path); ok {
				return found, true
			}
		}
	}
	return Executable{}, false
}

func inspect(path string) (Executable, bool) {
	if !filepath.IsAbs(path) {
		return Executable{}, false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return Executable{}, false
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return Executable{}, false
	}
	return Executable{Path: path, size: info.Size(), modified: info.ModTime()}, true
}

var versionPattern = regexp.MustCompile(`\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?`)

// Version returns the cached version of the executable or probes it on a cache
// miss. The result is empty when the version is unknown.
func (p *Program) Version(ctx context.Context, executable Executable) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.known == executable {
		return p.version
	}
	return p.readVersion(ctx, executable)
}

// RefreshVersion reads the version again and updates the cache. A launcher
// can select another version without changing the executable file.
func (p *Program) RefreshVersion(ctx context.Context, executable Executable) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.readVersion(ctx, executable)
}

// readVersion runs with p.mu held.
func (p *Program) readVersion(ctx context.Context, executable Executable) string {
	output, _, err := Output(ctx, executable.Path, "--version")
	version := versionPattern.FindString(output)
	if ctx.Err() != nil {
		// The caller stopped the command, so its result says nothing.
		return ""
	}
	if err != nil {
		version = ""
	}
	if version == "" {
		p.Log.Warn("agent_version_unknown", "agent", p.Agent.String())
	}
	p.known, p.version = executable, version
	return version
}

// Installation is the result of Program.Inspect.
type Installation struct {
	Executable Executable
	State      byoav1.InstallState
	Version    string
}

// Inspect reports whether byoa can use the installed program.
func (p *Program) Inspect(ctx context.Context) Installation {
	executable, found := p.Find()
	if !found {
		return Installation{State: byoav1.InstallState_INSTALL_STATE_NOT_INSTALLED}
	}
	result := Installation{
		Executable: executable,
		State:      byoav1.InstallState_INSTALL_STATE_INSTALLED,
		Version:    p.Version(ctx, executable),
	}
	if p.CheckMinimum(result.Version) != nil {
		result.State = byoav1.InstallState_INSTALL_STATE_INCOMPATIBLE
	}
	return result
}

// Require returns the executable or the error that explains why byoa cannot
// use it.
func (p *Program) Require(ctx context.Context) (Executable, error) {
	executable, err := p.requireExecutable()
	if err != nil {
		return Executable{}, err
	}
	if err := p.CheckMinimum(p.Version(ctx, executable)); err != nil {
		return Executable{}, err
	}
	return executable, nil
}

func (p *Program) requireExecutable() (Executable, error) {
	executable, found := p.Find()
	if !found {
		return Executable{}, Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_NOT_INSTALLED, "%s is not installed", p.Name)
	}
	return executable, nil
}

// CheckMinimum rejects a known version older than the supported minimum.
func (p *Program) CheckMinimum(version string) error {
	if order, err := semver.CompareStrings(version, p.Minimum); err == nil && order < 0 {
		return Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_INCOMPATIBLE,
			"%s %s is older than %s", p.Name, version, p.Minimum)
	}
	return nil
}

// NewStatus returns the status of an installation with an unknown login.
func (p *Program) NewStatus(installation Installation) *byoav1.AgentStatus {
	return &byoav1.AgentStatus{
		Agent:          p.Agent,
		InstallState:   installation.State,
		Version:        installation.Version,
		MinimumVersion: p.Minimum,
		LoginState:     byoav1.LoginState_LOGIN_STATE_UNKNOWN,
	}
}

// installDirectories are the directories of the official installers and the
// common package managers. A desktop application on macOS does not get the
// PATH of the user's shell, so PATH alone is not sufficient.
func installDirectories() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	var directories []string
	add := func(base string, elements ...string) {
		if base != "" {
			directories = append(directories, filepath.Join(append([]string{base}, elements...)...))
		}
	}
	if runtime.GOOS == "windows" {
		add(os.Getenv("APPDATA"), "npm")
		add(os.Getenv("LOCALAPPDATA"), "Microsoft", "WinGet", "Links")
		add(os.Getenv("LOCALAPPDATA"), "Programs", "OpenAI", "Codex", "bin")
		add(os.Getenv("LOCALAPPDATA"), "agy", "bin")
	}
	add(home, ".local", "bin")
	add(home, ".grok", "bin")
	add(home, ".opencode", "bin")
	add(home, ".bun", "bin")
	add(home, ".volta", "bin")
	add(home, ".npm-global", "bin")
	add(home, ".local", "share", "mise", "shims")
	add(home, ".asdf", "shims")
	add(home, ".local", "share", "fnm", "aliases", "default", "bin")
	add(home, "Library", "Application Support", "fnm", "aliases", "default", "bin")
	if runtime.GOOS != "windows" {
		directories = append(directories, "/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin")
	}
	if home != "" {
		// nvm has one directory for each Node.js version. Prefer the newest.
		versions, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "v*", "bin"))
		slices.SortFunc(versions, func(a, b string) int {
			order, err := semver.CompareStrings(filepath.Base(filepath.Dir(b)), filepath.Base(filepath.Dir(a)))
			if err != nil {
				return strings.Compare(b, a)
			}
			return order
		})
		directories = append(directories, versions...)
	}
	return directories
}

// environment returns the environment of an agent process. PATH gets the
// directory of the executable and the known installation directories, because
// an agent from npm is a script that needs `node` from the same place.
func environment(executable string, extra []string) []string {
	path := []string{filepath.Dir(executable)}
	if current := os.Getenv("PATH"); current != "" {
		path = append(path, current)
	}
	path = append(path, installDirectories()...)
	result := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(name, "PATH")
	})
	result = append(result, "PATH="+strings.Join(path, string(os.PathListSeparator)))
	return append(result, extra...)
}
