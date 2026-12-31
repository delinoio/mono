// SPDX-License-Identifier: Apache-2.0

package install

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/delinoio/mono/cmds/sandcrew-bridge/internal/pins"
	sandcrewv1 "github.com/delinoio/mono/protos/delino/sandcrew/v1"
)

const (
	testVersion = "24.24.0"
	adapterName = "@agentclientprotocol/claude-agent-acp"
	agentName   = "@anthropic-ai/claude-agent-sdk"
	// testAgentVersion is the agent version of the Claude Code lockfile.
	testAgentVersion = "0.3.331"
)

var claude = sandcrewv1.AgentVendor_AGENT_VENDOR_CLAUDE_CODE

// archiveFile is one entry of a fake runtime archive.
type archiveFile struct {
	name, body, link string
	// mode is the file mode of a regular entry of a tar archive. Zero means
	// 0o755.
	mode int64
}

// symlinksSupported reports whether this platform and account can create
// symbolic links (Windows needs a privilege or developer mode).
func symlinksSupported(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	return os.Symlink("target", filepath.Join(dir, "probe")) == nil
}

// nodeTarGz builds a Node.js-like archive. Like the official archive, it
// links bin/npm to the npm script when the platform supports links.
func nodeTarGz(t *testing.T, root string, extra ...archiveFile) []byte {
	t.Helper()
	files := []archiveFile{
		{name: root + "/bin/node", body: "#!/bin/sh\n"},
		{name: root + "/lib/node_modules/npm/bin/npm-cli.js", body: "// npm\n"},
	}
	if symlinksSupported(t) {
		files = append(files, archiveFile{name: root + "/bin/npm", link: "../lib/node_modules/npm/bin/npm-cli.js"})
	}
	files = append(files, extra...)
	return tarGz(t, files)
}

