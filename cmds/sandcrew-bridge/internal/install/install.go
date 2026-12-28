// SPDX-License-Identifier: Apache-2.0

// Package install finds or installs the pinned agent components of a vendor:
// the runtime (Node.js) from its official archive, verified by SHA-256
// before extraction, and the ACP adapter with `npm ci --ignore-scripts` and
// the embedded package-lock.json, which verifies the integrity of every
// package. The owning contract is
// docs/cmds-sandcrew-bridge-foundation.md#pinned-agent-installation.
package install

import (
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/pins"
	"github.com/delinoio/mono/internal/backoff"
	"github.com/delinoio/mono/internal/fsutil"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

// Attempts is the number of download attempts of one component.
const Attempts = 3

// DownloadBudget limits the downloads of one start.
const DownloadBudget = 10 * time.Minute

// versionTimeout limits a `--version` check of a preinstalled runtime.
const versionTimeout = 10 * time.Second

// markerName is the file that marks a complete installation directory. It
// holds the SHA-256 of the archive or the lockfile that the directory was
// installed from.
const markerName = ".sandcrew-installed"

// Error is an installation failure with the bridge error kind that it
// produces: AGENT_INSTALL_FAILED or CHECKSUM_MISMATCH.
type Error struct {
	Kind sandcrewv1.BridgeErrorKind
	Err  error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func installFailed(format string, args ...any) *Error {
	return &Error{Kind: sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED, Err: fmt.Errorf(format, args...)}
}

func checksumMismatch(format string, args ...any) *Error {
	return &Error{Kind: sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CHECKSUM_MISMATCH, Err: fmt.Errorf(format, args...)}
}

// Runner runs a command and returns its combined output.
type Runner interface {
	Run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error)
}

// ExecRunner runs commands with os/exec.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	return cmd.CombinedOutput()
}

// Installer installs the components of one vendor into AgentsDir.
type Installer struct {
	// AgentsDir is `<state>/agents`.
	AgentsDir string
	Target    pins.Target
	Pins      *pins.Pins
	HTTP      *http.Client
	Runner    Runner
	// LookPath finds a preinstalled runtime. Defaults to exec.LookPath.
	LookPath func(string) (string, error)
	// Environ is the base environment of npm. Defaults to os.Environ.
	Environ func() []string
	Logger  *slog.Logger
	// BackoffMin and BackoffMax bound the delay between attempts.
	// Default 2s and 30s.
	BackoffMin, BackoffMax time.Duration
	// Budget limits the downloads. Defaults to DownloadBudget.
	Budget time.Duration
}

// Result describes the installed agent.
type Result struct {
	// RuntimePath is the runtime executable (node).
	RuntimePath string
	// AdapterEntry is the script that starts the ACP adapter.
	AdapterEntry string
	// RuntimePreinstalled and AdapterPreinstalled report whether the image
	// already contained the pinned version.
	RuntimePreinstalled bool
	AdapterPreinstalled bool
}

func (i *Installer) defaults() {
	if i.HTTP == nil {
		i.HTTP = http.DefaultClient
	}
	if i.Runner == nil {
		i.Runner = ExecRunner{}
	}
	if i.LookPath == nil {
		i.LookPath = exec.LookPath
	}
	if i.Environ == nil {
		i.Environ = os.Environ
	}
	if i.Logger == nil {
		i.Logger = slog.New(slog.DiscardHandler)
	}
	if i.BackoffMin == 0 {
		i.BackoffMin = 2 * time.Second
	}
	if i.BackoffMax == 0 {
		i.BackoffMax = 30 * time.Second
	}
	if i.Budget == 0 {
		i.Budget = DownloadBudget
	}
}

