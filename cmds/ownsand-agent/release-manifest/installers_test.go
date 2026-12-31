// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/update"
)

func TestInstallersShareSignatureAndNeverReplaceUpdateAssets(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	dir := f.artifacts(t, "bin", "binary", PlatformDarwinArm64, PlatformWindowsAmd64, PlatformWindowsArm64)
	out := filepath.Join(f.dir, "manifest.json")
	args := []string{"add-release", "--version", "0.1.0", "--binary", "ownsand-agent", "--platforms", "darwin-arm64,windows-amd64,windows-arm64", "--installers", "--artifacts", dir, "--url-prefix", urlPrefix, "--out", out}
	if err := f.run(t, args...); err == nil {
		t.Fatal("accepted missing installers")
	}
	assets := []string{"ownsand-agent-darwin-arm64.pkg", "ownsand-agent-windows-amd64-setup.exe", "ownsand-agent-windows-arm64-setup.exe"}
	for _, name := range assets {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.run(t, args...); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := decodeManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Releases[0].Installers) != 3 {
		t.Fatal("expected three signed installer records")
	}
	f.writeSignedCurrent(t, out, raw)
	sigText, err := os.ReadFile(out + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	sig, err := base64.StdEncoding.DecodeString(string(sigText))
	if err != nil {
		t.Fatal(err)
	}
	m, err := update.Verify(raw, sig, []ed25519.PublicKey{f.pub})
	if err != nil {
		t.Fatal(err)
	}
	for i, installer := range parsed.Releases[0].Installers {
		if installer.URL != urlPrefix+"/"+assets[i] || installer.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(assets[i]))) {
			t.Fatalf("bad installer: %+v", installer)
		}
		artifact, err := m.Artifact("0.1.0", installer.Platform)
		if err != nil || strings.HasSuffix(artifact.URL, assets[i]) {
			t.Fatalf("invalid self-update: %+v, %v", artifact, err)
		}
	}
	args = append(args, "--current", out, "--current-signature", out+".sig")
	if err := f.run(t, args...); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, assets[0]), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.run(t, args...); !errors.Is(err, errChangedRelease) {
		t.Fatalf("replaced installer: %v", err)
	}
}

func TestMacOSInstallerKeepsOtherUpdateBinaries(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	dir := f.artifacts(t, "bin", "binary", PlatformDarwinArm64, PlatformWindowsAmd64)
	out := filepath.Join(f.dir, "manifest.json")
	args := []string{"add-release", "--version", "0.1.0", "--binary", "ownsand-agent", "--platforms", "darwin-arm64,windows-amd64", "--macos-installer", "--artifacts", dir, "--url-prefix", urlPrefix, "--out", out}
	if err := f.run(t, args...); err == nil {
		t.Fatal("accepted missing macOS package")
	}
	const pkg = "ownsand-agent-darwin-arm64.pkg"
	if err := os.WriteFile(filepath.Join(dir, pkg), []byte(pkg), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.run(t, args...); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	m, err := decodeManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	r := m.Releases[0]
	if len(r.Artifacts) != 2 || r.Artifacts[1].Platform != string(PlatformWindowsAmd64) || len(r.Installers) != 1 || r.Installers[0].URL != urlPrefix+"/"+pkg {
		t.Fatalf("unexpected release: %+v", r)
	}
	if err := f.run(t, append(args, "--installers")...); err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
		t.Fatalf("conflicting options: %v", err)
	}
	if err := f.run(t, append(args, "--platforms", "windows-amd64")...); err == nil {
		t.Fatal("accepted a macOS installer without a macOS executable")
	}
	f.writeSignedCurrent(t, out, raw)
	const setup = "ownsand-agent-windows-amd64-setup.exe"
	if err := os.WriteFile(filepath.Join(dir, setup), []byte(setup), 0600); err != nil {
		t.Fatal(err)
	}
	args = append(args, "--current", out, "--current-signature", out+".sig")
	if err := f.run(t, args...); err != nil {
		t.Fatal(err)
	}
	if err := f.run(t, append(args, "--macos-installer=false", "--installers")...); !errors.Is(err, errChangedRelease) {
		t.Fatalf("changed installer selection on retry: %v", err)
	}
}
