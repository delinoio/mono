// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// stubKernelDocker replaces docker for build-kernel.sh. It records its
// NUL-separated arguments in $STUB_LOG_DIR/docker.args and writes the kernel
// and config using the production copy commands against the mounted stage.
const stubKernelDocker = `#!/usr/bin/env bash
set -euo pipefail
printf '%s\0' "$@" >"$STUB_LOG_DIR/docker.args"
out_dir=""
out_name=""
cache_dir=""
prev=""
mount_source() {
  local v="${1#type=bind,}"
  v="${v%,readonly}"
  v="${v%,target=*}"
  case "$v" in
    \"*) v="${v#\"source=}"; v="${v%\"}"; v="${v//\"\"/\"}" ;;
    *) v="${v#source=}" ;;
  esac
  printf '%s' "$v"
}
for arg in "$@"; do
  case "$arg" in
    OUT_NAME=*) out_name="${arg#OUT_NAME=}" ;;
  esac
  if [ "$prev" = "--mount" ]; then
    case "$arg" in
      *,target=/out) out_dir="$(mount_source "$arg")" ;;
      # Record the host directory that the container would see, which the
      # stage cleanup removes after the build when the source is an alias.
      *,target=/cache) cache_dir="$(mount_source "$arg")"
        (cd -P -- "$cache_dir" && pwd -P && printf .) >"$STUB_LOG_DIR/cache.real" ;;
    esac
  fi
  prev="$arg"
done
built=vmlinux
OUT_NAME="$out_name"
cd "$STUB_LOG_DIR"
printf 'kernel%s' "${STUB_KERNEL_GENERATION:-}" >"$built"
printf 'config%s' "${STUB_KERNEL_GENERATION:-}" >.config
if [ "${STUB_KERNEL_LATE_DIRECTORY:-}" = yes ]; then
  mkdir "$out_dir/$out_name"
  printf 'keep' >"$out_dir/$out_name/sentinel"
  # Record the directory before the host removes the stage on failure.
  trap 'command cp -R -- "$out_dir/$out_name" "$STUB_LOG_DIR/staged-directory"' EXIT
fi
if [ -n "${STUB_KERNEL_FINAL_DIRECTORY:-}" ]; then
  mkdir "$STUB_KERNEL_FINAL_DIRECTORY"
  printf 'keep' >"$STUB_KERNEL_FINAL_DIRECTORY/sentinel"
fi
cp() {
  # Model the container's GNU cp -T on both Linux and macOS hosts.
  local no_target_directory=false
  if [ "$1" = -T ]; then
    no_target_directory=true
    shift
  fi
  if [ "$1" = -- ]; then
    shift
  fi
  if "$no_target_directory" && [ -d "$out_dir/${2#/out/}" ]; then
    echo "output path is a directory: $2" >&2
    return 1
  fi
  if [ "${STUB_KERNEL_CONFIG_COPY_FAIL:-}" = yes ] && [ "$1" = .config ]; then
    exit 37
  fi
  command cp -- "$1" "$out_dir/${2#/out/}"
}
copies="$(printf '%s\n' "${!#}" | sed -n '/^    cp /p')"
[ -n "$copies" ]
eval "$copies"
exit "${STUB_KERNEL_BUILD_STATUS:-0}"
`

// stubShasum checks the input and prints the known fixture checksum.
const stubShasum = `#!/usr/bin/env bash
IFS= read -r input || :
[ "$#" -eq 2 ] && [ "$1" = -a ] && [ "$2" = 256 ] && [ "$input" = kernel ] || exit 4
printf '%s  -\n' '` + fixtureKernelSHA256 + `'
`

const stubFailedShasum = "#!/usr/bin/env bash\nexit 3\n"

const fixtureKernelSHA256 = "6923dd1bc0460082c5d55a831908c24a282860b7f1cd6c2b79cf1bc8857c639c"

const stubSha256sum = `#!/usr/bin/env bash
IFS= read -r input || :
[ "$#" -eq 0 ] && [ "$input" = kernel ] || exit 4
printf '%s  -\n' '` + fixtureKernelSHA256 + `'
`

type kernelBuild struct {
	t       *testing.T
	script  string
	stub    string // directory with the fixture commands
	logs    string
	work    string // working directory of the script, where ./vmlinux goes
	home    string
	goCache string
}

// goCachePath returns the directory that `go env GOCACHE` printed. The command
// prints the exact path followed by one line feed, so only that terminator is
// removed: a space at the end of the path belongs to the directory name, and
// the build script must receive it unchanged.
func goCachePath(out []byte) string {
	return strings.TrimSuffix(string(out), "\n")
}

func newKernelBuild(t *testing.T) *kernelBuild {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the kernel build script runs on Linux and macOS hosts, not on Windows")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skipf("bash is not available: %v", err)
	}
	cache, err := exec.Command("go", "env", "GOCACHE").Output()
	if err != nil {
		t.Fatalf("locate the host Go build cache: %v", err)
	}
	script, err := filepath.Abs("build-kernel.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	b := &kernelBuild{
		t:       t,
		script:  script,
		stub:    filepath.Join(dir, "bin"),
		logs:    filepath.Join(dir, "logs"),
		work:    filepath.Join(dir, "work"),
		home:    filepath.Join(dir, "home"),
		goCache: goCachePath(cache),
	}
	for _, d := range []string{b.stub, b.logs, b.work, b.home} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"docker": withDockerLifecycle(stubKernelDocker), "shasum": stubShasum} {
		if err := os.WriteFile(filepath.Join(b.stub, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"bash", "basename", "cat", "chmod", "cp", "dirname", "go", "id", "ln", "mkdir", "mktemp", "mv", "rm", "rmdir", "sed", "sleep"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(b.stub, name)); err != nil {
			t.Fatal(err)
		}
	}
	return b
}

// run runs build-kernel.sh from the working directory with the given
// OWNSAND_KERNEL_CACHE (unset when cache is nil) and returns its combined
// output and exit error.
func (b *kernelBuild) run(cache *string, extra ...string) (string, error) {
	b.t.Helper()
	return b.runOutput("./vmlinux", cache, extra...)
}