// tarGz builds a tar.gz archive with exactly files.
func tarGz(t *testing.T, files []archiveFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		mode := f.mode
		if mode == 0 {
			mode = 0o755
		}
		header := &tar.Header{Name: f.name, Mode: mode, Size: int64(len(f.body)), Typeflag: tar.TypeReg}
		if f.link != "" {
			header = &tar.Header{Name: f.name, Linkname: f.link, Typeflag: tar.TypeSymlink, Mode: 0o777}
		}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if f.link == "" {
			if _, err := tw.Write([]byte(f.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func nodeZip(t *testing.T, root string, extra ...archiveFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := append([]archiveFile{
		{name: root + "/node.exe", body: "MZ"},
		{name: root + "/node_modules/npm/bin/npm-cli.js", body: "// npm\n"},
	}, extra...)
	for _, f := range files {
		w, err := zw.Create(f.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// server serves archive at /node and counts requests. failures makes the
// first requests fail with 503.
type server struct {
	*httptest.Server
	requests atomic.Int32
	failures int32
	body     []byte
}

func newServer(t *testing.T, body []byte, failures int32) *server {
	s := &server{body: body, failures: failures}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := s.requests.Add(1)
		if n <= s.failures {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write(s.body)
	}))
	t.Cleanup(s.Close)
	return s
}

func testPins(t *testing.T, url, sha string) *pins.Pins {
	t.Helper()
	data := fmt.Sprintf(`{
  "schemaVersion": 1,
  "runtimes": {"node": {"version": %[1]q, "checksumsVersion": %[1]q, "reportedVersion": "v%[1]s", "targets": {
    "linux-amd64": {"url": %[2]q, "sha256": %[3]q, "format": "tar.gz", "root": "node-linux", "executable": "bin/node", "npmCli": "lib/node_modules/npm/bin/npm-cli.js", "globalModules": "lib/node_modules"},
    "windows-amd64": {"url": %[2]q, "sha256": %[3]q, "format": "zip", "root": "node-win", "executable": "node.exe", "npmCli": "node_modules/npm/bin/npm-cli.js", "globalModules": "node_modules"}
  }}},
  "vendors": {"AGENT_VENDOR_CLAUDE_CODE": {"runtime": "node", "packageDir": "claude-code",
    "adapter": {"name": %[4]q, "version": "0.113.0", "entry": "dist/index.js"},
    "agent": {"name": "@anthropic-ai/claude-agent-sdk", "version": "0.3.331"},
    "targets": ["linux-amd64", "windows-amd64"]}}
}`, testVersion, url, sha, adapterName)
	p, err := pins.Parse([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// fakeRunner answers `node --version` and simulates `npm ci`.
type fakeRunner struct {
	mu          sync.Mutex
	version     string
	npmOutputs  []string // per npm run: "" succeeds, other text fails
	npmRuns     [][]string
	npmEnv      [][]string
	versionRuns int
	// versionNames records the executable of each `--version` run.
	versionNames []string
	// skipEntry makes a successful npm run leave no adapter entry script.
	skipEntry bool
	// requireFile, when set, must exist as a file before an npm run starts.
	requireFile string
	// target selects the native agent package that a successful npm run
	// installs. A zero value installs none.
	target pins.Target
	// omitNativeRuns makes the first runs exit 0 without the native package,
	// like npm does when it cannot install an optional dependency.
	omitNativeRuns int
}

// allRuns makes fakeRunner.omitNativeRuns apply to every npm run.
const allRuns = 1 << 30

// nativePackages names the native agent package of the Claude Code lockfile
// for each target of the test pins.
var nativePackages = map[pins.Target]string{
	pins.TargetLinuxAMD64:   "@anthropic-ai/claude-agent-sdk-linux-x64",
	pins.TargetWindowsAMD64: "@anthropic-ai/claude-agent-sdk-win32-x64",
}

func (r *fakeRunner) Run(_ context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.Equal(args, []string{"--version"}) {
		r.versionRuns++
		r.versionNames = append(r.versionNames, name)
		if r.version == "" {
			return nil, errors.New("not found")
		}
		return []byte(r.version + "\n"), nil
	}
	if r.requireFile != "" {
		if _, err := os.Stat(r.requireFile); err != nil {
			return []byte("npm script missing"), err
		}
	}
	r.npmRuns = append(r.npmRuns, append([]string{name}, args...))
	r.npmEnv = append(r.npmEnv, env)
	output := ""
	if i := len(r.npmRuns) - 1; i < len(r.npmOutputs) {
		output = r.npmOutputs[i]
	}
	if output != "" {
		return []byte(output), errors.New("exit status 1")
	}
	if r.skipEntry {
		return nil, nil
	}
	entry := filepath.Join(dir, "node_modules", filepath.FromSlash(adapterName), "dist", "index.js")
	if err := os.MkdirAll(filepath.Dir(entry), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(entry, []byte("// adapter\n"), 0o600); err != nil {
		return nil, err
	}
	// Like npm, omit the optional native package when the environment omits
	// optional dependencies and the command does not include them again.
	omitted := slices.Contains(env, "npm_config_omit=optional") && !slices.Contains(args, "--include=optional")
	if native := nativePackages[r.target]; native != "" && !omitted && len(r.npmRuns) > r.omitNativeRuns {
		return nil, writePackageFile(filepath.Join(dir, "node_modules", filepath.FromSlash(native)), testAgentVersion)
	}
	return nil, nil
}

func newInstaller(t *testing.T, p *pins.Pins, target pins.Target, runner *fakeRunner) *Installer {
	runner.target = target
	return &Installer{
		AgentsDir:  filepath.Join(t.TempDir(), "agents"),
		Target:     target,
		Pins:       p,
		Runner:     runner,
		LookPath:   func(string) (string, error) { return "", errors.New("not found") },
		Environ:    func() []string { return []string{"PATH=/usr/bin"} },
		BackoffMin: time.Millisecond,
		BackoffMax: 2 * time.Millisecond,
	}
}

func TestInstallsRuntimeAndAdapter(t *testing.T) {
	t.Parallel()
	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
	result, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	runtimeRoot := filepath.Join(installer.AgentsDir, "node", testVersion, "node-linux")
	if result.RuntimePath != filepath.Join(runtimeRoot, "bin", "node") || result.RuntimePreinstalled || result.AdapterPreinstalled {
		t.Fatalf("result %+v", result)
	}
	pkgRoot := filepath.Join(installer.AgentsDir, "claude-code", "0.113.0")
	if result.AdapterEntry != filepath.Join(pkgRoot, "node_modules", filepath.FromSlash(adapterName), "dist", "index.js") {
		t.Fatalf("adapter entry %s", result.AdapterEntry)
	}
	if symlinksSupported(t) {
		if target, err := os.Readlink(filepath.Join(runtimeRoot, "bin", "npm")); err != nil || target != filepath.FromSlash("../lib/node_modules/npm/bin/npm-cli.js") {
			t.Fatalf("npm link %q %v", target, err)
		}
	}
	_, lock, _ := pins.NpmFiles("claude-code")
	if written, _ := os.ReadFile(filepath.Join(pkgRoot, "package-lock.json")); !bytes.Equal(written, lock) {
		t.Fatal("the embedded lockfile was not written")
	}
	if len(runner.npmRuns) != 1 {
		t.Fatalf("npm runs %v", runner.npmRuns)
	}
	run := runner.npmRuns[0]
	if run[0] != result.RuntimePath || run[1] != filepath.Join(runtimeRoot, "lib", "node_modules", "npm", "bin", "npm-cli.js") || run[2] != "ci" || !slices.Contains(run, "--ignore-scripts") {
		t.Fatalf("npm command %v", run)
	}
	if !slices.Contains(runner.npmEnv[0], "npm_config_cache="+filepath.Join(installer.AgentsDir, "npm-cache")) {
		t.Fatalf("npm environment %v", runner.npmEnv[0])
	}

	// A second start reuses both installations.
	again, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	if again != result || srv.requests.Load() != 1 || len(runner.npmRuns) != 1 {
		t.Fatalf("second install %+v, %d downloads, %d npm runs", again, srv.requests.Load(), len(runner.npmRuns))
	}
	if leftovers := installerLeftovers(t, installer.AgentsDir); len(leftovers) != 0 {
		t.Fatalf("temporary files remain: %v", leftovers)
	}
}

// installerLeftovers lists the dot-prefixed entries (".download-*" files and
// ".staging-*" directories) that an installer leaves in the node runtime
// directory under agentsDir. It reads the directory literally instead of
// globbing, so glob metacharacters in the path cannot change the result, and
// it fails the test on any read error other than a missing directory.
func installerLeftovers(t *testing.T, agentsDir string) []string {
	t.Helper()

	nodeDir := filepath.Join(agentsDir, "node")
	entries, err := os.ReadDir(nodeDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read %s: %v", nodeDir, err)
	}
	var leftovers []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			leftovers = append(leftovers, filepath.Join(nodeDir, entry.Name()))
		}
	}
	return leftovers
}

func TestRepairsAdapterCacheWhenEntryIsInvalid(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		prepare    func(t *testing.T, entry string)
		npmOutputs []string
		skipEntry  bool
		wantRuns   int
		wantErr    bool
	}{
		{name: "intact cache is reused", prepare: func(*testing.T, string) {}, wantRuns: 0},
		{name: "missing entry is reinstalled", prepare: func(t *testing.T, entry string) {
			if err := os.Remove(entry); err != nil {
				t.Fatal(err)
			}
		}, wantRuns: 1},
		{name: "entry directory is reinstalled", prepare: func(t *testing.T, entry string) {
			if err := os.Remove(entry); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(entry, 0o700); err != nil {
				t.Fatal(err)
			}
		}, wantRuns: 1},
		{name: "failing repair fails the install", prepare: func(t *testing.T, entry string) {
			if err := os.Remove(entry); err != nil {
				t.Fatal(err)
			}
		}, npmOutputs: []string{"offline fixture failure", "offline fixture failure", "offline fixture failure"}, wantRuns: Attempts, wantErr: true},
		{name: "repair without an entry fails the install", prepare: func(t *testing.T, entry string) {
			if err := os.Remove(entry); err != nil {
				t.Fatal(err)
			}
		}, skipEntry: true, wantRuns: 1, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			archive := nodeTarGz(t, "node-linux")
			srv := newServer(t, archive, 0)
			runner := &fakeRunner{}
			installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
			first, err := installer.Install(context.Background(), claude)
			if err != nil {
				t.Fatal(err)
			}
			if len(runner.npmRuns) != 1 {
				t.Fatalf("npm runs %d, want 1", len(runner.npmRuns))
			}
			tc.prepare(t, first.AdapterEntry)
			runner.npmRuns = nil
			runner.npmOutputs = tc.npmOutputs
			runner.skipEntry = tc.skipEntry

			result, err := installer.Install(context.Background(), claude)
			if len(runner.npmRuns) != tc.wantRuns {
				t.Fatalf("npm runs %d, want %d", len(runner.npmRuns), tc.wantRuns)
			}
			if tc.wantErr {
				if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
					t.Fatalf("install error kind = %s, want AGENT_INSTALL_FAILED", kind)
				}
				// A failed repair writes no marker, so the next start repairs again.
				if got := marker(filepath.Join(installer.AgentsDir, "claude-code", "0.113.0")); got != "" {
					t.Fatalf("marker %q after a failed repair", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if result.AdapterEntry != first.AdapterEntry || !isRegularFile(result.AdapterEntry) {
				t.Fatalf("adapter entry %s is not a regular file", result.AdapterEntry)
			}
			if tc.wantRuns > 0 {
				if run := runner.npmRuns[0]; run[2] != "ci" || !slices.Contains(run, "--ignore-scripts") {
					t.Fatalf("npm command %v", run)
				}
			}
			if srv.requests.Load() != 1 {
				t.Fatalf("runtime downloads %d, want 1", srv.requests.Load())
			}
		})
	}
}

// nativeDir returns the directory of the native agent package of target in
// the adapter installation of the Claude Code test vendor.
func nativeDir(installer *Installer) string {
	return filepath.Join(installer.AgentsDir, "claude-code", "0.113.0", "node_modules", filepath.FromSlash(nativePackages[installer.Target]))
}

func TestAdapterInstallKeepsOptionalDependenciesDespiteAnOmitPreference(t *testing.T) {
	t.Parallel()

	for _, target := range []pins.Target{pins.TargetLinuxAMD64, pins.TargetWindowsAMD64} {
		t.Run(string(target), func(t *testing.T) {
			t.Parallel()

			archive := nodeTarGz(t, "node-linux")
			if target == pins.TargetWindowsAMD64 {
				archive = nodeZip(t, "node-win")
			}
			srv := newServer(t, archive, 0)
			runner := &fakeRunner{}
			installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), target, runner)
			installer.Environ = func() []string { return []string{"PATH=/usr/bin", "npm_config_omit=optional"} }

			result, err := installer.Install(context.Background(), claude)
			if err != nil {
				t.Fatal(err)
			}
			if len(runner.npmRuns) != 1 || !slices.Contains(runner.npmRuns[0], "--include=optional") {
				t.Fatalf("npm runs %v, want one with --include=optional", runner.npmRuns)
			}
			if got := packageVersion(nativeDir(installer)); got != testAgentVersion {
				t.Fatalf("native package version %q, want %s", got, testAgentVersion)
			}

			// A later start reuses the complete cache without npm.
			again, err := installer.Install(context.Background(), claude)
			if err != nil {
				t.Fatal(err)
			}
			if again != result || len(runner.npmRuns) != 1 {
				t.Fatalf("second install %+v, %d npm runs", again, len(runner.npmRuns))
			}
		})
	}
}

func TestAdapterInstallWithoutTheNativePackageIsNotComplete(t *testing.T) {
	t.Parallel()

	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{omitNativeRuns: allRuns}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)

	_, err := installer.Install(context.Background(), claude)
	if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
		t.Fatalf("install error kind = %s, want AGENT_INSTALL_FAILED (%v)", kind, err)
	}
	if len(runner.npmRuns) != Attempts || !strings.Contains(err.Error(), nativePackages[pins.TargetLinuxAMD64]) {
		t.Fatalf("npm runs %d, error %v", len(runner.npmRuns), err)
	}
	if got := marker(filepath.Join(installer.AgentsDir, "claude-code", "0.113.0")); got != "" {
		t.Fatalf("marker %q after an installation without the native package", got)
	}

	// The next start installs again instead of reusing the incomplete cache.
	runner.omitNativeRuns = 0
	runner.npmRuns = nil
	if _, err := installer.Install(context.Background(), claude); err != nil {
		t.Fatal(err)
	}
	if len(runner.npmRuns) != 1 || packageVersion(nativeDir(installer)) != testAgentVersion {
		t.Fatalf("npm runs %d after the failure", len(runner.npmRuns))
	}
}

func TestAdapterInstallRetriesWhenTheNativePackageIsMissing(t *testing.T) {
	t.Parallel()

	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{omitNativeRuns: 1}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
	if _, err := installer.Install(context.Background(), claude); err != nil {
		t.Fatal(err)
	}
	if len(runner.npmRuns) != 2 || packageVersion(nativeDir(installer)) != testAgentVersion {
		t.Fatalf("npm runs %d, want the second attempt to install the native package", len(runner.npmRuns))
	}
}

func TestAdapterCacheWithoutTheNativePackageIsReinstalled(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		damage func(t *testing.T, dir string)
	}{
		{name: "missing", damage: func(t *testing.T, dir string) {
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "another version", damage: func(t *testing.T, dir string) { writePackage(t, dir, "0.3.330") }},
		{name: "no manifest", damage: func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "package.json")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			archive := nodeTarGz(t, "node-linux")
			srv := newServer(t, archive, 0)
			runner := &fakeRunner{}
			installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
			if _, err := installer.Install(context.Background(), claude); err != nil {
				t.Fatal(err)
			}
			// A cache that an omit-optional installation made has its marker
			// and its entry script but no native package.
			tc.damage(t, nativeDir(installer))
			runner.npmRuns = nil

			if _, err := installer.Install(context.Background(), claude); err != nil {
				t.Fatal(err)
			}
			if len(runner.npmRuns) != 1 || packageVersion(nativeDir(installer)) != testAgentVersion {
				t.Fatalf("npm runs %d, want one repair that restores the native package", len(runner.npmRuns))
			}
			if _, err := installer.Install(context.Background(), claude); err != nil || len(runner.npmRuns) != 1 {
				t.Fatalf("repaired cache: %d npm runs, error %v", len(runner.npmRuns), err)
			}
		})
	}
}

func TestRepairsRuntimeCacheWhenNodeIsMissing(t *testing.T) {
	t.Parallel()

	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)

	initial, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(initial.RuntimePath); err != nil {
		t.Fatal(err)
	}
	recovered, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != initial || srv.requests.Load() != 2 || len(runner.npmRuns) != 1 {
		t.Fatalf("recovered install %+v, %d downloads, %d npm runs", recovered, srv.requests.Load(), len(runner.npmRuns))
	}
	if data, err := os.ReadFile(recovered.RuntimePath); err != nil || string(data) != "#!/bin/sh\n" {
		t.Fatalf("restored node %q: %v", data, err)
	}
}

