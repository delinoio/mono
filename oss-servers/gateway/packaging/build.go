// SPDX-License-Identifier: Apache-2.0

// Command delino-gateway builds local release candidates. It never publishes them.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const gatewayDir = "oss-servers/gateway"

var platforms = []string{"amd64", "arm64"}
var versionPattern = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9]+([.-][A-Za-z0-9]+)*)?$`)

// The source directories of the release archive: every repository package that
// the command or the console compiles.
var sources = []string{
	"apps/gateway", "cmds/delino-gateway", gatewayDir, "protos/delino/gateway",
	"cmds/internal/credstore", "internal/atomicfile", "internal/backoff", "internal/filelock", "internal/fsutil", "internal/logto", "packages/delino-i18n",
	"packages/delino-ui",
}

type candidate struct {
	Version, Revision string
	Archives          map[string]string
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("release check failed", "error", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 3 && args[0] == "build" && versionPattern.MatchString(args[1]) {
		return build(args[1], args[2])
	}
	if len(args) == 2 && args[0] == "images" {
		rev, err := revision()
		if err != nil {
			return err
		}
		c, err := inspect(args[1], rev)
		if err != nil {
			return err
		}
		return images(c, args[1])
	}
	return errors.New("usage: build vMAJOR.MINOR.PATCH OUT | images OUT")
}

func command(dir, arch, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if arch != "" {
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch, "GOWORK=off", "GOFLAGS=")
	}
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

func revision() (string, error) {
	b, err := command("", "", "git", "rev-parse", "HEAD")
	return strings.TrimSpace(string(b)), err
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0644)
}

func build(version, out string) error {
	rev, err := revision()
	if err != nil {
		return err
	}
	// Untracked files and local secrets must never reach Go embed or the Docker context.
	args := append([]string{"archive", rev, "--", "go.mod", "go.sum",
		"package.json", "pnpm-lock.yaml", "pnpm-workspace.yaml", "patches"}, sources...)
	tree, err := command("", "", "git", args...)
	if err != nil {
		return err
	}
	src, err := os.MkdirTemp("", "delino-gateway-source-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(src)
	extract := exec.Command("tar", "-xf", "-", "-C", src)
	extract.Stdin = bytes.NewReader(tree)
	extract.Stderr = os.Stderr
	if err = extract.Run(); err != nil {
		return err
	}
	// Build once from the archived sources and lockfile for both targets. The
	// filter includes the workspace packages that the console compiles.
	if _, err = command(src, "", "pnpm", "--filter", "@apps/gateway...", "install", "--frozen-lockfile", "--ignore-scripts"); err != nil {
		return fmt.Errorf("install console dependencies: %w", err)
	}
	if _, err = command(src, "", "pnpm", "--filter", "@apps/gateway", "build"); err != nil {
		return fmt.Errorf("build console: %w", err)
	}
	// The root notice also covers hosted services. Ship the gateway's own
	// Apache terms and attribution from the same revision as the executable.
	for _, name := range []string{"LICENSE", "NOTICE"} {
		if err = os.Rename(filepath.Join(src, gatewayDir, name), filepath.Join(src, name)); err != nil {
			return err
		}
	}
	if err = os.Mkdir(out, 0755); err != nil {
		return err
	}
	c := candidate{version, rev, map[string]string{}}
	for _, arch := range platforms {
		name := c.name(arch)
		if _, err = command(src, arch, "go", "build", "-mod=readonly", "-buildvcs=false", "-trimpath", "-tags=timetzdata,gateway_console", "-ldflags=-X main.version="+version, "-o", "delino-gateway", "./cmds/delino-gateway"); err != nil {
			return err
		}
		notices, err := licenses(src, arch)
		if err != nil {
			return err
		}
		if err = os.WriteFile(filepath.Join(src, "THIRD_PARTY_NOTICES"), notices, 0644); err != nil {
			return err
		}
		path := filepath.Join(out, name)
		if err = archive(src, path); err != nil {
			return err
		}
		digest, err := checksum(path)
		if err != nil {
			return err
		}
		c.Archives[name] = digest
		slog.Info("built archive", "file", name, "revision", rev, "sha256", digest)
	}
	if err = os.WriteFile(filepath.Join(out, "SHA256SUMS"), []byte(c.sums()), 0644); err != nil {
		return err
	}
	return writeJSON(filepath.Join(out, "candidate.json"), c)
}

func archive(src, path string) (err error) {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	defer func() { err = errors.Join(err, tw.Close(), gz.Close(), f.Close()) }()
	for _, name := range []string{"delino-gateway", "LICENSE", "NOTICE", "THIRD_PARTY_NOTICES"} {
		b, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			return err
		}
		if len(b) == 0 {
			return fmt.Errorf("empty package member %s", name)
		}
		mode := int64(0644)
		if name == "delino-gateway" {
			mode = 0755
		}
		if err = tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(b))}); err != nil {
			return err
		}
		if _, err = tw.Write(b); err != nil {
			return err
		}
	}
	return nil
}

func checksum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Read the license files for the actual packages selected for each target.
// Collect nested notices too, e.g. third-party code vendored by the Go runtime.
func licenses(src, arch string) ([]byte, error) {
	data, err := command(src, arch, "go", "list", "-mod=readonly", "-tags=timetzdata,gateway_console", "-deps", "-json=Dir,Module,Standard", "./cmds/delino-gateway")
	if err != nil {
		return nil, err
	}
	notices, err := os.ReadFile(filepath.Join(src, "apps", "gateway", "dist", "console", "notices.txt"))
	if err != nil {
		return nil, fmt.Errorf("read console notices: %w", err)
	}
	var out bytes.Buffer
	out.Write(notices)
	dec := json.NewDecoder(bytes.NewReader(data))
	seen := map[string]bool{}
	for dec.More() {
		var pkg struct {
			Dir      string
			Standard bool
			Module   *struct {
				Path, Version, Dir string
				Main               bool
				Replace            *struct{}
			}
		}
		if err = dec.Decode(&pkg); err != nil {
			return nil, err
		}
		root, label := runtime.GOROOT(), runtime.Version()
		if !pkg.Standard {
			if pkg.Module == nil || pkg.Module.Replace != nil {
				return nil, errors.New("missing module metadata or unpinned replacement")
			}
			if pkg.Module.Main {
				continue
			}
			root, label = pkg.Module.Dir, pkg.Module.Path+"@"+pkg.Module.Version
		}
		for dir := pkg.Dir; !seen[dir]; dir = filepath.Dir(dir) {
			rel, err := filepath.Rel(root, dir)
			if err != nil || !filepath.IsLocal(rel) {
				return nil, fmt.Errorf("package outside module %s", label)
			}
			seen[dir] = true
			entries, err := os.ReadDir(dir)
			if err != nil {
				return nil, err
			}
			hasLicense := false
			for _, entry := range entries {
				name := strings.ToUpper(entry.Name())
				if !entry.Type().IsRegular() || strings.HasSuffix(name, ".GO") || !(strings.HasPrefix(name, "LICENSE") || strings.HasPrefix(name, "NOTICE") || name == "COPYING" || name == "PATENTS") {
					continue
				}
				b, err := os.ReadFile(filepath.Join(dir, entry.Name()))
				if err != nil {
					return nil, err
				}
				fmt.Fprintf(&out, "\n--- %s / %s ---\n%s\n", label, filepath.Join(rel, entry.Name()), b)
				hasLicense = hasLicense || len(b) > 0 && (strings.HasPrefix(name, "LICENSE") || name == "COPYING")
			}
			if dir == root {
				// Homebrew keeps the Go license beside libexec rather than inside GOROOT.
				if !hasLicense && pkg.Standard && filepath.Base(dir) == "libexec" {
					b, err := os.ReadFile(filepath.Join(filepath.Dir(dir), "LICENSE"))
					if err != nil {
						return nil, err
					}
					fmt.Fprintf(&out, "\n--- %s / LICENSE ---\n%s\n", label, b)
					hasLicense = len(b) > 0
				}
				if !hasLicense {
					return nil, fmt.Errorf("no license for %s", label)
				}
				break
			}
		}
	}
	return out.Bytes(), nil
}