func (b *kernelBuild) runOutput(output string, cache *string, extra ...string) (string, error) {
	b.t.Helper()
	ctx, cancel := context.WithTimeout(b.t.Context(), 30*time.Second)
	defer cancel()
	cmd := b.command(ctx, output, cache, extra...)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (b *kernelBuild) command(ctx context.Context, output string, cache *string, extra ...string) *exec.Cmd {
	b.t.Helper()
	cmd := exec.CommandContext(ctx, "bash", b.script, "amd64", output)
	cmd.Dir = b.work
	for _, kv := range os.Environ() {
		// A caller's DOCKER_DEFAULT_PLATFORM would turn the unset-platform
		// scenarios into explicit-platform ones.
		if strings.HasPrefix(kv, "OWNSAND_KERNEL_CACHE=") || strings.HasPrefix(kv, "HOME=") ||
			strings.HasPrefix(kv, "OLDPWD=") || strings.HasPrefix(kv, "DOCKER_DEFAULT_PLATFORM=") {
			continue
		}
		cmd.Env = append(cmd.Env, kv)
	}
	cmd.Env = append(cmd.Env,
		"HOME="+b.home,
		"GOCACHE="+b.goCache,
		"PATH="+b.stub,
		"STUB_LOG_DIR="+b.logs,
	)
	if cache != nil {
		cmd.Env = append(cmd.Env, "OWNSAND_KERNEL_CACHE="+*cache)
	}
	cmd.Env = append(cmd.Env, extra...)
	return cmd
}

// dockerArgs returns the arguments of the recorded docker call, or nil when
// docker did not run.
func (b *kernelBuild) dockerArgs() []string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.logs, "docker.args"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		b.t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}

// bindMount is a parsed `--mount type=bind` argument.
type bindMount struct {
	source, target string
	readOnly       bool
}

// parseBindMount reads a --mount value the way the Docker CLI does: it trims
// the whole value, reads one CSV record of key=value fields, and rejects a
// field whose key or value has leading or trailing whitespace. A test that
// parses a source with such whitespace fails, as `docker create` does.
func parseBindMount(t *testing.T, arg string) bindMount {
	t.Helper()
	value := strings.TrimSpace(arg)
	if value == "" {
		t.Fatalf("mount %q is empty", arg)
	}
	fields, err := csv.NewReader(strings.NewReader(value)).Read()
	if err != nil {
		t.Fatalf("mount %q is not valid CSV: %v", arg, err)
	}
	var m bindMount
	var bind bool
	for _, field := range fields {
		key, value, hasValue := strings.Cut(field, "=")
		if strings.TrimSpace(key) != key {
			t.Fatalf("mount %q: option %q should not have whitespace", arg, key)
		}
		if hasValue {
			if trimmed := strings.TrimSpace(value); trimmed == "" || trimmed != value {
				t.Fatalf("mount %q: value of %q should not be empty or have whitespace", arg, key)
			}
		}
		switch key {
		case "type":
			bind = value == "bind"
		case "source":
			m.source = value
		case "target":
			m.target = value
		case "readonly":
			m.readOnly = true
		default:
			t.Fatalf("mount %q has the unexpected field %q", arg, field)
		}
	}
	if !bind {
		t.Fatalf("mount %q is not a bind mount", arg)
	}
	return m
}

// bindMounts returns every --mount argument, parsed. It fails the test when
// the arguments still use -v or -v-style volume flags.
func bindMounts(t *testing.T, args []string) []bindMount {
	t.Helper()
	var mounts []bindMount
	for i, arg := range args {
		if arg == "-v" || arg == "--volume" {
			t.Fatalf("docker arguments use %s, which splits a host path on a colon: %q", arg, args)
		}
		if arg == "--mount" && i+1 < len(args) {
			mounts = append(mounts, parseBindMount(t, args[i+1]))
		}
	}
	return mounts
}

// mountAt returns the one mount whose target is target.
func mountAt(t *testing.T, args []string, target string) bindMount {
	t.Helper()
	var found []bindMount
	for _, m := range bindMounts(t, args) {
		if m.target == target {
			found = append(found, m)
		}
	}
	if len(found) != 1 {
		t.Fatalf("mounts at %s = %v, want exactly one (docker arguments %q)", target, found, args)
	}
	return found[0]
}

// wantCacheMount fails the test unless docker ran with exactly one cache
// mount of the host directory dir, which must exist. It returns the recorded source.
func (b *kernelBuild) wantCacheMount(dir string) string {
	b.t.Helper()
	args := b.dockerArgs()
	if args == nil {
		b.t.Fatal("docker did not run")
	}
	mount := mountAt(b.t, args, "/cache")
	if mount.source != dir || mount.readOnly {
		b.t.Fatalf("cache mount = %+v, want a writable mount of %q", mount, dir)
	}
	info, err := os.Stat(mount.source)
	if err != nil || !info.IsDir() {
		b.t.Fatalf("the cache directory %q does not exist as a directory: %v", mount.source, err)
	}
	return mount.source
}

// recordedCacheDir returns the host directory that the stub container saw
// behind its /cache mount. The mount source can be an alias that the stage
// cleanup removes after the build, so the stub records the resolved directory
// while the container runs.
func (b *kernelBuild) recordedCacheDir() string {
	b.t.Helper()
	data, err := os.ReadFile(filepath.Join(b.logs, "cache.real"))
	if err != nil {
		b.t.Fatalf("the stub container did not record its cache directory: %v", err)
	}
	// The stub ends the record with a marker that keeps the trailing newlines.
	dir, ok := strings.CutSuffix(string(data), "\n.")
	if !ok {
		b.t.Fatalf("unexpected cache directory record %q", data)
	}
	return dir
}