func TestRepairsRuntimeCacheWhenNpmIsMissing(t *testing.T) {
	t.Parallel()

	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)

	initial, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	npmCli := filepath.Join(filepath.Dir(filepath.Dir(initial.RuntimePath)), "lib", "node_modules", "npm", "bin", "npm-cli.js")
	if err := os.Remove(npmCli); err != nil {
		t.Fatal(err)
	}
	// Force a second npm run so the restored npm script is exercised.
	if err := os.Remove(initial.AdapterEntry); err != nil {
		t.Fatal(err)
	}
	runner.requireFile = npmCli
	recovered, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != initial || srv.requests.Load() != 2 || len(runner.npmRuns) != 2 {
		t.Fatalf("recovered install %+v, %d downloads, %d npm runs", recovered, srv.requests.Load(), len(runner.npmRuns))
	}
	if _, err := os.Stat(npmCli); err != nil {
		t.Fatalf("npm script not restored: %v", err)
	}
}

func TestRepairsRuntimeCacheWhenNodeLosesExecutePermission(t *testing.T) {
	t.Parallel()
	skipWithoutExecuteBits(t)

	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)

	initial, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(initial.RuntimePath, 0o644); err != nil {
		t.Fatal(err)
	}
	recovered, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != initial || srv.requests.Load() != 2 {
		t.Fatalf("recovered install %+v, %d downloads, want a verified re-download", recovered, srv.requests.Load())
	}
	info, err := os.Stat(recovered.RuntimePath)
	if err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("restored node mode %v: %v", info, err)
	}
	// The restored cache is usable again and avoids a download.
	if _, err := installer.Install(context.Background(), claude); err != nil || srv.requests.Load() != 2 {
		t.Fatalf("third install: %v, %d downloads, want 2", err, srv.requests.Load())
	}
	if leftovers := installerLeftovers(t, installer.AgentsDir); len(leftovers) != 0 {
		t.Fatalf("temporary files remain: %v", leftovers)
	}
}

func TestArchiveWithNonExecutableNodeIsNotPublished(t *testing.T) {
	t.Parallel()
	skipWithoutExecuteBits(t)

	archive := tarGz(t, []archiveFile{
		{name: "node-linux/bin/node", body: "#!/bin/sh\n", mode: 0o644},
		{name: "node-linux/lib/node_modules/npm/bin/npm-cli.js", body: "// npm\n"},
	})
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
	_, err := installer.Install(context.Background(), claude)
	if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
		t.Fatalf("kind %s, error %v", kind, err)
	}
	final := filepath.Join(installer.AgentsDir, "node", testVersion)
	if got := marker(final); got != "" {
		t.Fatalf("marker %q published", got)
	}
	if _, err := os.Stat(final); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("final directory exists: %v", err)
	}
	if leftovers := installerLeftovers(t, installer.AgentsDir); len(leftovers) != 0 {
		t.Fatalf("temporary files remain: %v", leftovers)
	}
	if len(runner.npmRuns) != 0 {
		t.Fatalf("npm ran: %v", runner.npmRuns)
	}
}

// skipWithoutExecuteBits skips a test that needs a file system with Unix
// permission bits. A Windows host reports none.
func skipWithoutExecuteBits(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Windows file systems have no execute permission bit")
	}
}

func TestWindowsRuntimeCacheDoesNotNeedAnExecuteBit(t *testing.T) {
	t.Parallel()

	archive := nodeZip(t, "node-win")
	srv := newServer(t, archive, 0)
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetWindowsAMD64, &fakeRunner{})
	result, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	// The ZIP entry carries no execute permission. On a host with permission
	// bits, the Windows target must still reuse the cache.
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(result.RuntimePath); err != nil || info.Mode().Perm()&0o111 != 0 {
			t.Fatalf("the fixture node.exe is executable (%v, %v), so it cannot prove the Windows cache needs no execute bit", info, err)
		}
	}
	for range 2 {
		if _, err := installer.Install(context.Background(), claude); err != nil {
			t.Fatal(err)
		}
	}
	if srv.requests.Load() != 1 {
		t.Fatalf("%d downloads, want 1", srv.requests.Load())
	}
}

