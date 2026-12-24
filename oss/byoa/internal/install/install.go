// SPDX-License-Identifier: Apache-2.0

// Package install finds the program of an agent and its version.
package install

import (
	"context"
	"errors"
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
	"github.com/delinoio/mono/oss/byoa/agent"
	"github.com/delinoio/mono/oss/byoa/internal/process"
	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
)

// versionTimeout limits `<command> --version`.
const versionTimeout = 15 * time.Second

// maxVersionOutput limits the output that is searched for a version.
const maxVersionOutput = 4 << 10

// versionPattern also finds a version after the letter v.
var versionPattern = regexp.MustCompile(`(?:^|[^0-9.])(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)`)

// Finder finds one program.
type Finder struct {
	// Command is the name of the program without a file extension.
	Command string
	// Selected is the path that the user selected. It wins over every other
	// path. Empty when the user selected none.
	Selected string
	// HomeDirs are the installation directories of the vendor, relative to the
	// home directory of the user.
	HomeDirs []string
	// MinimumVersion is the oldest supported version.
	MinimumVersion string

	mu     sync.Mutex
	cached Installation
}

// Installation is one file on the disk with its version. Two equal values
// mean that the program did not change.
type Installation struct {
	Path     string
	Size     int64
	Modified time.Time
	// Version is empty when the program did not report one.
	Version string
}

// Find returns the installed program. The error has the code
// AGENT_NOT_INSTALLED when no program exists.
func (f *Finder) Find(ctx context.Context) (Installation, error) {
	path := f.locate()
	if path == "" {
		return Installation{}, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_NOT_INSTALLED, "%s is not installed", f.Command)
	}
	// An update usually replaces the target of a link, so compare the target.
	info, err := os.Stat(path)
	if err != nil {
		return Installation{}, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_NOT_INSTALLED, "%s is not readable", f.Command)
	}
	found := Installation{Path: path, Size: info.Size(), Modified: info.ModTime()}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cached.Version != "" && f.cached.same(found) {
		return f.cached, nil
	}
	found.Version = readVersion(ctx, path)
	if found.Version != "" {
		f.cached = found
	}
	return found, ctx.Err()
}

func (i Installation) same(other Installation) bool {
	return i.Path == other.Path && i.Size == other.Size && i.Modified.Equal(other.Modified)
}

// Supported reports whether BYOA supports the version. An unknown version is
// not supported, because the driver cannot rely on its messages.
func (f *Finder) Supported(i Installation) bool {
	order, err := semver.CompareStrings(i.Version, f.MinimumVersion)
	return err == nil && order >= 0
}

// FindSupported is Find with the error AGENT_INCOMPATIBLE for an old version.
func (f *Finder) FindSupported(ctx context.Context) (Installation, error) {
	found, err := f.Find(ctx)
	if err != nil {
		return found, err
	}
	if !f.Supported(found) {
		return found, agent.Errorf(byoav1.ErrorCode_ERROR_CODE_AGENT_INCOMPATIBLE, "%s %s is not supported; the minimum version is %s", f.Command, found.Version, f.MinimumVersion)
	}
	return found, nil
}

func (f *Finder) locate() string {
	if f.Selected != "" {
		return executable(f.Selected)
	}
	if path, err := exec.LookPath(f.Command); err == nil {
		if absolute, err := filepath.Abs(path); err == nil {
			return absolute
		}
	}
	for _, dir := range f.directories() {
		if path := executable(filepath.Join(dir, f.Command)); path != "" {
			return path
		}
	}
	return ""
}

// executable returns path, with a file extension of PATHEXT on Windows, when
// the file is executable.
func executable(path string) string {
	if !filepath.IsAbs(path) {
		return ""
	}
	found, err := exec.LookPath(path)
	if err != nil {
		return ""
	}
	return found
}

func (f *Finder) directories() []string {
	home, err := os.UserHomeDir()
	var dirs []string
	if err == nil {
		for _, dir := range f.HomeDirs {
			dirs = append(dirs, filepath.Join(home, filepath.FromSlash(dir)))
		}
	}
	return append(dirs, commonDirectories(home)...)
}

// commonDirectories are the directories of the usual package managers. An
// application that the desktop starts on macOS does not get them in PATH.
func commonDirectories(home string) []string {
	var dirs []string
	inHome := func(names ...string) {
		if home == "" {
			return
		}
		for _, name := range names {
			dirs = append(dirs, filepath.Join(home, filepath.FromSlash(name)))
		}
	}
	inHome(".local/bin", ".bun/bin", ".volta/bin", ".npm-global/bin", "bin")
	if runtime.GOOS == "windows" {
		if data := os.Getenv("APPDATA"); data != "" {
			dirs = append(dirs, filepath.Join(data, "npm"))
		}
		if data := os.Getenv("LOCALAPPDATA"); data != "" {
			dirs = append(dirs, filepath.Join(data, "Microsoft", "WinGet", "Links"), filepath.Join(data, "pnpm"))
		}
		inHome("scoop/shims")
		return dirs
	}
	inHome("Library/pnpm", ".local/share/pnpm")
	return append(dirs, "/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin", "/usr/bin")
}

// Env returns the environment for a program of the installation. PATH also
// has the directory of the program and the common directories, because a
// program can be a script that needs an interpreter such as Node.js.
func Env(path string, extra ...string) []string {
	home, _ := os.UserHomeDir()
	dirs := filepath.SplitList(os.Getenv("PATH"))
	add := func(dir string) {
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	add(filepath.Dir(path))
	if target, err := filepath.EvalSymlinks(path); err == nil {
		add(filepath.Dir(target))
	}
	for _, dir := range commonDirectories(home) {
		add(dir)
	}
	env := append(os.Environ(), "PATH="+strings.Join(dirs, string(os.PathListSeparator)))
	return append(env, extra...)
}

func readVersion(ctx context.Context, path string) string {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	output, err := process.Output(ctx, process.Options{Path: path, Args: []string{"--version"}, Env: Env(path)}, maxVersionOutput)
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return ""
		}
	}
	match := versionPattern.FindSubmatch(output)
	if match == nil {
		return ""
	}
	return string(match[1])
}

// Status returns the installation part of an agent status. The login state is
// unknown until the driver reads it.
func (f *Finder) Status(ctx context.Context, id byoav1.Agent) *byoav1.AgentStatus {
	status := &byoav1.AgentStatus{
		Agent:          id,
		InstallState:   byoav1.InstallState_INSTALL_STATE_NOT_INSTALLED,
		MinimumVersion: f.MinimumVersion,
		LoginState:     byoav1.LoginState_LOGIN_STATE_UNKNOWN,
	}
	found, err := f.Find(ctx)
	if err != nil {
		return status
	}
	status.Version = found.Version
	status.InstallState = byoav1.InstallState_INSTALL_STATE_INCOMPATIBLE
	if f.Supported(found) {
		status.InstallState = byoav1.InstallState_INSTALL_STATE_INSTALLED
	}
	return status
}