// wantAliasedCacheMount fails the test unless docker ran with exactly one
// writable cache mount whose source differs from dir (Docker would trim or
// rewrite dir; parseBindMount fails on a source that it would) and whose
// directory is dir, which must exist.
func (b *kernelBuild) wantAliasedCacheMount(dir string) {
	b.t.Helper()
	args := b.dockerArgs()
	if args == nil {
		b.t.Fatal("docker did not run")
	}
	mount := mountAt(b.t, args, "/cache")
	if mount.readOnly || mount.source == dir || mount.source == strings.TrimSpace(dir) {
		b.t.Fatalf("cache mount = %+v, want a writable alias of %q", mount, dir)
	}
	if got := b.recordedCacheDir(); got != dir {
		b.t.Fatalf("the container saw the cache directory %q, want %q", got, dir)
	}
}

// realPath resolves symbolic links of a directory the way the script's
// `cd -P && pwd -P` does, for example /var to /private/var on macOS.
func realPath(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// A bare name is a Docker named volume when it reaches docker unchanged, so
// the script mounts the directory that it created under the working
// directory by its absolute path, even if CDPATH contains the same name.
func TestBuildKernelBareCacheNameMountsDirectoryUnderWorkingDirectory(t *testing.T) {
	b := newKernelBuild(t)
	name := "kernel-cache"
	searchDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(searchDir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	seeded := filepath.Join(b.work, name)
	if err := os.Mkdir(seeded, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(seeded, "linux-6.18.64.tar.xz"), []byte("archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := b.run(&name, "CDPATH="+searchDir); err != nil {
		t.Fatalf("build-kernel.sh failed: %v\n%s", err, out)
	}
	b.wantCacheMount(filepath.Join(realPath(t, b.work), name))
	if _, err := os.Stat(filepath.Join(seeded, "linux-6.18.64.tar.xz")); err != nil {
		t.Fatalf("the seeded archive is not in the mounted directory: %v", err)
	}
}

// A bare name whose directory does not exist yet is created under the
// working directory.
func TestBuildKernelBareCacheNameCreatesDirectory(t *testing.T) {
	b := newKernelBuild(t)
	name := "fresh-cache"
	if out, err := b.run(&name); err != nil {
		t.Fatalf("build-kernel.sh failed: %v\n%s", err, out)
	}
	b.wantCacheMount(filepath.Join(realPath(t, b.work), "fresh-cache"))
}

func TestBuildKernelCacheResolvesSymlinkBeforeParent(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	physical := filepath.Join(b.work, "physical")
	child := filepath.Join(physical, "child")
	wantCache := filepath.Join(physical, "cache")
	lexicalCache := filepath.Join(b.work, "cache")
	for _, dir := range []string{child, wantCache, lexicalCache} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(child, filepath.Join(b.work, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wantCache, "sentinel"), []byte("physical"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lexicalCache, "sentinel"), []byte("lexical"), 0o644); err != nil {
		t.Fatal(err)
	}

	cache := "link/../cache"
	if out, err := b.run(&cache); err != nil {
		t.Fatalf("build-kernel.sh failed: %v\n%s", err, out)
	}
	source := b.wantCacheMount(realPath(t, wantCache))
	if got, err := os.ReadFile(filepath.Join(source, "sentinel")); err != nil || string(got) != "physical" {
		t.Fatalf("cache sentinel: got %q, want physical (read error: %v)", got, err)
	}
}

func TestBuildKernelCacheAcceptsHyphenPrefixedNames(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		cache  string
		oldpwd bool
	}{
		{"dash with OLDPWD unset", "-", false},
		{"dash with OLDPWD set", "-", true},
		{"hyphen prefix", "-cache", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newKernelBuild(t)
			var extra []string
			if c.oldpwd {
				extra = append(extra, "OLDPWD="+b.home)
			}
			if out, err := b.run(&c.cache, extra...); err != nil {
				t.Fatalf("build-kernel.sh failed: %v\n%s", err, out)
			}
			b.wantCacheMount(filepath.Join(realPath(t, b.work), c.cache))
		})
	}
}

// The fixture passes the host Go build cache to the child by its exact path,
// including whitespace that ends the directory name.
func TestGoCachePathKeepsTrailingSpace(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, out, want string }{
		{"trailing space", "/home/u/cache \n", "/home/u/cache "},
		{"no trailing whitespace", "/home/u/cache\n", "/home/u/cache"},
		{"without terminator", "/home/u/cache", "/home/u/cache"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := goCachePath([]byte(tc.out)); got != tc.want {
				t.Fatalf("goCachePath(%q) = %q, want %q", tc.out, got, tc.want)
			}
		})
	}
}

// The child of the fixture receives the exact GOCACHE of the host, also when
// the directory name ends in a space.
func TestBuildKernelFixtureKeepsTrailingSpaceInGoCache(t *testing.T) { //nolint:paralleltest // Not parallel: t.Setenv changes the process environment.
	cache := filepath.Join(t.TempDir(), "cache ")
	if err := os.Mkdir(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOCACHE", cache)
	b := newKernelBuild(t)
	if b.goCache != cache {
		t.Fatalf("fixture GOCACHE = %q, want %q", b.goCache, cache)
	}
	if !slices.Contains(b.command(t.Context(), "./vmlinux", nil).Env, "GOCACHE="+cache) {
		t.Fatalf("the child environment does not carry GOCACHE=%q", cache)
	}
}

// An absolute override with a space stays one quoted argument.
func TestBuildKernelAbsoluteCacheWithSpaceIsOneArgument(t *testing.T) {
	b := newKernelBuild(t)
	cache := filepath.Join(t.TempDir(), "kernel cache dir")
	if out, err := b.run(&cache); err != nil {
		t.Fatalf("build-kernel.sh failed: %v\n%s", err, out)
	}
	b.wantCacheMount(filepath.Join(realPath(t, filepath.Dir(cache)), "kernel cache dir"))
}

// Docker trims the value of a --mount field and rejects a source with trailing
// whitespace, and the CSV reader folds a carriage return and line feed pair.
// A cache path with such characters reaches the same host directory through
// an alias that Docker reads unchanged.
func TestBuildKernelCachePathsThatDockerWouldRewriteReachTheSameDirectory(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, cache string }{
		{"one trailing newline", "kernel-cache\n"},
		{"two trailing newlines", "kernel-cache\n\n"},
		{"trailing space", "kernel-cache "},
		{"trailing spaces", "kernel-cache   "},
		{"trailing tab", "kernel-cache\t"},
		{"trailing carriage return", "kernel-cache\r"},
		{"trailing carriage return and line feed", "kernel-cache\r\n"},
		{"trailing vertical tab and form feed", "kernel-cache\v\f"},
		{"trailing no-break space", "kernel-cache\u00a0"},
		{"trailing ideographic space", "kernel-cache\u3000"},
		{"carriage return inside the name", "kernel\rcache"},
		{"carriage return and line feed inside the name", "kernel\r\ncache"},
		{"carriage return in a parent directory", "parent\r/kernel-cache"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newKernelBuild(t)
			cache := filepath.Join(t.TempDir(), tc.cache)
			if err := os.MkdirAll(cache, 0o755); err != nil {
				t.Fatal(err)
			}
			const archive = "linux-6.18.64.tar.xz"
			if err := os.WriteFile(filepath.Join(cache, archive), []byte("archive"), 0o644); err != nil {
				t.Fatal(err)
			}
			if out, err := b.run(&cache); err != nil {
				t.Fatalf("build-kernel.sh failed: %v\n%s", err, out)
			}
			b.wantAliasedCacheMount(realPath(t, cache))
			if _, err := os.Stat(filepath.Join(cache, archive)); err != nil {
				t.Fatalf("the cache directory lost its archive: %v", err)
			}
			if trimmed := strings.TrimSpace(cache); trimmed != cache {
				if _, err := os.Lstat(trimmed); !os.IsNotExist(err) {
					t.Fatalf("the trimmed cache path %q should be absent, stat error: %v", trimmed, err)
				}
			}
		})
	}
}