func TestMissingNpmWithFailingDownloadDoesNotRunNpm(t *testing.T) {
	t.Parallel()

	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
	initial, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	npmCli := filepath.Join(filepath.Dir(filepath.Dir(initial.RuntimePath)), "lib", "node_modules", "npm", "bin", "npm-cli.js")
	if err := os.Remove(npmCli); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(initial.AdapterEntry); err != nil {
		t.Fatal(err)
	}
	bad := newServer(t, archive, 100)
	installer.Pins = testPins(t, bad.URL+"/node", digest(archive))
	runs := len(runner.npmRuns)
	_, err = installer.Install(context.Background(), claude)
	if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
		t.Fatalf("kind %s, error %v", kind, err)
	}
	if len(runner.npmRuns) != runs {
		t.Fatalf("npm ran after failed download: %v", runner.npmRuns)
	}
}

func TestArchiveWithoutRequiredFilesIsNotPublished(t *testing.T) {
	t.Parallel()

	npmFile := archiveFile{name: "node-linux/lib/node_modules/npm/bin/npm-cli.js", body: "// npm\n"}
	nodeFile := archiveFile{name: "node-linux/bin/node", body: "#!/bin/sh\n"}
	for _, tc := range []struct {
		name  string
		files []archiveFile
	}{
		{name: "missing npm", files: []archiveFile{nodeFile}},
		{name: "missing node", files: []archiveFile{npmFile}},
		{name: "npm is a directory", files: []archiveFile{nodeFile, {name: "node-linux/lib/node_modules/npm/bin/npm-cli.js/index.js", body: "// x\n"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			archive := tarGz(t, tc.files)
			srv := newServer(t, archive, 0)
			runner := &fakeRunner{}
			installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
			_, err := installer.Install(context.Background(), claude)
			if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
				t.Fatalf("kind %s, error %v", kind, err)
			}
			final := filepath.Join(installer.AgentsDir, "node", testVersion)
			if got := marker(final); got != "" {
				t.Fatalf("marker %q published", got)
			}
			if _, err := os.Stat(final); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("final directory exists: %v", err)
			}
			if leftovers := installerLeftovers(t, installer.AgentsDir); len(leftovers) != 0 {
				t.Fatalf("temporary files remain: %v", leftovers)
			}
			if len(runner.npmRuns) != 0 {
				t.Fatalf("npm ran: %v", runner.npmRuns)
			}
		})
	}
}

func TestInstallsZipRuntime(t *testing.T) {
	t.Parallel()
	archive := nodeZip(t, "node-win")
	srv := newServer(t, archive, 0)
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetWindowsAMD64, &fakeRunner{})
	result, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	if result.RuntimePath != filepath.Join(installer.AgentsDir, "node", testVersion, "node-win", "node.exe") {
		t.Fatalf("runtime %s", result.RuntimePath)
	}
	if data, err := os.ReadFile(result.RuntimePath); err != nil || string(data) != "MZ" {
		t.Fatalf("node.exe %q %v", data, err)
	}
}

// cancelAfterContext reports context.Canceled from its Err method after
// remaining calls that returned nil. It makes the cancellation point inside a
// copy deterministic, without a seam in the installer.
type cancelAfterContext struct {
	context.Context
	remaining atomic.Int32
}

func (c *cancelAfterContext) Err() error {
	if c.remaining.Add(-1) < 0 {
		return context.Canceled
	}
	return nil
}

func TestExtractZipFileStopsWhenContextEnds(t *testing.T) {
	t.Parallel()

	const size = 1 << 20
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "node.exe", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(make([]byte, size)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(t.TempDir(), "node.zip")
	if err := os.WriteFile(archivePath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	ctx := &cancelAfterContext{Context: context.Background()}
	ctx.remaining.Store(3)
	err = extractZipFile(ctx, root, reader.File[0], "node.exe", 0o600)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("extractZipFile error %v, want context.Canceled", err)
	}
	info, statErr := os.Stat(filepath.Join(dir, "node.exe"))
	if statErr != nil {
		t.Fatal(statErr)
	}
	if info.Size() == 0 || info.Size() >= size {
		t.Fatalf("copied %d of %d bytes: the copy did not stop at a read boundary", info.Size(), size)
	}
}

// hookHandler is a slog handler that calls hook for each record with the
// message msg. It lets a test act at a precise point of the installer.
type hookHandler struct {
	msg  string
	hook func()
}

func (h hookHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h hookHandler) Handle(_ context.Context, record slog.Record) error {
	if record.Message == h.msg {
		h.hook()
	}
	return nil
}
func (h hookHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h hookHandler) WithGroup(string) slog.Handler      { return h }

// The install can end after the extraction, both before the check of the
// staged files and between that check and the publication.
func TestInstallEndedAfterExtractionPublishesNothing(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		// newContext returns the Install context and the hook that ends it.
		newContext func(t *testing.T) (context.Context, func())
		want       error
	}{
		"canceled": {
			newContext: func(t *testing.T) (context.Context, func()) {
				ctx, cancel := context.WithCancel(context.Background())
				t.Cleanup(cancel)
				return ctx, cancel
			},
			want: context.Canceled,
		},
		"deadline": {
			newContext: func(t *testing.T) (context.Context, func()) {
				ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
				t.Cleanup(cancel)
				return ctx, func() {
					<-ctx.Done()
					// Done closes before the deadline reaches the contexts that
					// Install derived from ctx. cancel waits for that to finish,
					// so that the next check of Install sees the deadline.
					cancel()
				}
			},
			want: context.DeadlineExceeded,
		},
	} {
		for _, at := range []string{"extracted runtime archive", "staged runtime is ready to publish"} {
			for _, existing := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s at %s existing=%t", name, at, existing), func(t *testing.T) {
					t.Parallel()

					archive := nodeZip(t, "node-win")
					srv := newServer(t, archive, 0)
					installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetWindowsAMD64, &fakeRunner{})
					final := filepath.Join(installer.AgentsDir, "node", testVersion)
					nodeExe := filepath.Join(final, "node-win", "node.exe")
					npmCli := filepath.Join(final, "node-win", "node_modules", "npm", "bin", "npm-cli.js")
					var wantMarker string
					if existing {
						// A cache with a complete marker whose node.exe is gone must be
						// rebuilt; a stopped rebuild must leave it as it was.
						if _, err := installer.Install(context.Background(), claude); err != nil {
							t.Fatal(err)
						}
						if err := os.Remove(nodeExe); err != nil {
							t.Fatal(err)
						}
						wantMarker = digest(archive)
					}

					ctx, hook := tc.newContext(t)
					installer.Logger = slog.New(hookHandler{msg: at, hook: hook})
					_, err := installer.Install(ctx, claude)
					if !errors.Is(err, tc.want) {
						t.Fatalf("Install error %v, want %v", err, tc.want)
					}
					if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
						t.Fatalf("kind %s", kind)
					}
					if leftovers := installerLeftovers(t, installer.AgentsDir); len(leftovers) != 0 {
						t.Fatalf("temporary files remain: %v", leftovers)
					}
					if !existing {
						if _, err := os.Lstat(final); !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("the stopped install published %s: %v", final, err)
						}
						return
					}
					if got := marker(final); got != wantMarker {
						t.Fatalf("marker %q, want the old %q", got, wantMarker)
					}
					if _, err := os.Stat(npmCli); err != nil {
						t.Fatalf("the existing destination was replaced: %v", err)
					}
					if _, err := os.Lstat(nodeExe); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("the stopped install restored node.exe: %v", err)
					}
				})
			}
		}
	}
}

