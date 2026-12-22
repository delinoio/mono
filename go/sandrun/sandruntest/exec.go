// SPDX-License-Identifier: Apache-2.0

package sandruntest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// execAnchorError reports that the fixture cannot start the helper that owns a
// command's process group. It is a fixture setup failure on the test host, not
// a failure of the requested program, so it deliberately does not unwrap to
// exec.ErrNotFound, fs.ErrNotExist or fs.ErrPermission: the exec fixture must
// not report it as PROGRAM_NOT_FOUND or PERMISSION_DENIED.
type execAnchorError struct {
	anchor string
	err    error
}

func (e *execAnchorError) Error() string {
	return fmt.Sprintf("sandruntest: cannot start the process group anchor %q: %v", e.anchor, e.err)
}

// asExecAnchorError wraps err as an anchor failure unless it already is one.
func asExecAnchorError(anchor string, err error) error {
	var anchorErr *execAnchorError
	if errors.As(err, &anchorErr) {
		return err
	}
	return &execAnchorError{anchor: anchor, err: err}
}

func newExecCommand(ctx context.Context, args []string, requestEnv map[string]string) *exec.Cmd {
	env := os.Environ()
	pathExt := os.Getenv("PATHEXT")
	var searchPath string
	var hasSearchPath, hasPathExt bool
	keys := maps.Keys(requestEnv)
	if runtime.GOOS == "windows" {
		// Match the OwnSand guest. The last spelling wins in both lookup
		// and the child environment after os/exec removes duplicates.
		keys = slices.Values(slices.Sorted(keys))
	}
	for key := range keys {
		value := requestEnv[key]
		env = append(env, key+"="+value)
		switch {
		case key == "PATH" || runtime.GOOS == "windows" && strings.EqualFold(key, "PATH"):
			searchPath, hasSearchPath = value, true
		case runtime.GOOS == "windows" && strings.EqualFold(key, "PATHEXT"):
			pathExt, hasPathExt = value, true
		}
	}

	program := args[0]
	var err error
	if !hasSearchPath && hasPathExt {
		// A request that overrides only PATHEXT still needs the fake to pick
		// the executable by that PATHEXT, as the OwnSand guest does.
		// CommandContext would apply the host PATHEXT, so resolve the name
		// against the inherited process PATH ourselves. Only Windows sets
		// hasPathExt.
		searchPath, hasSearchPath = os.Getenv("PATH"), true
	}
	if hasSearchPath && program != "" && !hasProgramPath(program) {
		// CommandContext uses the host PATH for bare names. Resolve the name
		// first so each request can supply its own search path.
		program, err = lookupRequestProgram(program, searchPath, pathExt, noCurrentDirectoryLookup(env))
		// Workaround: on Windows, CommandContext runs its own extension lookup
		// on an absolute path, with the PATHEXT of the test process and not of
		// the request. A selected file without an extension (possible when the
		// request PATHEXT lists no extension) then makes the start fail as not
		// found, or runs a sibling such as "tool.exe" instead. A final dot
		// makes the empty extension explicit, and the Win32 path normalization
		// drops it, so the process starts from the selected file, as in the
		// OwnSand guest. This applies only to a successful request lookup
		// (always absolute on Windows), never to explicit command paths. Remove
		// it when os/exec offers a public way to start a resolved path without
		// a second lookup.
		if err == nil && runtime.GOOS == "windows" && filepath.Ext(program) == "" {
			program += "."
		}
	}
	cmd := exec.CommandContext(ctx, program, args[1:]...)
	cmd.Args[0] = args[0]
	if err != nil {
		cmd.Err = err
	}
	cmd.Env = env
	return cmd
}

func hasProgramPath(name string) bool {
	if runtime.GOOS == "windows" {
		return strings.ContainsAny(name, `:\/`)
	}
	return strings.ContainsRune(name, '/')
}

// noCurrentDirectoryEnvKey is the Windows environment variable that disables
// the implicit current-directory lookup, as in the OwnSand guest and
// NeedCurrentDirectoryForExePath. Any value, including an empty one, disables
// the lookup.
const noCurrentDirectoryEnvKey = "NoDefaultCurrentDirectoryInExePath"

// noCurrentDirectoryLookup reports whether the effective child environment
// (the process environment followed by the request entries, in KEY=VALUE form)
// contains noCurrentDirectoryEnvKey. Windows environment names are
// case-insensitive.
func noCurrentDirectoryLookup(env []string) bool {
	for _, entry := range env {
		if key, _, found := strings.Cut(entry, "="); found && strings.EqualFold(key, noCurrentDirectoryEnvKey) {
			return true
		}
	}
	return false
}

// lookupRequestProgram resolves a bare name against searchPath. On Windows the
// guest checks the current directory before PATH unless noCurrentDir is set;
// other platforms ignore noCurrentDir.
func lookupRequestProgram(name, searchPath, pathExt string, noCurrentDir bool) (string, error) {
	dirs := filepath.SplitList(searchPath)
	var extensions []string
	if runtime.GOOS == "windows" {
		if !noCurrentDir {
			// The Windows guest checks the current directory before PATH
			// unless NoDefaultCurrentDirectoryInExePath is present.
			dirs = append([]string{"."}, dirs...)
		}
		if pathExt == "" {
			pathExt = ".com;.exe;.bat;.cmd"
		}
		for ext := range strings.SplitSeq(strings.ToLower(pathExt), ";") {
			if ext == "" {
				continue
			}
			if ext[0] != '.' {
				ext = "." + ext
			}
			extensions = append(extensions, ext)
		}
	}
	var relative string
	for _, dir := range dirs {
		// The Windows guest skips empty PATH entries. Joining one with name
		// would search the current directory even when noCurrentDir is set.
		// An empty POSIX entry means the current directory, so keep it there.
		if dir == "" && runtime.GOOS == "windows" {
			continue
		}
		candidate := filepath.Join(dir, name)
		path := findRequestProgram(candidate, extensions)
		if path == "" {
			continue
		}
		if relative != "" {
			// An explicit PATH entry may select the same file that a
			// relative entry already selected, as in the Windows guest.
			relativeInfo, relativeErr := os.Lstat(relative)
			pathInfo, pathErr := os.Lstat(path)
			if relativeErr != nil || pathErr != nil || !os.SameFile(relativeInfo, pathInfo) {
				break
			}
		}
		if filepath.IsAbs(path) {
			return path, nil
		}
		if runtime.GOOS != "windows" {
			return "", &exec.Error{Name: name, Err: exec.ErrDot}
		}
		if relative == "" {
			relative = path
		}
	}
	if relative != "" {
		return "", &exec.Error{Name: name, Err: exec.ErrDot}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

func findRequestProgram(path string, extensions []string) string {
	if runtime.GOOS != "windows" {
		if !filepath.IsAbs(path) {
			path = "./" + path
		}
		// An explicit path lets LookPath check execute permissions without
		// consulting the host PATH.
		resolved, _ := exec.LookPath(path)
		return resolved
	}
	isFile := func(candidate string) bool {
		info, err := os.Stat(candidate)
		return err == nil && !info.IsDir()
	}
	if (filepath.Ext(path) != "" || len(extensions) == 0) && isFile(path) {
		return path
	}
	for _, ext := range extensions {
		if candidate := path + ext; isFile(candidate) {
			return candidate
		}
	}
	return ""
}