// A cache path that Docker reads unchanged keeps its mount source as it is,
// so the alias does not change the mount of an ordinary path.
func TestBuildKernelCachePathsThatDockerReadsUnchangedKeepTheirSource(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, cache string }{
		{"plain", "kernel-cache"},
		{"space inside", "kernel cache"},
		{"leading space in the name", " kernel-cache"},
		{"colon", "with:colon"},
		{"comma", "with,comma"},
		{"double quote", `with"quote`},
		{"newline inside", "kernel\ncache"},
		{"colon comma and quote", `a:b,c"d`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newKernelBuild(t)
			cache := filepath.Join(t.TempDir(), tc.cache)
			if err := os.MkdirAll(cache, 0o755); err != nil {
				t.Fatal(err)
			}
			if out, err := b.run(&cache); err != nil {
				t.Fatalf("build-kernel.sh failed: %v\n%s", err, out)
			}
			b.wantCacheMount(realPath(t, cache))
			if got := b.recordedCacheDir(); got != realPath(t, cache) {
				t.Fatalf("the container saw %q, want %q", got, realPath(t, cache))
			}
			for _, arg := range b.dockerArgs() {
				if strings.Contains(arg, "mount-alias") {
					t.Fatalf("an ordinary path got an alias: %q", arg)
				}
			}
		})
	}
}