func TestInstallZipRuntimeIsReusedAfterAStoppedInstall(t *testing.T) {
	t.Parallel()

	archive := nodeZip(t, "node-win")
	srv := newServer(t, archive, 0)
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetWindowsAMD64, &fakeRunner{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	installer.Logger = slog.New(hookHandler{msg: "extracted runtime archive", hook: cancel})
	if _, err := installer.Install(ctx, claude); !errors.Is(err, context.Canceled) {
		t.Fatalf("Install error %v, want context.Canceled", err)
	}
	installer.Logger = slog.New(slog.DiscardHandler)
	result, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(result.RuntimePath); err != nil || string(data) != "MZ" {
		t.Fatalf("node.exe %q %v", data, err)
	}
	if again, err := installer.Install(context.Background(), claude); err != nil || again != result || srv.requests.Load() != 2 {
		t.Fatalf("reuse %+v %v with %d downloads, want the second start to reuse the published runtime", again, err, srv.requests.Load())
	}
}

func installKind(t *testing.T, err error) sandcrewv1.BridgeErrorKind {
	t.Helper()
	installErr, ok := IsError(err)
	if !ok {
		t.Fatalf("error %v is no install error", err)
	}
	return installErr.Kind
}

func TestChecksumMismatchFailsWithoutRetry(t *testing.T) {
	t.Parallel()
	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", strings.Repeat("0", 64)), pins.TargetLinuxAMD64, runner)
	_, err := installer.Install(context.Background(), claude)
	if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CHECKSUM_MISMATCH {
		t.Fatalf("kind %s", kind)
	}
	if srv.requests.Load() != 1 || len(runner.npmRuns) != 0 {
		t.Fatalf("%d downloads, %d npm runs", srv.requests.Load(), len(runner.npmRuns))
	}
	if _, err := os.Stat(filepath.Join(installer.AgentsDir, "node", testVersion)); !os.IsNotExist(err) {
		t.Fatal("an unverified archive was extracted")
	}
}

func TestDownloadFailsAfterThreeAttempts(t *testing.T) {
	t.Parallel()
	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 100)
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, &fakeRunner{})
	_, err := installer.Install(context.Background(), claude)
	if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
		t.Fatalf("kind %s", kind)
	}
	if srv.requests.Load() != Attempts || !strings.Contains(err.Error(), "503") {
		t.Fatalf("%d downloads, error %v", srv.requests.Load(), err)
	}
}

func TestDownloadRetriesATransientFailure(t *testing.T) {
	t.Parallel()
	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 2)
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, &fakeRunner{})
	if _, err := installer.Install(context.Background(), claude); err != nil {
		t.Fatal(err)
	}
	if srv.requests.Load() != 3 {
		t.Fatalf("%d downloads", srv.requests.Load())
	}
}

func TestDownloadBudgetLimitsTheAttempts(t *testing.T) {
	t.Parallel()
	const (
		// budget is long enough for the first local request to fail before
		// the Install deadline fires, even on a slow runner.
		budget = time.Second
		// testDeadline is independent of the Install budget. It keeps a
		// regression that drops the budget from blocking until the package
		// timeout: the one-hour backoff would end only by this deadline.
		testDeadline = 10 * time.Second
		elapsedBound = 5 * time.Second
	)
	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 100)
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, &fakeRunner{})
	installer.BackoffMin, installer.BackoffMax = time.Hour, time.Hour
	installer.Budget = budget
	ctx, cancel := context.WithTimeout(context.Background(), testDeadline)
	defer cancel()
	started := time.Now()
	_, err := installer.Install(ctx, claude)
	elapsed := time.Since(started)
	if ctx.Err() != nil {
		t.Fatalf("the Install budget did not stop the backoff before the %s test deadline: %v", testDeadline, err)
	}
	if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
		t.Fatalf("kind %s", kind)
	}
	// The failing server answered the first attempt, and the installer
	// reached the retry decision: it waited in the one-hour backoff, so the
	// budget cancelled it before a second request.
	if got := srv.requests.Load(); got != 1 {
		t.Fatalf("server requests %d, want 1 attempt before the budget stopped the backoff", got)
	}
	if !strings.Contains(err.Error(), "HTTP status 503") {
		t.Fatalf("error %q does not report the failed first attempt", err)
	}
	if elapsed > elapsedBound {
		t.Fatalf("the budget did not stop the backoff: took %s, bound %s", elapsed, elapsedBound)
	}
}

func TestArchiveEntriesMustStayInside(t *testing.T) {
	t.Parallel()
	for name, archive := range map[string]func(*testing.T) ([]byte, pins.Target){
		"tar": func(t *testing.T) ([]byte, pins.Target) {
			return nodeTarGz(t, "node-linux", archiveFile{name: "../escape", body: "x"}), pins.TargetLinuxAMD64
		},
		"tar link": func(t *testing.T) ([]byte, pins.Target) {
			return nodeTarGz(t, "node-linux", archiveFile{name: "node-linux/evil", link: "../../../../etc/passwd"}), pins.TargetLinuxAMD64
		},
		"zip": func(t *testing.T) ([]byte, pins.Target) {
			return nodeZip(t, "node-win", archiveFile{name: "../escape", body: "x"}), pins.TargetWindowsAMD64
		},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "tar link" && !symlinksSupported(t) {
				t.Skip("the platform cannot create symbolic links")
			}
			data, target := archive(t)
			srv := newServer(t, data, 0)
			installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(data)), target, &fakeRunner{})
			_, err := installer.Install(context.Background(), claude)
			if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
				t.Fatalf("kind %s", kind)
			}
			if escaped := escapedEntries(t, installer.AgentsDir); len(escaped) != 0 {
				t.Fatalf("an archive entry left the target directory: %v", escaped)
			}
		})
	}
}

// escapedEntries lists the locations where the "../escape" archive entry
// lands when extraction does not stay inside its staging directory. The
// installer stages at <agentsDir>/node/.staging-<random>, so the entry lands
// in the staging parent <agentsDir>/node. The parent of agentsDir is listed
// too, for an extraction that left the runtime directory entirely.
func escapedEntries(t *testing.T, agentsDir string) []string {
	t.Helper()

	var escaped []string
	for _, path := range []string{
		filepath.Join(agentsDir, string(pins.RuntimeNode), "escape"),
		filepath.Join(filepath.Dir(agentsDir), "escape"),
	} {
		_, err := os.Lstat(path)
		switch {
		case err == nil:
			escaped = append(escaped, path)
		case !errors.Is(err, os.ErrNotExist):
			t.Fatalf("stat %s: %v", path, err)
		}
	}
	return escaped
}