// Install finds or installs the runtime and the adapter of vendor. The
// returned error is an *Error.
func (i *Installer) Install(ctx context.Context, vendor sandcrewv1.AgentVendor) (Result, error) {
	i.defaults()
	spec, ok := i.Pins.Vendor(vendor)
	if !ok {
		return Result{}, installFailed("no pinned agent for %s", vendor)
	}
	if !spec.Supports(i.Target) {
		return Result{}, installFailed("%s has no pinned agent for %s", vendor, i.Target)
	}
	runtimePins := i.Pins.Runtimes[spec.Runtime]
	archive, ok := runtimePins.Targets[i.Target]
	if !ok {
		return Result{}, installFailed("runtime %s has no archive for %s", spec.Runtime, i.Target)
	}
	ctx, cancel := context.WithTimeout(ctx, i.Budget)
	defer cancel()

	var result Result
	runtimeRoot, preinstalled := i.findRuntime(ctx, runtimePins, archive)
	if preinstalled {
		result.RuntimePreinstalled = true
		i.Logger.Info("using preinstalled runtime", "runtime", spec.Runtime, "version", runtimePins.Version)
	} else {
		var err error
		if runtimeRoot, err = i.installRuntime(ctx, spec.Runtime, runtimePins, archive); err != nil {
			return Result{}, err
		}
	}
	result.RuntimePath = filepath.Join(runtimeRoot, filepath.FromSlash(archive.Executable))

	if preinstalled {
		globalModules := filepath.Join(runtimeRoot, filepath.FromSlash(archive.GlobalModules))
		pkgDir := filepath.Join(globalModules, filepath.FromSlash(spec.Adapter.Name))
		// The adapter depends on the agent through a version range, so a
		// global installation can resolve another agent version than the
		// embedded lockfile. Both must match the pins; hello reports them.
		// Node.js resolves the agent from the real path of the entry script,
		// which is not the global prefix when the adapter is a link.
		entry := filepath.Join(pkgDir, filepath.FromSlash(spec.Adapter.Entry))
		adapterVersion := packageVersion(pkgDir)
		if !isRegularFile(entry) {
			if adapterVersion == spec.Adapter.Version {
				i.Logger.Info("preinstalled adapter has no regular entry file", "adapter", spec.Adapter.Name, "entry", spec.Adapter.Entry)
			}
		} else if agentVersion := resolvedVersion(entry, spec.Agent.Name); adapterVersion == spec.Adapter.Version && agentVersion == spec.Agent.Version {
			result.AdapterPreinstalled = true
			result.AdapterEntry = entry
			i.Logger.Info("using preinstalled adapter", "adapter", spec.Adapter.Name, "version", spec.Adapter.Version, "agent", spec.Agent.Name, "agent_version", agentVersion)
			return result, nil
		} else if adapterVersion != "" {
			i.Logger.Info("preinstalled adapter does not match the pins", "adapter_version", adapterVersion, "agent_version", agentVersion,
				"pinned_adapter_version", spec.Adapter.Version, "pinned_agent_version", spec.Agent.Version)
		}
	}
	pkgRoot, err := i.installAdapter(ctx, spec, result.RuntimePath, filepath.Join(runtimeRoot, filepath.FromSlash(archive.NpmCli)))
	if err != nil {
		return Result{}, err
	}
	result.AdapterEntry = adapterEntryPath(pkgRoot, spec)
	return result, nil
}

// adapterEntryPath returns the adapter entry script inside the local
// installation directory pkgRoot.
func adapterEntryPath(pkgRoot string, spec pins.Vendor) string {
	return filepath.Join(pkgRoot, "node_modules", filepath.FromSlash(spec.Adapter.Name), filepath.FromSlash(spec.Adapter.Entry))
}

// isRegularFile reports whether path is a regular file, following symlinks.
func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// resolvedVersion returns the version of the package name that Node.js
// resolves for the adapter entry script at entry. Node.js runs a main script
// by its real path and looks for each package in the node_modules directory of
// every ancestor of that real directory, nearest first, so a linked adapter
// (for example a workspace package that the global node_modules links to)
// resolves the agent from the linked location, not from the global prefix.
// The walk follows the same rule, including that a directory that is itself
// named node_modules gets no nested node_modules directory. It returns "" when
// the entry cannot be resolved or no ancestor has the package.
func resolvedVersion(entry, name string) string {
	realEntry, err := filepath.EvalSymlinks(entry)
	if err != nil {
		return ""
	}
	for dir := filepath.Dir(realEntry); ; dir = filepath.Dir(dir) {
		if filepath.Base(dir) != "node_modules" {
			pkg := filepath.Join(dir, "node_modules", filepath.FromSlash(name))
			if _, err := os.Stat(filepath.Join(pkg, "package.json")); err == nil {
				return packageVersion(pkg)
			}
		}
		if parent := filepath.Dir(dir); parent == dir {
			return ""
		}
	}
}