// When no alias can name a mount source, the script stops before docker runs
// and says so. A stage inside a directory with a carriage return is such a
// case, because the alias would live in the stage.
func TestBuildKernelFailsBeforeDockerWhenNoAliasCanNameTheStage(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	parent := filepath.Join(b.work, "parent\r")
	if err := os.Mkdir(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(b.home, "cache")
	out, err := b.runOutput(filepath.Join(parent, "vmlinux"), &cache)
	if err == nil || !strings.Contains(out, "cannot bind the path to Docker") {
		t.Fatalf("build-kernel.sh in a directory with a carriage return: %v\n%s", err, out)
	}
	if args := b.dockerArgs(); args != nil {
		t.Fatalf("docker ran: %q", args)
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 0 {
		t.Fatalf("the failed build left %v in %q (read error: %v)", entries, parent, err)
	}
}

// Without an override the cache is under $HOME/.cache/ownsand-kernel.
func TestBuildKernelDefaultCacheIsUnderHome(t *testing.T) {
	b := newKernelBuild(t)
	if out, err := b.run(nil); err != nil {
		t.Fatalf("build-kernel.sh failed: %v\n%s", err, out)
	}
	b.wantCacheMount(filepath.Join(realPath(t, b.home), ".cache", "ownsand-kernel"))
}

// A cache path that cannot become a directory stops the script with a
// non-zero status before docker runs.
func TestBuildKernelCachePathThatIsAFileFailsBeforeDocker(t *testing.T) {
	b := newKernelBuild(t)
	file := filepath.Join(b.work, "not-a-directory")
	if err := os.WriteFile(file, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, cache := range []string{file, "not-a-directory"} {
		if out, err := b.run(&cache); err == nil {
			t.Fatalf("build-kernel.sh with cache %q succeeded, want failure\n%s", cache, out)
		}
		if args := b.dockerArgs(); args != nil {
			t.Fatalf("docker ran with cache %q: %q", cache, args)
		}
	}
}

func TestBuildKernelPreservesTrailingNewlinesInOutputPaths(t *testing.T) {
	for _, tc := range []struct {
		name     string
		output   string
		physical string
		trimmed  string
	}{
		{"basename", "guest\n\n", "guest\n\n", "guest"},
		{"literal parent", "parent\n\n/vmlinux", "parent\n\n/vmlinux", "parent/vmlinux"},
		{"symlink parent", "alias/vmlinux", "parent\n\n/vmlinux", "parent/vmlinux"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newKernelBuild(t)
			parent := filepath.Join(b.work, filepath.Dir(tc.physical))
			trimmedParent := filepath.Join(b.work, filepath.Dir(tc.trimmed))
			for _, dir := range []string{parent, trimmedParent} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if alias := filepath.Dir(tc.output); alias != filepath.Dir(tc.physical) {
				if err := os.Symlink(parent, filepath.Join(b.work, alias)); err != nil {
					t.Fatal(err)
				}
			}
			b.writeOutput(tc.physical, "old-kernel")
			b.writeOutput(tc.physical+".config", "old-config")
			b.writeOutput(tc.trimmed, "trimmed-kernel")
			b.writeOutput(tc.trimmed+".config", "trimmed-config")

			out, err := b.runOutput(tc.output, nil)
			if err != nil || !strings.Contains(out, "wrote "+tc.output+" ("+fixtureKernelSHA256+")") {
				t.Fatalf("build-kernel.sh output %q: %v\n%s", tc.output, err, out)
			}
			b.requireOutput(tc.physical, "kernel")
			b.requireOutput(tc.physical+".config", "config")
			b.requireOutput(tc.trimmed, "trimmed-kernel")
			b.requireOutput(tc.trimmed+".config", "trimmed-config")

			args := b.dockerArgs()
			if want := "OUT_NAME=" + filepath.Base(tc.physical); !slices.Contains(args, want) {
				t.Fatalf("docker arguments lack %q: %q", want, args)
			}
			stage := filepath.Dir(mountAt(t, args, "/out").source)
			if want := realPath(t, parent); stage == "" || filepath.Dir(stage) != want {
				t.Fatalf("docker stage %q should be in %q", stage, want)
			}
			if _, err := os.Lstat(stage); !os.IsNotExist(err) {
				t.Fatalf("stage %q should be absent after the build: %v", stage, err)
			}
			lock := filepath.Join(parent, kernelLockName)
			if info, err := os.Lstat(lock); err != nil || !info.Mode().IsRegular() {
				t.Fatalf("want a regular lock at %q: %v, %v", lock, info, err)
			}
			if trimmedParent != parent {
				lock := filepath.Join(trimmedParent, kernelLockName)
				if _, err := os.Lstat(lock); !os.IsNotExist(err) {
					t.Fatalf("trimmed sibling lock %q should be absent: %v", lock, err)
				}
			}
		})
	}
}

func TestBuildKernelRejectsTrailingSlashInOutputPath(t *testing.T) {
	t.Parallel()
	for _, prior := range []string{"absent", "existing"} {
		t.Run(prior, func(t *testing.T) {
			b := newKernelBuild(t)
			kernel, config := "", ""
			if prior == "existing" {
				kernel, config = "old-kernel", "old-config"
				b.writeOutput("vmlinux", kernel)
				b.writeOutput("vmlinux.config", config)
			}

			cache := filepath.Join(b.work, "kernel-cache")
			out, err := b.runOutput("vmlinux/", &cache)
			requireBuildFailure(t, out, err, "kernel output path must name a file: vmlinux/")
			if args := b.dockerArgs(); args != nil {
				t.Fatalf("docker ran with a trailing slash in the output path: %q", args)
			}
			if _, err := os.Lstat(cache); !os.IsNotExist(err) {
				t.Fatalf("cache path should be absent: %v", err)
			}
			b.requireOutputPair(kernel, config)
			b.requireNoStage()
		})
	}
}

func TestBuildKernelRejectsDirectoryAtOutput(t *testing.T) {
	for _, name := range []string{"vmlinux", "vmlinux.config"} {
		for _, when := range []string{"existing", "during build"} {
			t.Run(name+"/"+when, func(t *testing.T) {
				b := newKernelBuild(t)
				path := filepath.Join(b.work, name)
				other := "vmlinux"
				if name == other {
					other = "vmlinux.config"
				}
				b.writeOutput(other, "old-"+other)
				var env []string
				if when == "existing" {
					if err := os.Mkdir(path, 0o755); err != nil {
						t.Fatal(err)
					}
					b.writeOutput(filepath.Join(name, "sentinel"), "keep")
				} else {
					env = append(env, "STUB_KERNEL_FINAL_DIRECTORY="+path)
				}
				out, err := b.run(nil, env...)
				requireBuildFailure(t, out, err, "kernel output path is a directory:")
				if !strings.Contains(out, name+"\n") {
					t.Fatalf("failure did not name %s:\n%s", name, out)
				}
				if ran := b.dockerArgs() != nil; ran != (when == "during build") {
					t.Fatalf("docker ran = %t with %s directory", ran, when)
				}
				requireSentinelDirectory(t, path)
				b.requireOutput(other, "old-"+other)
				b.requireNoStage()
			})
		}
	}
}

func TestBuildKernelRejectsDirectoryAtStagedKernel(t *testing.T) {
	t.Run("during build", func(t *testing.T) {
		b := newKernelBuild(t)
		out, err := b.run(nil, "STUB_KERNEL_LATE_DIRECTORY=yes")
		requireSentinelDirectory(t, filepath.Join(b.logs, "staged-directory"))
		requireBuildFailure(t, out, err, "output path is a directory: /out/vmlinux")
		b.requireOutputPair("", "")
		b.requireNoStage()
	})
}

func requireSentinelDirectory(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil || len(entries) != 1 || entries[0].Name() != "sentinel" {
		t.Fatalf("directory %s should contain only the sentinel, got %v, %v", path, entries, err)
	}
	data, err := os.ReadFile(filepath.Join(path, "sentinel"))
	if err != nil || string(data) != "keep" {
		t.Fatalf("sentinel = %q, %v", data, err)
	}
}

func requireBuildFailure(t *testing.T, out string, err error, diagnostic string) {
	t.Helper()
	if err == nil || !strings.Contains(out, diagnostic) || strings.Contains(out, "wrote ") {
		t.Fatalf("want a failure with %q and no success message, got %v\n%s", diagnostic, err, out)
	}
}

func (b *kernelBuild) writeOutput(name, contents string) {
	b.t.Helper()
	if err := os.WriteFile(filepath.Join(b.work, name), []byte(contents), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *kernelBuild) requireOutput(name, want string) {
	b.t.Helper()
	got, err := os.ReadFile(filepath.Join(b.work, name))
	if want == "" && os.IsNotExist(err) {
		return
	}
	if want == "" || err != nil || string(got) != want {
		b.t.Fatalf("%s = %q, %v, want %q (empty means absent)", name, got, err, want)
	}
}

func (b *kernelBuild) requireOutputPair(kernel, config string) {
	b.t.Helper()
	b.requireOutput("vmlinux", kernel)
	b.requireOutput("vmlinux.config", config)
}

func (b *kernelBuild) requireNoStage() {
	b.t.Helper()
	if stages := pathsWithPrefix(b.t, b.work, ".ownsand-kernel-stage."); len(stages) != 0 {
		b.t.Fatalf("want no staging directories, got %v", stages)
	}
}

func TestBuildKernelContainerFailurePreservesOutputs(t *testing.T) {
	for _, failure := range []string{"STUB_KERNEL_CONFIG_COPY_FAIL=yes", "STUB_KERNEL_BUILD_STATUS=23"} {
		for _, prior := range []string{"first build", "rebuild"} {
			t.Run(failure+"/"+prior, func(t *testing.T) {
				b := newKernelBuild(t)
				kernel, config := "", ""
				if prior == "rebuild" {
					kernel, config = "old-kernel", "old-config"
					b.writeOutput("vmlinux", kernel)
					b.writeOutput("vmlinux.config", config)
				}
				out, err := b.run(nil, failure)
				requireBuildFailure(t, out, err, "kernel build failed for ./vmlinux")
				b.requireOutputPair(kernel, config)
				b.requireNoStage()
			})
		}
	}
}

const stubKernelMove = `#!/usr/bin/env bash
set -euo pipefail
case "$3" in
  */out/vmlinux)
    if [ "${STUB_KERNEL_PAUSE_RENAME:-}" = yes ]; then
      printf 'ready\n'
      IFS= read -r release && [ "$release" = go ] || exit 89
    fi
    ;;
  */out/vmlinux.config)
    case "${STUB_KERNEL_MOVE_FAILURE:-}" in
      sidecar) exit 42 ;;
      late-directory)
        mkdir "${4}vmlinux.config"
        printf 'keep' >"${4}vmlinux.config/sentinel"
        ;;
    esac
    ;;
  */previous/vmlinux)
    if [ "${STUB_KERNEL_RESTORE_FAILURE:-}" = yes ]; then
      exit 43
    fi
    ;;
esac
exec "$STUB_REAL_MV" "$@"
`

func (b *kernelBuild) stubMove() string {
	b.t.Helper()
	path := filepath.Join(b.stub, "mv")
	realMV, err := os.Readlink(path)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(stubKernelMove), 0o755); err != nil {
		b.t.Fatal(err)
	}
	return "STUB_REAL_MV=" + realMV
}

func TestBuildKernelPublicationRollsBack(t *testing.T) {
	for _, prior := range []string{"first build", "rebuild"} {
		t.Run(prior, func(t *testing.T) {
			b := newKernelBuild(t)
			realMV := b.stubMove()
			kernel, config := "", ""
			if prior == "rebuild" {
				kernel, config = "old-kernel", "old-config"
				b.writeOutput("vmlinux", kernel)
				b.writeOutput("vmlinux.config", config)
			}
			out, err := b.run(nil, realMV, "STUB_KERNEL_MOVE_FAILURE=sidecar")
			requireBuildFailure(t, out, err, "could not publish kernel output: "+filepath.Join(realPath(t, b.work), "vmlinux.config"))
			b.requireOutputPair(kernel, config)
			b.requireNoStage()

			out, err = b.run(nil, realMV)
			if err != nil || !strings.Contains(out, "wrote ./vmlinux ("+fixtureKernelSHA256+")") {
				t.Fatalf("retry failed: %v\n%s", err, out)
			}
			b.requireOutputPair("kernel", "config")
			b.requireNoStage()
		})
	}
}

func TestBuildKernelPublicationPreservesLateDirectory(t *testing.T) {
	b := newKernelBuild(t)
	b.writeOutput("vmlinux", "old-kernel")
	path := filepath.Join(realPath(t, b.work), "vmlinux.config")
	out, err := b.run(nil, b.stubMove(), "STUB_KERNEL_MOVE_FAILURE=late-directory")
	requireBuildFailure(t, out, err, "could not publish kernel output: "+path)
	requireSentinelDirectory(t, path)
	b.requireOutput("vmlinux", "old-kernel")
	b.requireNoStage()
}

const kernelLockName = ".ownsand-kernel-publish.lock"

func (b *kernelBuild) requireRegularLock() os.FileInfo {
	b.t.Helper()
	info, err := os.Lstat(filepath.Join(b.work, kernelLockName))
	if err != nil {
		b.t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		b.t.Fatalf("want a regular lock file, got %v", info.Mode())
	}
	return info
}

func TestBuildKernelPublicationLockOutlivesPublisherDuringRename(t *testing.T) {
	b := newKernelBuild(t)
	b.writeOutput("vmlinux", "old-kernel")
	b.writeOutput("vmlinux.config", "old-config")
	realMV := b.stubMove()
	holder := b.command(t.Context(), "./vmlinux", nil, realMV, "STUB_KERNEL_PAUSE_RENAME=yes")
	release, notify := startPublicationMutator(t, holder, filepath.Join(b.logs, "publisher.log"))
	lock := b.requireRegularLock()

	compete := func() {
		t.Helper()
		out, err := b.run(nil, realMV)
		path := filepath.Join(realPath(t, b.work), kernelLockName)
		requireBuildFailure(t, out, err, "could not acquire kernel publication lock: "+path+": another publisher holds the lock")
		b.requireOutputPair("old-kernel", "old-config")
	}
	compete()
	killPublisher(t, holder)
	compete()

	if _, err := io.WriteString(release, "go\n"); err != nil {
		t.Fatal(err)
	}
	// The shim execs the real mv. EOF waits for that child to finish.
	if line, err := notify.ReadString('\n'); line != "" || err != io.EOF {
		t.Fatalf("waiting for the orphaned rename: got %q, %v", line, err)
	}
	b.requireOutputPair("kernel", "old-config")

	if out, err := b.run(nil, realMV); err != nil {
		t.Fatalf("retry after the rename exited failed: %v\n%s", err, out)
	}
	b.requireOutputPair("kernel", "config")
	if !os.SameFile(lock, b.requireRegularLock()) {
		t.Fatal("the retry replaced the persistent lock file")
	}
}

func TestBuildKernelPublicationRejectsLegacyLockDirectory(t *testing.T) {
	b := newKernelBuild(t)
	b.writeOutput("vmlinux", "old-kernel")
	b.writeOutput("vmlinux.config", "old-config")
	path := filepath.Join(realPath(t, b.work), kernelLockName)
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(kernelLockName, "sentinel")
	b.writeOutput(sentinel, "keep")
	out, err := b.run(nil)
	requireBuildFailure(t, out, err, "legacy kernel publication lock directory: "+path)
	if !strings.Contains(out, "Confirm no older kernel builder is active before removing the empty directory with rmdir.") {
		t.Fatalf("missing legacy lock recovery guidance:\n%s", out)
	}
	b.requireOutputPair("old-kernel", "old-config")
	requireSentinelDirectory(t, path)
	b.requireNoStage()

	// Both builders have exited. Model removal of an empty legacy directory.
	if err := os.Remove(filepath.Join(b.work, sentinel)); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("rmdir", path).CombinedOutput(); err != nil {
		t.Fatalf("rmdir failed: %v\n%s", err, out)
	}
	if out, err := b.run(nil); err != nil {
		t.Fatalf("retry after rmdir failed: %v\n%s", err, out)
	}
	b.requireRegularLock()
	b.requireOutputPair("kernel", "config")
	b.requireNoStage()
}

func TestBuildKernelPublicationRejectsSymbolicLinkAtLockPath(t *testing.T) {
	b := newKernelBuild(t)
	b.writeOutput("vmlinux", "old-kernel")
	b.writeOutput("vmlinux.config", "old-config")
	path := filepath.Join(realPath(t, b.work), kernelLockName)
	if err := os.Symlink("vmlinux", path); err != nil {
		t.Fatal(err)
	}
	out, err := b.run(nil)
	requireBuildFailure(t, out, err, "kernel publication lock path is not a regular file: "+path)
	if target, err := os.Readlink(path); err != nil || target != "vmlinux" {
		t.Fatalf("lock symlink target = %q, %v", target, err)
	}
	b.requireOutputPair("old-kernel", "old-config")
	b.requireNoStage()
}

func TestBuildKernelPublicationRejectsFIFOAtLockPath(t *testing.T) {
	b := newKernelBuild(t)
	b.writeOutput("vmlinux", "old-kernel")
	b.writeOutput("vmlinux.config", "old-config")
	path := filepath.Join(realPath(t, b.work), kernelLockName)
	if out, err := exec.Command("mkfifo", path).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo failed: %v\n%s", err, out)
	}
	out, err := b.run(nil)
	requireBuildFailure(t, out, err, "kernel publication lock path is not a regular file: "+path)
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("want the original FIFO, got %v, %v", info, err)
	}
	b.requireOutputPair("old-kernel", "old-config")
	b.requireNoStage()
}