func TestEscapedEntriesChecksTheStagingParent(t *testing.T) {
	t.Parallel()

	agentsDir := filepath.Join(t.TempDir(), "agents")
	if escaped := escapedEntries(t, agentsDir); len(escaped) != 0 {
		t.Fatalf("a fresh directory reports escaped entries: %v", escaped)
	}
	stagingParent := filepath.Join(agentsDir, string(pins.RuntimeNode))
	if err := os.MkdirAll(stagingParent, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(stagingParent, "escape")
	if err := os.WriteFile(sentinel, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if escaped := escapedEntries(t, agentsDir); !slices.Equal(escaped, []string{sentinel}) {
		t.Fatalf("escaped entries %v, want [%s]", escaped, sentinel)
	}
}

func TestNpmIntegrityMismatchIsAChecksumMismatch(t *testing.T) {
	t.Parallel()
	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{npmOutputs: []string{"npm error code EINTEGRITY\nnpm error sha512-... integrity checksum failed"}}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
	_, err := installer.Install(context.Background(), claude)
	if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_CHECKSUM_MISMATCH {
		t.Fatalf("kind %s", kind)
	}
	if len(runner.npmRuns) != 1 {
		t.Fatalf("npm runs %d", len(runner.npmRuns))
	}
}

func TestNpmFailureFailsAfterThreeAttempts(t *testing.T) {
	t.Parallel()
	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{npmOutputs: []string{"npm error network ECONNRESET", "npm error network ECONNRESET", "npm error network ECONNRESET"}}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
	_, err := installer.Install(context.Background(), claude)
	if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
		t.Fatalf("kind %s", kind)
	}
	if len(runner.npmRuns) != Attempts || !strings.Contains(err.Error(), "ECONNRESET") {
		t.Fatalf("npm runs %d, error %v", len(runner.npmRuns), err)
	}
	// A later start tries again: no marker was written.
	runner.npmOutputs = nil
	runner.npmRuns = nil
	if _, err := installer.Install(context.Background(), claude); err != nil {
		t.Fatal(err)
	}
}

func TestLastLine(t *testing.T) {
	t.Parallel()

	aligned := strings.Repeat("a", 297) + "é!"
	unaligned := strings.Repeat("a", 299)
	fourBytePrefix := strings.Repeat("a", 298)
	for _, tt := range []struct {
		name string
		out  string
		want string
	}{
		{name: "empty", out: " \n\t", want: "no output"},
		{name: "last nonempty line", out: "first\n  last  \n\t", want: "last"},
		{name: "aligned", out: aligned + "more", want: aligned},
		{name: "two-byte cut", out: unaligned + "émore", want: unaligned},
		{name: "four-byte cut", out: fourBytePrefix + "🙂more", want: fourBytePrefix},
		{name: "invalid UTF-8", out: "npm: \xff\xfe", want: "npm: \uFFFD"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := lastLine([]byte(tt.out)); got != tt.want {
				t.Errorf("lastLine() = %q, want %q", got, tt.want)
			}
		})
	}
}