// findRuntime returns the root of a preinstalled runtime whose reported
// version equals the pin and that has regular Node.js and npm CLI files at the
// archive layout. The installer runs the reconstructed layout path later, so
// that path must be the very file that passed the version probe: a PATH entry
// that resolves to another basename or layout, or to a different file in the
// same layout (for example sbin/node next to another bin/node), must not
// select the runtime.
func (i *Installer) findRuntime(ctx context.Context, runtimePins pins.Runtime, archive pins.RuntimeArchive) (string, bool) {
	name := strings.TrimSuffix(filepath.Base(filepath.FromSlash(archive.Executable)), ".exe")
	path, err := i.LookPath(name)
	if err != nil {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	versionCtx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	out, err := i.Runner.Run(versionCtx, "", i.Environ(), path, "--version")
	if err != nil || strings.TrimSpace(string(out)) != runtimePins.ReportedVersion {
		i.Logger.Info("preinstalled runtime does not match the pin", "found", strings.TrimSpace(string(out)), "pinned", runtimePins.ReportedVersion)
		return "", false
	}
	root := path
	for range strings.Split(archive.Executable, "/") {
		root = filepath.Dir(root)
	}
	node := filepath.Join(root, filepath.FromSlash(archive.Executable))
	npm := filepath.Join(root, filepath.FromSlash(archive.NpmCli))
	if !regularFile(node) || !regularFile(npm) {
		i.Logger.Info("preinstalled runtime has no regular node executable or npm CLI at the pinned layout", "node", node, "npm", npm)
		return "", false
	}
	if !sameFile(path, node) {
		i.Logger.Info("preinstalled runtime that passed the version check is not the node executable at the pinned layout", "probed", path, "node", node)
		return "", false
	}
	return root, true
}

// sameFile reports whether a and b are the same file, following symbolic
// links.
func sameFile(a, b string) bool {
	infoA, err := os.Stat(a)
	if err != nil {
		return false
	}
	infoB, err := os.Stat(b)
	return err == nil && os.SameFile(infoA, infoB)
}

// regularFile reports whether path is an existing regular file.
func regularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// executableFile reports whether path is an existing regular file that a
// process can run. With executeBit it also needs an execute permission bit.
func executableFile(path string, executeBit bool) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return !executeBit || info.Mode().Perm()&0o111 != 0
}

// checksExecuteBit reports whether the installer verifies the execute
// permission of the runtime executable. It does for a Unix target on a host
// that keeps permission bits. The release host always matches the target, so
// the host check only matters for tests that install a target of another OS:
// a Windows file system reports no execute bits for any file, and a Windows
// target has none to check.
func (i *Installer) checksExecuteBit() bool {
	return runtime.GOOS != "windows" && !strings.HasPrefix(string(i.Target), "windows-")
}