func TestBuildKernelPublicationReservesLockPath(t *testing.T) {
	b := newKernelBuild(t)
	if out, err := b.run(nil); err != nil {
		t.Fatalf("initial build failed: %v\n%s", err, out)
	}
	lock := b.requireRegularLock()
	alias := filepath.Join(b.work, "lock-alias")
	if err := os.Link(filepath.Join(b.work, kernelLockName), alias); err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{"./" + kernelLockName, alias} {
		out, err := b.runOutput(output, nil)
		requireBuildFailure(t, out, err, "kernel output path is reserved for the kernel publication lock: "+output)
		b.requireOutput(filepath.Base(output)+".config", "")
		if !os.SameFile(lock, b.requireRegularLock()) {
			t.Fatal("the rejected output replaced the persistent lock file")
		}
	}
	if info, err := os.Lstat(alias); err != nil || !os.SameFile(lock, info) {
		t.Fatalf("the rejected output replaced the lock alias: %v, %v", info, err)
	}
	b.requireOutputPair("kernel", "config")
	b.requireNoStage()
}

func TestBuildKernelRetainsRecoveryFiles(t *testing.T) {
	b := newKernelBuild(t)
	b.writeOutput("vmlinux", "old-kernel")
	b.writeOutput("vmlinux.config", "old-config")
	out, err := b.run(nil, b.stubMove(), "STUB_KERNEL_MOVE_FAILURE=sidecar", "STUB_KERNEL_RESTORE_FAILURE=yes")
	work := realPath(t, b.work)
	requireBuildFailure(t, out, err, "could not restore "+filepath.Join(work, "vmlinux")+"\n")
	stages := pathsWithPrefix(t, work, ".ownsand-kernel-stage.")
	if len(stages) != 1 {
		t.Fatalf("want one retained stage, got %v", stages)
	}
	if !strings.Contains(out, "kernel rollback incomplete; recovery files are in "+stages[0]) {
		t.Fatalf("failure did not identify the retained stage:\n%s", out)
	}
	saved, err := os.ReadFile(filepath.Join(stages[0], "previous", "vmlinux"))
	if err != nil || string(saved) != "old-kernel" {
		t.Fatalf("saved kernel = %q, %v", saved, err)
	}
	b.requireOutputPair("kernel", "old-config")
}