// preinstalledNode creates a Node.js prefix like an image would have, with
// the adapter and its agent installed globally (the agent hoisted next to
// the adapter). An empty version leaves the package out.
func preinstalledNode(t *testing.T, installer *Installer, adapterVersion, agentVersion string) string {
	t.Helper()
	// The installer resolves symbolic links in the PATH entry before it probes
	// it. Return the real prefix so that tests compare the paths the installer
	// reports with paths that are already resolved: temporary directories sit
	// behind /var -> /private/var on macOS and behind 8.3 short names on
	// Windows.
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	archive := installer.Pins.Runtimes[pins.RuntimeNode].Targets[installer.Target]
	for _, file := range []string{archive.Executable, archive.NpmCli} {
		path := filepath.Join(prefix, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if adapterVersion != "" {
		adapterDir := filepath.Join(prefix, filepath.FromSlash(archive.GlobalModules), filepath.FromSlash(adapterName))
		writePackage(t, adapterDir, adapterVersion)
		entry := filepath.Join(adapterDir, "dist", "index.js")
		if err := os.MkdirAll(filepath.Dir(entry), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(entry, []byte("// adapter\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if agentVersion != "" {
		writePackage(t, filepath.Join(prefix, filepath.FromSlash(archive.GlobalModules), filepath.FromSlash(agentName)), agentVersion)
	}
	return prefix
}

func writePackage(t *testing.T, dir, version string) {
	t.Helper()
	if err := writePackageFile(dir, version); err != nil {
		t.Fatal(err)
	}
}

func writePackageFile(dir, version string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"version":"`+version+`"}`), 0o600)
}

func TestPreinstalledComponentsWithThePinnedVersion(t *testing.T) {
	t.Parallel()
	srv := newServer(t, nil, 100)
	runner := &fakeRunner{version: "v" + testVersion}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", strings.Repeat("0", 64)), pins.TargetLinuxAMD64, runner)
	prefix := preinstalledNode(t, installer, "0.113.0", "0.3.331")
	installer.LookPath = func(name string) (string, error) {
		if name != "node" {
			return "", errors.New("not found")
		}
		return filepath.Join(prefix, "bin", "node"), nil
	}
	result, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	resolved, _ := filepath.EvalSymlinks(prefix)
	if !result.RuntimePreinstalled || !result.AdapterPreinstalled || result.RuntimePath != filepath.Join(resolved, "bin", "node") ||
		result.AdapterEntry != filepath.Join(resolved, "lib", "node_modules", filepath.FromSlash(adapterName), "dist", "index.js") {
		t.Fatalf("result %+v", result)
	}
	if srv.requests.Load() != 0 || len(runner.npmRuns) != 0 {
		t.Fatalf("%d downloads, %d npm runs", srv.requests.Load(), len(runner.npmRuns))
	}
}

func TestIncompletePreinstalledAdapterUsesLockedInstall(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name       string
		target     pins.Target
		directory  bool
		npmOutputs []string
	}{
		{name: "missing entry", target: pins.TargetLinuxAMD64},
		{name: "entry is a directory", target: pins.TargetWindowsAMD64, directory: true},
		{name: "install failure", target: pins.TargetLinuxAMD64, npmOutputs: []string{"offline fixture failure", "offline fixture failure", "offline fixture failure"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			srv := newServer(t, nil, 100)
			runner := &fakeRunner{version: "v" + testVersion, npmOutputs: tc.npmOutputs}
			installer := newInstaller(t, testPins(t, srv.URL+"/node", strings.Repeat("0", 64)), tc.target, runner)
			prefix := preinstalledNode(t, installer, "0.113.0", "0.3.331")
			archive := installer.Pins.Runtimes[pins.RuntimeNode].Targets[tc.target]
			nodePath := filepath.Join(prefix, filepath.FromSlash(archive.Executable))
			installer.LookPath = func(string) (string, error) { return nodePath, nil }

			entry := filepath.Join(prefix, filepath.FromSlash(archive.GlobalModules), filepath.FromSlash(adapterName), "dist", "index.js")
			if err := os.Remove(entry); err != nil {
				t.Fatal(err)
			}
			if tc.directory {
				if err := os.Mkdir(entry, 0o700); err != nil {
					t.Fatal(err)
				}
			}

			result, err := installer.Install(context.Background(), claude)
			if srv.requests.Load() != 0 {
				t.Fatalf("unexpected runtime downloads: %d", srv.requests.Load())
			}
			if len(tc.npmOutputs) > 0 {
				if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
					t.Fatalf("install error kind = %s, want AGENT_INSTALL_FAILED", kind)
				}
				if len(runner.npmRuns) != Attempts || !strings.Contains(err.Error(), "offline fixture failure") {
					t.Fatalf("npm runs %d, error %v", len(runner.npmRuns), err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			resolved, err := filepath.EvalSymlinks(nodePath)
			if err != nil {
				t.Fatal(err)
			}
			localEntry := filepath.Join(installer.AgentsDir, "claude-code", "0.113.0", "node_modules", filepath.FromSlash(adapterName), "dist", "index.js")
			if !result.RuntimePreinstalled || result.AdapterPreinstalled || result.RuntimePath != resolved || result.AdapterEntry != localEntry {
				t.Fatalf("result %+v, want preinstalled runtime and local adapter at %s", result, localEntry)
			}
			if len(runner.npmRuns) != 1 || len(runner.npmRuns[0]) < 4 ||
				runner.npmRuns[0][0] != resolved || !slices.Equal(runner.npmRuns[0][2:4], []string{"ci", "--ignore-scripts"}) {
				t.Fatalf("npm runs %v, want one locked installation with %s", runner.npmRuns, resolved)
			}
		})
	}
}

func TestPreinstalledRuntimeWithAnotherAdapterVersion(t *testing.T) {
	t.Parallel()
	srv := newServer(t, nil, 100)
	runner := &fakeRunner{version: "v" + testVersion}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", strings.Repeat("0", 64)), pins.TargetLinuxAMD64, runner)
	prefix := preinstalledNode(t, installer, "0.100.0", "0.3.331")
	installer.LookPath = func(string) (string, error) { return filepath.Join(prefix, "bin", "node"), nil }
	result, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	if !result.RuntimePreinstalled || result.AdapterPreinstalled || len(runner.npmRuns) != 1 || srv.requests.Load() != 0 {
		t.Fatalf("result %+v, %d npm runs, %d downloads", result, len(runner.npmRuns), srv.requests.Load())
	}
}

func TestPreinstalledAdapterWithAnotherAgentVersion(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, prefix string){
		// The hoisted agent has another patch version.
		"hoisted": func(t *testing.T, prefix string) {
			writePackage(t, filepath.Join(prefix, "lib", "node_modules", filepath.FromSlash(agentName)), "0.3.332")
		},
		// A nested copy wins over the matching hoisted one.
		"nested": func(t *testing.T, prefix string) {
			writePackage(t, filepath.Join(prefix, "lib", "node_modules", filepath.FromSlash(adapterName), "node_modules", filepath.FromSlash(agentName)), "0.3.330")
		},
		// No agent package at all.
		"missing": func(t *testing.T, prefix string) {
			if err := os.RemoveAll(filepath.Join(prefix, "lib", "node_modules", filepath.FromSlash(agentName))); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			srv := newServer(t, nil, 100)
			runner := &fakeRunner{version: "v" + testVersion}
			installer := newInstaller(t, testPins(t, srv.URL+"/node", strings.Repeat("0", 64)), pins.TargetLinuxAMD64, runner)
			prefix := preinstalledNode(t, installer, "0.113.0", "0.3.331")
			change(t, prefix)
			installer.LookPath = func(string) (string, error) { return filepath.Join(prefix, "bin", "node"), nil }
			result, err := installer.Install(context.Background(), claude)
			if err != nil {
				t.Fatal(err)
			}
			if !result.RuntimePreinstalled || result.AdapterPreinstalled || len(runner.npmRuns) != 1 {
				t.Fatalf("result %+v, %d npm runs; want the locked adapter installation", result, len(runner.npmRuns))
			}
		})
	}
}

// TestPreinstalledLinkedAdapterResolvesTheAgentFromItsRealPath covers a global
// adapter that is a link to a workspace package. Node.js runs the entry by its
// real path, so it loads the agent from the workspace, not from the global
// prefix that the link sits in.
func TestPreinstalledLinkedAdapterResolvesTheAgentFromItsRealPath(t *testing.T) {
	t.Parallel()
	if !symlinksSupported(t) {
		t.Skip("symbolic links are not available")
	}
	for _, tc := range []struct {
		name string
		// workspaceAgent is the agent version hoisted in the workspace above
		// the adapter, nestedAgent the version nested in the adapter package.
		// An empty version leaves the package out.
		workspaceAgent, nestedAgent string
		// globalAgent is the version in the global node_modules.
		globalAgent string
		wantReuse   bool
	}{
		{name: "linked mismatch", workspaceAgent: "0.3.332", globalAgent: "0.3.331"},
		{name: "linked match", workspaceAgent: "0.3.331", globalAgent: "0.3.332", wantReuse: true},
		{name: "linked match without a global agent", workspaceAgent: "0.3.331", wantReuse: true},
		{name: "linked workspace without the agent", globalAgent: "0.3.331"},
		{name: "linked nested match wins over a hoisted mismatch", workspaceAgent: "0.3.332", nestedAgent: "0.3.331", globalAgent: "0.3.332", wantReuse: true},
		{name: "linked nested mismatch wins over a hoisted match", workspaceAgent: "0.3.331", nestedAgent: "0.3.330", globalAgent: "0.3.331"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newServer(t, nil, 100)
			runner := &fakeRunner{version: "v" + testVersion}
			installer := newInstaller(t, testPins(t, srv.URL+"/node", strings.Repeat("0", 64)), pins.TargetLinuxAMD64, runner)
			prefix := preinstalledNode(t, installer, "0.113.0", "")
			globalModules := filepath.Join(prefix, "lib", "node_modules")
			if tc.globalAgent != "" {
				writePackage(t, filepath.Join(globalModules, filepath.FromSlash(agentName)), tc.globalAgent)
			}

			// Replace the global adapter with a link to a workspace package.
			workspace, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			linked := filepath.Join(globalModules, filepath.FromSlash(adapterName))
			adapterDir := filepath.Join(workspace, "packages", "adapter")
			if err := os.MkdirAll(filepath.Dir(adapterDir), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(linked, adapterDir); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(adapterDir, linked); err != nil {
				t.Fatal(err)
			}
			if tc.workspaceAgent != "" {
				writePackage(t, filepath.Join(workspace, "node_modules", filepath.FromSlash(agentName)), tc.workspaceAgent)
			}
			if tc.nestedAgent != "" {
				writePackage(t, filepath.Join(adapterDir, "node_modules", filepath.FromSlash(agentName)), tc.nestedAgent)
			}
			installer.LookPath = func(string) (string, error) { return filepath.Join(prefix, "bin", "node"), nil }

			result, err := installer.Install(context.Background(), claude)
			if err != nil {
				t.Fatal(err)
			}
			wantRuns := 1
			if tc.wantReuse {
				wantRuns = 0
			}
			if !result.RuntimePreinstalled || result.AdapterPreinstalled != tc.wantReuse || len(runner.npmRuns) != wantRuns {
				t.Fatalf("result %+v, %d npm runs; want reuse %v and %d npm runs", result, len(runner.npmRuns), tc.wantReuse, wantRuns)
			}
		})
	}
}

func TestResolvedVersionSkipsNodeModulesDirectoriesLikeNode(t *testing.T) {
	t.Parallel()

	// Node.js never appends node_modules to a directory that is already named
	// node_modules, so a package directly inside it is a sibling, not a match.
	root := t.TempDir()
	entry := filepath.Join(root, "node_modules", "adapter", "dist", "index.js")
	if err := os.MkdirAll(filepath.Dir(entry), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolvedVersion(entry, agentName); got != "" {
		t.Fatalf("resolved %q without an agent package", got)
	}
	writePackage(t, filepath.Join(root, "node_modules", filepath.FromSlash(agentName)), "1.2.3")
	if got := resolvedVersion(entry, agentName); got != "1.2.3" {
		t.Fatalf("resolved %q, want the hoisted copy 1.2.3", got)
	}
	if got := resolvedVersion(filepath.Join(root, "missing.js"), agentName); got != "" {
		t.Fatalf("resolved %q for a missing entry", got)
	}
}

func TestPreinstalledRuntimeWithAnotherVersionIsNotUsed(t *testing.T) {
	t.Parallel()
	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{version: "v22.0.0"}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
	prefix := preinstalledNode(t, installer, "0.113.0", "0.3.331")
	installer.LookPath = func(string) (string, error) { return filepath.Join(prefix, "bin", "node"), nil }
	result, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	if result.RuntimePreinstalled || result.AdapterPreinstalled || srv.requests.Load() != 1 || runner.versionRuns != 1 {
		t.Fatalf("result %+v, %d downloads", result, srv.requests.Load())
	}
}

// preinstalledNpmCli returns the npm CLI path of the preinstalled prefix.
func preinstalledNpmCli(installer *Installer, prefix string) string {
	archive := installer.Pins.Runtimes[pins.RuntimeNode].Targets[installer.Target]
	return filepath.Join(prefix, filepath.FromSlash(archive.NpmCli))
}

func TestPreinstalledNpmCliMustBeARegularFile(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// prepare replaces the npm CLI of the prefix and returns false when
		// the platform cannot build the layout.
		prepare func(t *testing.T, npm string) bool
		reused  bool
	}{
		{name: "directory", prepare: func(t *testing.T, npm string) bool {
			if err := os.Remove(npm); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(npm, 0o700); err != nil {
				t.Fatal(err)
			}
			return true
		}},
		{name: "symlink to a directory", prepare: func(t *testing.T, npm string) bool {
			if !symlinksSupported(t) {
				return false
			}
			target := filepath.Join(t.TempDir(), "npm-dir")
			if err := os.Mkdir(target, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(npm); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, npm); err != nil {
				t.Fatal(err)
			}
			return true
		}},
		{name: "symlink to a regular file", reused: true, prepare: func(t *testing.T, npm string) bool {
			if !symlinksSupported(t) {
				return false
			}
			target := filepath.Join(t.TempDir(), "npm-real.js")
			if err := os.WriteFile(target, []byte("// npm\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(npm); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, npm); err != nil {
				t.Fatal(err)
			}
			return true
		}},
		{name: "regular file", reused: true, prepare: func(*testing.T, string) bool { return true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			archive := nodeTarGz(t, "node-linux")
			srv := newServer(t, archive, 0)
			runner := &fakeRunner{version: "v" + testVersion}
			installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
			prefix := preinstalledNode(t, installer, "0.113.0", "0.3.331")
			if !tc.prepare(t, preinstalledNpmCli(installer, prefix)) {
				t.Skip("symbolic links are not supported")
			}
			installer.LookPath = func(string) (string, error) { return filepath.Join(prefix, "bin", "node"), nil }

			result, err := installer.Install(context.Background(), claude)
			if err != nil {
				t.Fatal(err)
			}
			if result.RuntimePreinstalled != tc.reused {
				t.Fatalf("result %+v, want preinstalled runtime %v", result, tc.reused)
			}
			if tc.reused {
				if srv.requests.Load() != 0 {
					t.Fatalf("%d downloads, want 0", srv.requests.Load())
				}
				return
			}
			// The pinned archive supplies the runtime and its npm CLI, and the
			// adapter installation runs with both.
			archiveRoot := filepath.Join(installer.AgentsDir, "node", testVersion, "node-linux")
			archiveNpm := filepath.Join(archiveRoot, "lib", "node_modules", "npm", "bin", "npm-cli.js")
			if result.RuntimePath != filepath.Join(archiveRoot, "bin", "node") || !regularFile(archiveNpm) {
				t.Fatalf("result %+v is not the archive runtime", result)
			}
			if srv.requests.Load() != 1 || len(runner.npmRuns) != 1 || runner.npmRuns[0][0] != result.RuntimePath || runner.npmRuns[0][1] != archiveNpm {
				t.Fatalf("%d downloads, npm runs %v", srv.requests.Load(), runner.npmRuns)
			}
		})
	}
}

func TestPreinstalledRuntimeWithoutTheLayoutExecutableIsNotUsed(t *testing.T) {
	t.Parallel()

	if !symlinksSupported(t) {
		t.Skip("symbolic links are not supported")
	}
	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{version: "v" + testVersion}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
	prefix := preinstalledNode(t, installer, "0.113.0", "0.3.331")
	// PATH names node, but the link resolves to another basename inside the
	// prefix, so the layout path bin/node does not exist.
	realNode := filepath.Join(prefix, "bin", "node-real")
	if err := os.Rename(filepath.Join(prefix, "bin", "node"), realNode); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "node")
	if err := os.Symlink(realNode, link); err != nil {
		t.Fatal(err)
	}
	installer.LookPath = func(string) (string, error) { return link, nil }

	result, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	archiveRoot := filepath.Join(installer.AgentsDir, "node", testVersion, "node-linux")
	if result.RuntimePreinstalled || result.RuntimePath != filepath.Join(archiveRoot, "bin", "node") || !regularFile(result.RuntimePath) {
		t.Fatalf("result %+v is not the archive runtime", result)
	}
	if srv.requests.Load() != 1 || len(runner.npmRuns) != 1 || runner.npmRuns[0][0] != result.RuntimePath {
		t.Fatalf("%d downloads, npm runs %v", srv.requests.Load(), runner.npmRuns)
	}
}

func TestPreinstalledRuntimeThatDiffersFromTheLayoutExecutableIsNotUsed(t *testing.T) {
	t.Parallel()

	archive := nodeTarGz(t, "node-linux")
	srv := newServer(t, archive, 0)
	runner := &fakeRunner{version: "v" + testVersion}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", digest(archive)), pins.TargetLinuxAMD64, runner)
	prefix := preinstalledNode(t, installer, "0.113.0", "0.3.331")
	// PATH resolves to sbin/node, which reports the pinned version. The
	// reconstructed layout path bin/node is a different regular file that was
	// never probed, and npm is present.
	probed := filepath.Join(prefix, "sbin", "node")
	if err := os.MkdirAll(filepath.Dir(probed), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(probed, []byte("probed"), 0o700); err != nil {
		t.Fatal(err)
	}
	installer.LookPath = func(string) (string, error) { return probed, nil }

	result, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	archiveRoot := filepath.Join(installer.AgentsDir, "node", testVersion, "node-linux")
	if result.RuntimePreinstalled || result.AdapterPreinstalled || result.RuntimePath != filepath.Join(archiveRoot, "bin", "node") || !regularFile(result.RuntimePath) {
		t.Fatalf("result %+v is not the archive runtime", result)
	}
	if !slices.Equal(runner.versionNames, []string{probed}) {
		t.Fatalf("version probes %v", runner.versionNames)
	}
	if srv.requests.Load() != 1 || len(runner.npmRuns) != 1 || runner.npmRuns[0][0] != result.RuntimePath {
		t.Fatalf("%d downloads, npm runs %v", srv.requests.Load(), runner.npmRuns)
	}
}

func TestPreinstalledRuntimeThroughASymlinkToTheLayoutExecutableIsUsed(t *testing.T) {
	t.Parallel()

	if !symlinksSupported(t) {
		t.Skip("symbolic links are not supported")
	}
	srv := newServer(t, nil, 100)
	runner := &fakeRunner{version: "v" + testVersion}
	installer := newInstaller(t, testPins(t, srv.URL+"/node", strings.Repeat("0", 64)), pins.TargetLinuxAMD64, runner)
	prefix := preinstalledNode(t, installer, "0.113.0", "0.3.331")
	layoutNode := filepath.Join(prefix, "bin", "node")
	link := filepath.Join(t.TempDir(), "node")
	if err := os.Symlink(layoutNode, link); err != nil {
		t.Fatal(err)
	}
	installer.LookPath = func(string) (string, error) { return link, nil }

	result, err := installer.Install(context.Background(), claude)
	if err != nil {
		t.Fatal(err)
	}
	if !result.RuntimePreinstalled || result.RuntimePath != layoutNode || srv.requests.Load() != 0 {
		t.Fatalf("result %+v, %d downloads", result, srv.requests.Load())
	}
}

func TestUnsupportedTargetFails(t *testing.T) {
	t.Parallel()
	installer := newInstaller(t, testPins(t, "https://example.invalid/node", strings.Repeat("0", 64)), pins.TargetDarwinARM64, &fakeRunner{})
	_, err := installer.Install(context.Background(), claude)
	if kind := installKind(t, err); kind != sandcrewv1.BridgeErrorKind_BRIDGE_ERROR_KIND_AGENT_INSTALL_FAILED {
		t.Fatalf("kind %s", kind)
	}
}