func (i *Installer) installRuntime(ctx context.Context, name pins.RuntimeName, runtimePins pins.Runtime, archive pins.RuntimeArchive) (string, error) {
	parent := filepath.Join(i.AgentsDir, string(name))
	final := filepath.Join(parent, runtimePins.Version)
	root := filepath.Join(final, filepath.FromSlash(archive.Root))
	executeBit := i.checksExecuteBit()
	if marker(final) == archive.SHA256 {
		node := filepath.Join(root, filepath.FromSlash(archive.Executable))
		npm := filepath.Join(root, filepath.FromSlash(archive.NpmCli))
		if executableFile(node, executeBit) && regularFile(npm) {
			return root, nil
		}
		i.Logger.Info("cached runtime executable or npm CLI missing, not executable or invalid", "runtime", name, "version", runtimePins.Version, "node", node, "npm", npm)
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", installFailed("create %s: %w", parent, err)
	}
	download := filepath.Join(parent, ".download-"+randomSuffix())
	defer os.Remove(download)
	if err := i.download(ctx, archive.URL, archive.SHA256, download); err != nil {
		return "", err
	}
	staging := filepath.Join(parent, ".staging-"+randomSuffix())
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return "", installFailed("create %s: %w", staging, err)
	}
	defer fsutil.RemoveAll(staging)
	if err := extract(ctx, archive.Format, download, staging); err != nil {
		return "", installFailed("extract %s: %w", archive.URL, err)
	}
	i.Logger.Debug("extracted runtime archive", "runtime", name, "version", runtimePins.Version, "staging", staging)
	// A canceled install or an expired budget can end after the last read of
	// the archive, so the extraction can return without an error. Publish
	// nothing then: the cache would replace an existing destination for a
	// start that already stopped. The deferred cleanup removes the staging
	// directory.
	if err := ctx.Err(); err != nil {
		return "", installFailed("extract %s: %w", archive.URL, err)
	}
	// A digest-matching archive can still lack the files that the installer
	// runs later. Fail before the marker, so no complete cache is published.
	stagedRoot := filepath.Join(staging, filepath.FromSlash(archive.Root))
	stagedNode := filepath.Join(stagedRoot, filepath.FromSlash(archive.Executable))
	stagedNpm := filepath.Join(stagedRoot, filepath.FromSlash(archive.NpmCli))
	if !executableFile(stagedNode, executeBit) || !regularFile(stagedNpm) {
		return "", installFailed("archive %s has no runnable node file %s (a regular file, with an execute permission on Unix) or no regular npm CLI %s", archive.URL, archive.Executable, archive.NpmCli)
	}
	if err := writeMarker(staging, archive.SHA256); err != nil {
		return "", installFailed("mark %s: %w", final, err)
	}
	i.Logger.Debug("staged runtime is ready to publish", "runtime", name, "version", runtimePins.Version, "staging", staging)
	// The context can also end after the check above, while the staged files
	// are checked and marked. Check it again directly before the first change
	// of the destination. A publication that has begun runs to its end.
	if err := ctx.Err(); err != nil {
		return "", installFailed("publish %s: %w", final, err)
	}
	if err := fsutil.RemoveAll(final); err != nil {
		return "", installFailed("remove stale %s: %w", final, err)
	}
	if err := os.Rename(staging, final); err != nil {
		return "", installFailed("install %s: %w", final, err)
	}
	i.Logger.Info("installed runtime", "runtime", name, "version", runtimePins.Version)
	return root, nil
}

// download fetches url into path with Attempts attempts and verifies the
// SHA-256 of the complete body. A digest mismatch is not retried.
func (i *Installer) download(ctx context.Context, url, sha256Hex, path string) error {
	delays := backoff.Backoff{Min: i.BackoffMin, Max: i.BackoffMax}
	var lastErr error
	for attempt := 1; attempt <= Attempts; attempt++ {
		if attempt > 1 {
			if err := backoff.Sleep(ctx, delays.Next()); err != nil {
				break
			}
		}
		digest, err := i.fetch(ctx, url, path)
		if err == nil {
			if digest != sha256Hex {
				return checksumMismatch("%s has SHA-256 %s, want %s", url, digest, sha256Hex)
			}
			return nil
		}
		lastErr = err
		i.Logger.Warn("download failed", "url", url, "attempt", attempt, "error", err)
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = ctx.Err()
	}
	return installFailed("download %s: %w", url, lastErr)
}