// stubFailingStageRemoval replaces rm. It fails to remove the kernel staging
// directory itself and runs the real rm for every other call. The stage is left in
// place, so the caller can inspect it.
const stubFailingStageRemoval = `#!/usr/bin/env bash
for arg in "$@"; do
  case "$arg" in
    # Files inside the stage, such as the container record, go through.
    */.ownsand-kernel-stage.*/*) ;;
    */.ownsand-kernel-stage.*)
      if [ "${STUB_FAIL_STAGE_REMOVAL:-}" = yes ]; then
        exit 1
      fi
      ;;
  esac
done
exec "$STUB_REAL_RM" "$@"
`

// stubFailingStageRemoval installs the failing rm and returns the environment
// entry that names the real one.
func (b *kernelBuild) stubFailingStageRemoval() string {
	b.t.Helper()
	path := filepath.Join(b.stub, "rm")
	realRM, err := os.Readlink(path)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(stubFailingStageRemoval), 0o755); err != nil {
		b.t.Fatal(err)
	}
	return "STUB_REAL_RM=" + realRM
}

// A published kernel is complete, but a stage that cannot be removed still
// makes the build fail, so a caller does not read the leftover as success.
func TestBuildKernelStageRemovalFailureAfterPublicationExitsNonzero(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	realRM := b.stubFailingStageRemoval()
	out, err := b.run(nil, realRM, "STUB_FAIL_STAGE_REMOVAL=yes")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("want exit status 1, got %v\n%s", err, out)
	}
	stages := pathsWithPrefix(t, realPath(t, b.work), ".ownsand-kernel-stage.")
	if len(stages) != 1 {
		t.Fatalf("want the stage that could not be removed, got %v", stages)
	}
	if !strings.Contains(out, "could not remove kernel staging directory: "+stages[0]+"\n") {
		t.Fatalf("want the staging removal diagnostic, got:\n%s", out)
	}
	// Publication finished before the cleanup failed, so the files stay.
	b.requireOutputPair("kernel", "config")
}

func TestBuildKernelStageRemovalFailureKeepsEarlierStatus(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	realRM := b.stubFailingStageRemoval()
	out, err := b.run(nil, realRM, "STUB_FAIL_STAGE_REMOVAL=yes", "STUB_KERNEL_BUILD_STATUS=23")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 {
		t.Fatalf("want the build status 23, got %v\n%s", err, out)
	}
	if !strings.Contains(out, "could not remove kernel staging directory: ") {
		t.Fatalf("want the staging removal diagnostic, got:\n%s", out)
	}
}

func TestBuildKernelSuccessfulCleanupExitsZero(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	realRM := b.stubFailingStageRemoval()
	out, err := b.run(nil, realRM)
	if err != nil || !strings.Contains(out, "wrote ./vmlinux ("+fixtureKernelSHA256+")") {
		t.Fatalf("want success, got %v\n%s", err, out)
	}
	b.requireOutputPair("kernel", "config")
	b.requireNoStage()
}

// The image builder asks the nested kernel builder to stay quiet; a standalone
// run keeps its success line.
func TestBuildKernelQuietSwitchSuppressesOnlyTheSuccessLine(t *testing.T) {
	t.Parallel()
	b := newKernelBuild(t)
	out, err := b.run(nil, "OWNSAND_KERNEL_QUIET=yes")
	if err != nil || strings.Contains(out, "wrote ") {
		t.Fatalf("want a quiet success, got %v\n%s", err, out)
	}
	b.requireOutputPair("kernel", "config")
	b = newKernelBuild(t)
	out, err = b.run(nil, "OWNSAND_KERNEL_QUIET=yes", "STUB_KERNEL_BUILD_STATUS=23")
	requireBuildFailure(t, out, err, "kernel build failed for ./vmlinux")
}

func TestBuildKernelChecksumTools(t *testing.T) {
	for _, tc := range []struct {
		name     string
		shasum   string
		fallback bool
		want     string
	}{
		{"preferred tool fails", stubFailedShasum, true, "could not compute SHA-256 for ./vmlinux"},
		{"malformed checksum", "#!/usr/bin/env bash\nprintf 'bad checksum\\n'\n", true, "could not compute SHA-256 for ./vmlinux"},
		{"both tools absent", "", false, "install shasum or sha256sum"},
		{"fallback succeeds", "", true, "wrote ./vmlinux (" + fixtureKernelSHA256 + ")"},
	} {
		for _, prior := range []string{"first build", "rebuild"} {
			t.Run(tc.name+"/"+prior, func(t *testing.T) {
				b := newKernelBuild(t)
				kernel, config := "", ""
				if prior == "rebuild" {
					kernel, config = "old-kernel", "old-config"
					b.writeOutput("vmlinux", kernel)
					b.writeOutput("vmlinux.config", config)
				}
				path := filepath.Join(b.stub, "shasum")
				if tc.shasum == "" {
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(path, []byte(tc.shasum), 0o755); err != nil {
					t.Fatal(err)
				}
				if tc.fallback {
					if err := os.WriteFile(filepath.Join(b.stub, "sha256sum"), []byte(stubSha256sum), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				out, err := b.run(nil)
				wantSuccess := tc.shasum == "" && tc.fallback
				if (err == nil) != wantSuccess || strings.Contains(out, "wrote ") != wantSuccess || !strings.Contains(out, tc.want) {
					t.Fatalf("want %q (success = %t), got %v\n%s", tc.want, wantSuccess, err, out)
				}
				if wantSuccess {
					kernel, config = "kernel", "config"
				}
				b.requireOutputPair(kernel, config)
				b.requireNoStage()
			})
		}
	}
}

// Docker must receive literal host paths: a colon would split a -v value, and
// a comma or double quote would split a --mount value unless it is quoted.
func TestBuildKernelMountsHostPathsWithSpecialCharacters(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, dir string }{
		{"plain", "plain"},
		{"colon", "with:colon"},
		{"comma and quote", `a:b,c"d`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := newKernelBuild(t)
			outDir := filepath.Join(b.work, "out-"+tc.dir)
			cache := filepath.Join(b.work, "cache-"+tc.dir)
			for _, dir := range []string{outDir, cache} {
				if err := os.Mkdir(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if out, err := b.runOutput(filepath.Join(outDir, "vmlinux"), &cache); err != nil {
				t.Fatalf("build-kernel.sh failed: %v\n%s", err, out)
			}
			b.wantCacheMount(filepath.Join(realPath(t, b.work), "cache-"+tc.dir))
			args := b.dockerArgs()
			src := mountAt(t, args, "/src")
			if want := realPath(t, filepath.Dir(b.script)); src.source != want || !src.readOnly {
				t.Fatalf("source mount = %+v, want read-only %q", src, want)
			}
			out := mountAt(t, args, "/out")
			if want := realPath(t, outDir); filepath.Dir(out.source) == out.source || filepath.Dir(filepath.Dir(out.source)) != want || out.readOnly {
				t.Fatalf("output mount = %+v, want a writable directory in a stage inside %q", out, want)
			}
		})
	}
}