func (i *Installer) fetch(ctx context.Context, url, path string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := i.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP status %d", resp.StatusCode)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, hash), resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (i *Installer) installAdapter(ctx context.Context, spec pins.Vendor, nodePath, npmCli string) (string, error) {
	packageJSON, packageLock, err := pins.NpmFiles(spec.PackageDir)
	if err != nil {
		return "", installFailed("read the embedded lockfile: %w", err)
	}
	natives, err := pins.NativePackages(packageLock, i.Target)
	if err != nil {
		return "", installFailed("read the embedded lockfile: %w", err)
	}
	lockSum := sha256.Sum256(packageLock)
	lockDigest := hex.EncodeToString(lockSum[:])
	final := filepath.Join(i.AgentsDir, spec.PackageDir, spec.Adapter.Version)
	entry := adapterEntryPath(final, spec)
	if marker(final) == lockDigest {
		// The marker alone does not prove that the installation is intact:
		// the entry script can be deleted or replaced after npm ci, and a
		// cache made with an omit-optional preference lacks the native
		// package of the agent. Reuse the cache only when the entry is still a
		// regular file and the native package is present at its locked
		// version, so node never starts on a missing script or agent.
		if !isRegularFile(entry) {
			i.Logger.Info("cached adapter entry missing or invalid", "adapter", spec.Adapter.Name, "version", spec.Adapter.Version, "path", entry)
		} else if missing := missingNativePackage(final, natives); missing != "" {
			i.Logger.Info("cached adapter has no native agent package", "adapter", spec.Adapter.Name, "version", spec.Adapter.Version, "target", i.Target, "candidates", missing)
		} else {
			return final, nil
		}
	}
	if err := fsutil.RemoveAll(final); err != nil {
		return "", installFailed("remove stale %s: %w", final, err)
	}
	if err := os.MkdirAll(final, 0o700); err != nil {
		return "", installFailed("create %s: %w", final, err)
	}
	if err := os.WriteFile(filepath.Join(final, "package.json"), packageJSON, 0o600); err != nil {
		return "", installFailed("write package.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(final, "package-lock.json"), packageLock, 0o600); err != nil {
		return "", installFailed("write package-lock.json: %w", err)
	}
	env := append(i.Environ(),
		"PATH="+filepath.Dir(nodePath)+string(os.PathListSeparator)+os.Getenv("PATH"),
		"npm_config_cache="+filepath.Join(i.AgentsDir, "npm-cache"),
		"npm_config_update_notifier=false",
		"npm_config_fund=false",
		"npm_config_audit=false",
	)
	delays := backoff.Backoff{Min: i.BackoffMin, Max: i.BackoffMax}
	var lastErr error
	for attempt := 1; attempt <= Attempts; attempt++ {
		if attempt > 1 {
			if err := backoff.Sleep(ctx, delays.Next()); err != nil {
				break
			}
		}
		// --include=optional keeps an inherited omit=optional preference of
		// npm from dropping the native agent package, which the lockfile marks
		// optional.
		out, err := i.Runner.Run(ctx, final, env, nodePath, npmCli, "ci", "--ignore-scripts", "--include=optional", "--no-audit", "--no-fund", "--loglevel=error")
		if err == nil {
			// A successful npm ci that leaves no entry script is a broken
			// installation; do not mark it complete.
			if !isRegularFile(entry) {
				return "", installFailed("npm ci of %s %s left no regular adapter entry at %s", spec.Adapter.Name, spec.Adapter.Version, entry)
			}
			// npm also exits 0 when it cannot install an optional package, so
			// the missing native package counts as a failed attempt.
			if missing := missingNativePackage(final, natives); missing != "" {
				lastErr = fmt.Errorf("npm ci succeeded but installed none of the native packages for %s: %s", i.Target, missing)
				i.Logger.Warn("npm ci left no native agent package", "adapter", spec.Adapter.Name, "attempt", attempt, "target", i.Target, "candidates", missing)
				if ctx.Err() != nil {
					break
				}
				continue
			}
			if err := writeMarker(final, lockDigest); err != nil {
				return "", installFailed("mark %s: %w", final, err)
			}
			i.Logger.Info("installed adapter", "adapter", spec.Adapter.Name, "version", spec.Adapter.Version)
			return final, nil
		}
		// npm reports an integrity mismatch of a package as EINTEGRITY.
		if strings.Contains(string(out), "EINTEGRITY") {
			return "", checksumMismatch("npm ci of %s %s: a package does not match its lockfile integrity", spec.Adapter.Name, spec.Adapter.Version)
		}
		lastErr = fmt.Errorf("%w: %s", err, lastLine(out))
		i.Logger.Warn("npm ci failed", "adapter", spec.Adapter.Name, "attempt", attempt, "error", lastErr)
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = ctx.Err()
	}
	return "", installFailed("npm ci of %s %s: %w", spec.Adapter.Name, spec.Adapter.Version, lastErr)
}

// missingNativePackage checks the native packages that the lockfile pins for
// the target of the installation in dir. It returns "" when dir holds at least
// one of them at its locked version, or when natives is empty because the
// lockfile has no optional package for the target. Otherwise it returns the
// candidate names, joined by a comma.
func missingNativePackage(dir string, natives []pins.NativePackage) string {
	if len(natives) == 0 {
		return ""
	}
	names := make([]string, 0, len(natives))
	for _, native := range natives {
		if packageVersion(filepath.Join(dir, "node_modules", filepath.FromSlash(native.Name))) == native.Version {
			return ""
		}
		names = append(names, native.Name+"@"+native.Version)
	}
	return strings.Join(names, ",")
}

func extract(ctx context.Context, format pins.ArchiveFormat, archivePath, dir string) error {
	switch format {
	case pins.ArchiveTarGz:
		f, err := os.Open(archivePath)
		if err != nil {
			return err
		}
		defer f.Close()
		gz, err := gzip.NewReader(f)
		if err != nil {
			return err
		}
		defer gz.Close()
		return fsutil.ReadTarContext(ctx, gz, dir)
	case pins.ArchiveZip:
		return extractZip(ctx, archivePath, dir)
	default:
		return fmt.Errorf("unsupported archive format %q", format)
	}
}

// extractZip extracts regular files and directories. Every name must stay
// inside dir.
func extractZip(ctx context.Context, archivePath, dir string) error {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer reader.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, file := range reader.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := filepath.FromSlash(file.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("zip entry %q leaves the target directory", file.Name)
		}
		mode := file.Mode()
		switch {
		case mode.IsDir():
			if err := root.MkdirAll(name, 0o700); err != nil {
				return err
			}
		case mode.IsRegular():
			if err := root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
				return err
			}
			if err := extractZipFile(ctx, root, file, name, mode.Perm()|0o600); err != nil {
				return err
			}
		default:
			return fmt.Errorf("zip entry %q has unsupported type %s", file.Name, mode.Type())
		}
	}
	return nil
}

// extractZipFile copies one regular entry. The copy stops with the context
// error at the next read once ctx is done.
func extractZipFile(ctx context.Context, root *os.Root, file *zip.File, name string, perm fs.FileMode) error {
	src, err := file.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, err = fsutil.CopyContext(ctx, dst, src)
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	return err
}

func marker(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, markerName))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func writeMarker(dir, digest string) error {
	return os.WriteFile(filepath.Join(dir, markerName), []byte(digest+"\n"), 0o600)
}

func packageVersion(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return ""
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &manifest) != nil {
		return ""
	}
	return manifest.Version
}

func randomSuffix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// lastLine returns the last nonempty line of npm output for the bridge log.
// npm output names packages and registry errors, not credentials.
func lastLine(out []byte) string {
	const maxDiagnosticBytes = 300
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if line := strings.TrimSpace(lines[i]); line != "" {
			line = strings.ToValidUTF8(line, "\uFFFD")
			end := min(len(line), maxDiagnosticBytes)
			for end < len(line) && !utf8.RuneStart(line[end]) {
				end--
			}
			return line[:end]
		}
	}
	return "no output"
}

// IsError reports whether err is an installation error and returns it.
func IsError(err error) (*Error, bool) {
	var installErr *Error
	ok := errors.As(err, &installErr)
	return installErr, ok
}
