// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/releasekeys"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/update"
)

const urlPrefix = "https://github.com/delinoio/mono/releases/download/ownsand-agent%400.1.0"

type fixture struct {
	dir     string
	keyFile string
	pemText string
	pub     ed25519.PublicKey
}

// newFixture generates a key pair with `keygen` and makes its public key the
// only built-in key.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	f := &fixture{dir: dir, keyFile: filepath.Join(dir, "release.pem")}
	var out bytes.Buffer
	if err := run([]string{"keygen", f.keyFile}, nil, &out, os.Getenv, quietLogger()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(f.keyFile)
	if err != nil {
		t.Fatal(err)
	}
	// Windows has no Unix permission bits: Go reports a writable file as
	// 0666 there, so only Linux and macOS can check the mode.
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode %v, want 0600", info.Mode().Perm())
	}
	pemBytes, err := os.ReadFile(f.keyFile)
	if err != nil {
		t.Fatal(err)
	}
	f.pemText = string(pemBytes)
	keys, err := releasekeys.Decode([]string{strings.TrimSpace(out.String())})
	if err != nil {
		t.Fatal(err)
	}
	f.pub = keys[0]
	setBuiltinKeys(t, f.pub)
	return f
}

func setBuiltinKeys(t *testing.T, keys ...ed25519.PublicKey) {
	t.Helper()
	previous := builtinKeys
	builtinKeys = func() ([]ed25519.PublicKey, error) { return keys, nil }
	t.Cleanup(func() { builtinKeys = previous })
}

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func (f *fixture) run(t *testing.T, args ...string) error {
	t.Helper()
	getenv := func(name string) string {
		if name == EnvSigningKey {
			return f.pemText
		}
		return ""
	}
	return run(args, nil, io.Discard, getenv, quietLogger())
}

// artifacts writes one executable per platform and returns the directory.
func (f *fixture) artifacts(t *testing.T, name, content string, ps ...Platform) string {
	t.Helper()
	dir := filepath.Join(f.dir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if err := os.WriteFile(filepath.Join(dir, assetName("ownsand-agent", p)), []byte(content+string(p)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func (f *fixture) addRelease(t *testing.T, current, version, artifactDir, out string, ps string) error {
	t.Helper()
	args := []string{"add-release", "--version", version, "--binary", "ownsand-agent", "--platforms", ps,
		"--artifacts", artifactDir, "--url-prefix", urlPrefix, "--out", out}
	if current != "" {
		args = append(args, "--current", current, "--current-signature", current+".sig")
	}
	return f.run(t, args...)
}

// writeSignedCurrent signs the exact bytes, including invalid test inputs.
func (f *fixture) writeSignedCurrent(t *testing.T, path string, raw []byte) {
	t.Helper()
	key, err := parsePrivateKey([]byte(f.pemText))
	if err != nil {
		t.Fatal(err)
	}
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw))
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".sig", []byte(sig), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestManifestSchemaMatchesTheAgent(t *testing.T) {
	t.Parallel()
	if manifestSchema != update.ManifestSchema {
		t.Fatalf("manifestSchema = %d, update.ManifestSchema = %d", manifestSchema, update.ManifestSchema)
	}
}

func TestArtifactLimitMatchesTheAgent(t *testing.T) {
	t.Parallel()
	if maxArtifactBytes != update.MaxArtifactBytes {
		t.Fatalf("maxArtifactBytes = %d, update.MaxArtifactBytes = %d", maxArtifactBytes, update.MaxArtifactBytes)
	}
}

func TestSignatureLimitMatchesTheAgent(t *testing.T) {
	t.Parallel()
	if maxSignatureBytes != update.MaxSignatureBytes {
		t.Fatalf("maxSignatureBytes = %d, update.MaxSignatureBytes = %d", maxSignatureBytes, update.MaxSignatureBytes)
	}
}

func TestReleaseRoundTripVerifiesWithTheAgent(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	all := "linux-amd64,linux-arm64,darwin-arm64,windows-amd64,windows-arm64"
	first := filepath.Join(f.dir, "first.json")
	art1 := f.artifacts(t, "a1", "one", PlatformLinuxAmd64, PlatformLinuxArm64, PlatformDarwinArm64, PlatformWindowsAmd64, PlatformWindowsArm64)
	if err := f.addRelease(t, "", "0.1.0", art1, first, all); err != nil {
		t.Fatal(err)
	}
	if err := f.run(t, "sign", "--manifest", first, "--out", first+".sig"); err != nil {
		t.Fatal(err)
	}
	if err := f.run(t, "verify", "--manifest", first, "--signature", first+".sig"); err != nil {
		t.Fatal(err)
	}

	second := filepath.Join(f.dir, "second.json")
	art2 := f.artifacts(t, "a2", "two", PlatformLinuxAmd64, PlatformLinuxArm64, PlatformDarwinArm64, PlatformWindowsAmd64, PlatformWindowsArm64)
	if err := f.addRelease(t, first, "0.2.0", art2, second, all); err != nil {
		t.Fatal(err)
	}
	if err := f.run(t, "sign", "--manifest", second, "--out", second+".sig"); err != nil {
		t.Fatal(err)
	}

	manifestBytes, _ := os.ReadFile(second)
	sigText, _ := os.ReadFile(second + ".sig")
	sig, err := update.DecodeSignature(sigText)
	if err != nil {
		t.Fatal(err)
	}
	m, err := update.Verify(manifestBytes, sig, []ed25519.PublicKey{f.pub})
	if err != nil {
		t.Fatalf("the agent rejects the manifest: %v", err)
	}
	if m.Sequence != 2 {
		t.Fatalf("agent decoded sequence %d, want 2", m.Sequence)
	}
	if len(m.Releases) != 2 || m.Releases[0].Default || !m.Releases[1].Default {
		t.Fatalf("releases %+v, want 0.1.0 then the default 0.2.0", m.Releases)
	}
	if m.RevokedVersions == nil {
		t.Fatal("revoked_versions is null")
	}
	a, err := m.Artifact("0.2.0", "windows-arm64")
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte("twowindows-arm64"))
	if a.SHA256 != hex.EncodeToString(want[:]) || a.URL != urlPrefix+"/ownsand-agent-windows-arm64.exe" {
		t.Fatalf("artifact %+v", a)
	}
	if _, err := m.Artifact("0.1.0", "darwin-arm64"); err != nil {
		t.Fatalf("the earlier release was dropped: %v", err)
	}
}

func TestAddReleaseKeepsRevokedVersionsAndIsIdempotent(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	current := filepath.Join(f.dir, "current.json")
	art := f.artifacts(t, "a", "x", PlatformLinuxAmd64)
	seed := []byte(`{"schema":1,"sequence":1,"releases":[{"version":"0.1.0","default":true,"artifacts":[{"platform":"linux-amd64","url":"https://example.test/a","sha256":"` + strings.Repeat("a", 64) + `"}]}],"revoked_versions":["0.0.9"]}`)
	f.writeSignedCurrent(t, current, seed)
	next := filepath.Join(f.dir, "next.json")
	if err := f.addRelease(t, current, "0.2.0", art, next, "linux-amd64"); err != nil {
		t.Fatal(err)
	}
	var m manifest
	b, _ := os.ReadFile(next)
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.RevokedVersions) != 1 || m.RevokedVersions[0] != "0.0.9" || len(m.Releases) != 2 {
		t.Fatalf("manifest %+v", m)
	}
	// A rerun of the publish job adds the same release to the manifest that
	// it already uploaded: the result is byte for byte the same.
	if err := f.run(t, "sign", "--manifest", next, "--out", next+".sig"); err != nil {
		t.Fatal(err)
	}
	rerun := filepath.Join(f.dir, "rerun.json")
	if err := f.addRelease(t, next, "0.2.0", art, rerun, "linux-amd64"); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(rerun)
	if !bytes.Equal(again, b) {
		t.Fatalf("rerun changed the manifest:\n%s\nwant\n%s", again, b)
	}
}

func TestAddReleaseSetsSequence(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	const platform = "linux-amd64"
	artifactDir := f.artifacts(t, "assets", "agent", PlatformLinuxAmd64)

	requireRelease := func(t *testing.T, current, version string, wantSequence uint64) (string, []byte) {
		t.Helper()
		out := filepath.Join(t.TempDir(), "manifest.json")
		if err := f.addRelease(t, current, version, artifactDir, out, platform); err != nil {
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
		if m.Sequence != wantSequence {
			t.Fatalf("sequence = %d, want %d", m.Sequence, wantSequence)
		}
		return out, raw
	}
	signedFirstRelease := func(t *testing.T) string {
		t.Helper()
		first, _ := requireRelease(t, "", "0.1.0", 1)
		if err := f.run(t, "sign", "--manifest", first, "--out", first+".sig"); err != nil {
			t.Fatal(err)
		}
		return first
	}

	t.Run("initial", func(t *testing.T) {
		requireRelease(t, "", "0.1.0", 1)
	})
	t.Run("next", func(t *testing.T) {
		requireRelease(t, signedFirstRelease(t), "0.2.0", 2)
	})
	t.Run("rerun", func(t *testing.T) {
		second, raw := requireRelease(t, signedFirstRelease(t), "0.2.0", 2)
		// Sign a manifest with extra whitespace to detect reformatting on rerun.
		previous := append(raw, ' ', '\n')
		f.writeSignedCurrent(t, second, previous)
		_, rerun := requireRelease(t, second, "0.2.0", 2)
		if !bytes.Equal(rerun, previous) {
			t.Fatal("the rerun rewrote the signed manifest bytes")
		}
	})
	for _, raw := range []string{
		`{"schema":1,"releases":[],"revoked_versions":[]}`,
		`{"schema":1,"sequence":0,"releases":[],"revoked_versions":[]}`,
	} {
		current := filepath.Join(t.TempDir(), "current.json")
		out := filepath.Join(t.TempDir(), "out.json")
		f.writeSignedCurrent(t, current, []byte(raw))
		if err := f.addRelease(t, current, "0.1.0", artifactDir, out, platform); !errors.Is(err, errManifestNoSequence) {
			t.Fatalf("add release to %s: %v", raw, err)
		}
		if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed add-release left an output: %v", err)
		}
	}
}

func TestAddReleaseSequenceExhaustion(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	current := filepath.Join(f.dir, "current.json")
	out := filepath.Join(f.dir, "out.json")
	art := f.artifacts(t, "assets", "agent", PlatformLinuxAmd64)
	m := emptyManifest()
	m.Sequence = math.MaxUint64
	raw, err := m.encode()
	if err != nil {
		t.Fatal(err)
	}
	f.writeSignedCurrent(t, current, raw)
	if err := f.addRelease(t, current, "0.1.0", art, out, "linux-amd64"); !errors.Is(err, errManifestSequenceExhausted) {
		t.Fatalf("add release at the maximum sequence: %v", err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed add-release left an output: %v", err)
	}
}

func TestSignAndVerifyRequireSequence(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	path := filepath.Join(f.dir, "manifest.json")
	f.writeSignedCurrent(t, path, []byte(`{"schema":1,"releases":[],"revoked_versions":[]}`))
	if err := f.run(t, "sign", "--manifest", path, "--out", path+".new.sig"); !errors.Is(err, errManifestNoSequence) {
		t.Fatalf("sign unsequenced manifest: %v", err)
	}
	if err := f.run(t, "verify", "--manifest", path, "--signature", path+".sig"); !errors.Is(err, errManifestNoSequence) {
		t.Fatalf("verify unsequenced manifest: %v", err)
	}
}

func TestVerifyEnforcesManifestSizeLimit(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	base := `{"schema":1,"sequence":1,"releases":[],"revoked_versions":[]}`
	for _, c := range []struct {
		name string
		size int
		want error
	}{
		{"at the limit", maxManifestBytes, nil},
		{"above the limit", maxManifestBytes + 1, errManifestTooLong},
	} {
		path := filepath.Join(f.dir, strings.ReplaceAll(c.name, " ", "-")+".json")
		// Trailing whitespace keeps the JSON valid and the signature correct.
		raw := []byte(base + strings.Repeat(" ", c.size-len(base)))
		f.writeSignedCurrent(t, path, raw)
		if err := f.run(t, "verify", "--manifest", path, "--signature", path+".sig"); !errors.Is(err, c.want) {
			t.Errorf("%s: verify error %v, want %v", c.name, err, c.want)
		}
	}
}

type countingReader struct {
	r    io.Reader
	read int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.read += n
	return n, err
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

func TestReadManifestInputBoundsReads(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		size     int
		wantRead int
		wantLen  int
	}{
		{"empty", 0, 0, 0},
		{"below the limit", 128, 128, 128},
		{"at the limit", maxManifestBytes, maxManifestBytes, maxManifestBytes},
		{"one byte above the limit", maxManifestBytes + 1, maxManifestBytes + 1, maxManifestBytes + 1},
		{"far above the limit", maxManifestBytes * 2, maxManifestBytes + 1, maxManifestBytes + 1},
	} {
		raw := bytes.Repeat([]byte("x"), c.size)
		cr := &countingReader{r: bytes.NewReader(raw)}
		got, err := readManifestInput(cr)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if cr.read != c.wantRead {
			t.Errorf("%s: read %d bytes, want %d", c.name, cr.read, c.wantRead)
		}
		if len(got) != c.wantLen || !bytes.Equal(got, raw[:c.wantLen]) {
			t.Errorf("%s: result of %d bytes, want the first %d input bytes unchanged", c.name, len(got), c.wantLen)
		}
	}

	cr := &countingReader{r: io.MultiReader(bytes.NewReader([]byte("data")), errorReader{err: errInjected})}
	if _, err := readManifestInput(cr); !errors.Is(err, errInjected) {
		t.Errorf("read error: got %v, want %v", err, errInjected)
	}
}

// Every command reads local manifests through the bounded reader: an input
// one byte above the limit takes errManifestTooLong, sign reports the size
// before decoding, and rejected commands keep an existing output.
func TestCommandsEnforceManifestSizeLimit(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	art := f.artifacts(t, "a", "x", PlatformLinuxAmd64)
	base := `{"schema":1,"sequence":1,"releases":[],"revoked_versions":[]}`
	const previous = "previous"
	for _, c := range []struct {
		name string
		raw  []byte
		want error
	}{
		{"at the limit", []byte(base + strings.Repeat(" ", maxManifestBytes-len(base))), nil},
		{"above the limit", []byte(base + strings.Repeat(" ", maxManifestBytes+1-len(base))), errManifestTooLong},
	} {
		manifest := filepath.Join(f.dir, strings.ReplaceAll(c.name, " ", "-")+".json")
		f.writeSignedCurrent(t, manifest, c.raw)
		out := filepath.Join(f.dir, "out-"+strings.ReplaceAll(c.name, " ", "-")+".json")
		sigOut := out + ".sig"
		if err := os.WriteFile(out, []byte(previous), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sigOut, []byte(previous), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := f.run(t, "verify", "--manifest", manifest, "--signature", manifest+".sig"); !errors.Is(err, c.want) {
			t.Errorf("%s: verify error %v, want %v", c.name, err, c.want)
		}
		if err := f.run(t, "sign", "--manifest", manifest, "--out", sigOut); !errors.Is(err, c.want) {
			t.Errorf("%s: sign error %v, want %v", c.name, err, c.want)
		}
		if err := f.addRelease(t, manifest, "1.0.0", art, out, "linux-amd64"); !errors.Is(err, c.want) {
			t.Errorf("%s: add-release error %v, want %v", c.name, err, c.want)
		}
		if c.want != nil {
			if got, err := os.ReadFile(out); err != nil || string(got) != previous {
				t.Errorf("%s: add-release output %q (%v), want %q", c.name, got, err, previous)
			}
			if got, err := os.ReadFile(sigOut); err != nil || string(got) != previous {
				t.Errorf("%s: sign output %q (%v), want %q", c.name, got, err, previous)
			}
		}
	}

	// An oversized malformed manifest takes the size error before decoding
	// and leaves an existing signature file unchanged.
	malformed := filepath.Join(f.dir, "malformed.json")
	if err := os.WriteFile(malformed, []byte("{"+strings.Repeat(" ", maxManifestBytes)), 0o644); err != nil {
		t.Fatal(err)
	}
	sigOut := filepath.Join(f.dir, "malformed.sig")
	if err := os.WriteFile(sigOut, []byte(previous), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.run(t, "sign", "--manifest", malformed, "--out", sigOut); !errors.Is(err, errManifestTooLong) {
		t.Errorf("sign oversized malformed: error %v, want %v", err, errManifestTooLong)
	}
	if got, err := os.ReadFile(sigOut); err != nil || string(got) != previous {
		t.Errorf("sign oversized malformed output %q (%v), want %q", got, err, previous)
	}

	// Missing inputs still propagate the file error in every command.
	missing := filepath.Join(f.dir, "missing.json")
	if err := f.run(t, "verify", "--manifest", missing, "--signature", missing+".sig"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("verify missing manifest: error %v, want %v", err, os.ErrNotExist)
	}
	if err := f.run(t, "sign", "--manifest", missing, "--out", filepath.Join(f.dir, "missing.sig")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("sign missing manifest: error %v, want %v", err, os.ErrNotExist)
	}
	if err := f.addRelease(t, missing, "1.0.0", art, filepath.Join(f.dir, "missing-out.json"), "linux-amd64"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("add-release missing manifest: error %v, want %v", err, os.ErrNotExist)
	}

	// add-release checks the signature file before it reports the manifest
	// size, so a missing or oversized signature keeps its existing error.
	oversized := filepath.Join(f.dir, "precedence.json")
	if err := os.WriteFile(oversized, []byte(base+strings.Repeat(" ", maxManifestBytes+1-len(base))), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(f.dir, "precedence-out.json")
	if err := f.addRelease(t, oversized, "1.0.0", art, out, "linux-amd64"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("add-release with missing signature: error %v, want %v", err, os.ErrNotExist)
	}
	if err := os.WriteFile(oversized+".sig", bytes.Repeat([]byte(" "), maxSignatureBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.addRelease(t, oversized, "1.0.0", art, out, "linux-amd64"); !errors.Is(err, errSignatureTooLong) {
		t.Errorf("add-release with oversized signature: error %v, want %v", err, errSignatureTooLong)
	}
}

// A signature file is base64 plus surrounding whitespace, which the agent
// ignores, so padding it to the limit must still verify and one more byte must
// not, in verify and in the current-signature check of add-release.
func TestSignatureFileSizeLimit(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	raw := []byte(`{"schema":1,"sequence":1,"releases":[],"revoked_versions":[]}`)
	art := f.artifacts(t, "a", "x", PlatformLinuxAmd64)
	for _, c := range []struct {
		name string
		size int // 0 keeps the normal signature file
		want error
	}{
		{"normal", 0, nil},
		{"at the limit", maxSignatureBytes, nil},
		{"above the limit", maxSignatureBytes + 1, errSignatureTooLong},
	} {
		current := filepath.Join(f.dir, strings.ReplaceAll(c.name, " ", "-")+".json")
		f.writeSignedCurrent(t, current, raw)
		if c.size > 0 {
			sig, err := os.ReadFile(current + ".sig")
			if err != nil {
				t.Fatal(err)
			}
			sig = bytes.TrimSpace(sig)
			padded := append(sig, bytes.Repeat([]byte(" "), c.size-len(sig))...)
			if err := os.WriteFile(current+".sig", padded, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out := filepath.Join(f.dir, "out-"+strings.ReplaceAll(c.name, " ", "-")+".json")
		for command, err := range map[string]error{
			"verify":      f.run(t, "verify", "--manifest", current, "--signature", current+".sig"),
			"add-release": f.addRelease(t, current, "1.0.0", art, out, "linux-amd64"),
		} {
			if !errors.Is(err, c.want) {
				t.Errorf("%s, %s: error %v, want %v", c.name, command, err, c.want)
			}
			// The error quotes the path with %q, which doubles the backslashes of a
			// Windows path, so look for the quoted form of the path.
			if c.want != nil && err != nil && (!strings.Contains(err.Error(), strconv.Quote(current+".sig")) || !strings.Contains(err.Error(), "4096")) {
				t.Errorf("%s, %s: error %q does not name the file and the limit", c.name, command, err)
			}
		}
	}
}

func TestAddReleaseRejections(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	current := filepath.Join(f.dir, "current.json")
	seed := []byte(`{"schema":1,"sequence":1,"releases":[{"version":"0.3.0","default":true,"artifacts":[{"platform":"linux-amd64","url":"https://example.test/a","sha256":"` + strings.Repeat("a", 64) + `"}]}],"revoked_versions":["0.4.0"]}`)
	os.WriteFile(current, seed, 0o644)
	if err := f.run(t, "sign", "--manifest", current, "--out", current+".sig"); err != nil {
		t.Fatal(err)
	}
	art := f.artifacts(t, "a", "x", PlatformLinuxAmd64)
	out := filepath.Join(f.dir, "out.json")
	cases := []struct {
		version string
		want    error
	}{
		{"0.2.0", errNewerRelease},
		{"0.3.0", errChangedRelease},
		{"0.4.0", errRevokedRelease},
	}
	for _, c := range cases {
		err := f.addRelease(t, current, c.version, art, out, "linux-amd64")
		if !errors.Is(err, c.want) {
			t.Errorf("version %s: error %v, want %v", c.version, err, c.want)
		}
		// The release workflow tolerates only a superseded release.
		want := exitError
		if c.want == errNewerRelease {
			want = exitNewerRelease
		}
		if got := exitCode(err); got != want {
			t.Errorf("version %s: exit code %d, want %d", c.version, got, want)
		}
	}
	for _, version := range []string{"v1.0.0", "1.0.0-rc.1", "1.0", "01.0.0"} {
		if err := f.addRelease(t, current, version, art, out, "linux-amd64"); err == nil {
			t.Errorf("version %q accepted", version)
		}
	}
	// A missing executable fails.
	if err := f.addRelease(t, current, "1.0.0", art, out, "linux-amd64,linux-arm64"); err == nil {
		t.Error("missing artifact accepted")
	}
	// A tampered manifest is never extended.
	os.WriteFile(current, append(seed, ' '), 0o644)
	if err := f.addRelease(t, current, "1.0.0", art, out, "linux-amd64"); !errors.Is(err, errUnverified) {
		t.Errorf("tampered manifest: error %v, want %v", err, errUnverified)
	}
	// An unverified manifest never reports a release as superseded.
	if err := f.addRelease(t, current, "0.2.0", art, out, "linux-amd64"); exitCode(err) != exitError {
		t.Errorf("tampered manifest with a newer release: exit code %d, want %d", exitCode(err), exitError)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("a rejected release wrote %s", out)
	}
}

func TestAddReleaseRejectsOversizedArtifact(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	dir := f.artifacts(t, "artifacts", "executable", PlatformLinuxAmd64, PlatformDarwinArm64)
	path := filepath.Join(dir, assetName("ownsand-agent", PlatformDarwinArm64))
	if err := os.Truncate(path, maxArtifactBytes+1); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(f.dir, "out.json")
	want := fmt.Sprintf("artifact of darwin-arm64 (%q) is 536870913 bytes, exceeds the 536870912-byte update limit", path)
	for _, existing := range []bool{false, true} {
		previous := []byte("previous manifest\n")
		if existing {
			if err := os.WriteFile(out, previous, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		err := f.addRelease(t, "", "1.0.0", dir, out, "linux-amd64,darwin-arm64")
		if err == nil || err.Error() != want {
			t.Fatalf("add-release error = %v, want %q", err, want)
		}
		got, err := os.ReadFile(out)
		if !existing && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("reading output after a rejected release: got error %v, want os.ErrNotExist", err)
		}
		if existing && (err != nil || !bytes.Equal(got, previous)) {
			t.Fatalf("output after a rejected release = %q, %v, want %q", got, err, previous)
		}
	}
}

func TestReleaseVersionRejectsOversizedComponents(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	const oversized = "9223372036854775808"
	for _, v := range []string{oversized + ".0.0", "1." + oversized + ".0", "1.0." + oversized} {
		if err := checkReleaseVersion(v); err == nil {
			t.Errorf("checkReleaseVersion(%q) accepted an oversized component", v)
		}
		manifestJSON := `{"schema":1,"sequence":1,"releases":[{"version":"` + v + `","default":true,"artifacts":[{"platform":"linux-amd64","url":"https://example.test/a","sha256":"` + strings.Repeat("a", 64) + `"}]}],"revoked_versions":[]}`
		if _, err := decodeManifest([]byte(manifestJSON)); err == nil {
			t.Errorf("decodeManifest accepted release version %q", v)
		}

		// The first release has no current manifest to compare with, so
		// only the version check can refuse it, and it must refuse before
		// the tool writes any output.
		f := newFixture(t)
		art := f.artifacts(t, "a", "x", PlatformLinuxAmd64)
		out := filepath.Join(f.dir, "out.json")
		if err := f.addRelease(t, "", v, art, out, "linux-amd64"); err == nil {
			t.Errorf("first release %q accepted", v)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Errorf("a rejected first release %q wrote %s", v, out)
		}
	}
	for _, v := range []string{"0.0.0", "1.2.3", "10.20.30", "9223372036854775807.0.0"} {
		if err := checkReleaseVersion(v); err != nil {
			t.Errorf("checkReleaseVersion(%q) = %v, want nil", v, err)
		}
	}
	for _, v := range []string{"v1.2.3", "1.2.3-rc.1", "01.2.3", "1.2", "1.2.3.4", ""} {
		if err := checkReleaseVersion(v); err == nil {
			t.Errorf("checkReleaseVersion(%q) accepted an invalid spelling", v)
		}
	}
}

func TestDecodeManifestRejectsUnknownFields(t *testing.T) {
	t.Parallel()
	if _, err := decodeManifest([]byte(`{"schema":1,"releases":[],"revoked_versions":[],"channels":[]}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := decodeManifest([]byte(`{"schema":2,"releases":[],"revoked_versions":[]}`)); err == nil {
		t.Fatal("schema 2 accepted")
	}
}

func TestSignRequiresABuiltinKey(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	manifestPath := filepath.Join(f.dir, "m.json")
	m := emptyManifest()
	m.Sequence = 1
	b, _ := m.encode()
	os.WriteFile(manifestPath, b, 0o644)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	setBuiltinKeys(t, other)
	if err := f.run(t, "sign", "--manifest", manifestPath, "--out", manifestPath+".sig"); !errors.Is(err, errKeyNotBuiltin) {
		t.Fatalf("error %v, want %v", err, errKeyNotBuiltin)
	}
	setBuiltinKeys(t)
	if err := f.run(t, "sign", "--manifest", manifestPath, "--out", manifestPath+".sig"); !errors.Is(err, errNoBuiltinKeys) {
		t.Fatalf("error %v, want %v", err, errNoBuiltinKeys)
	}
	if err := f.run(t, "check-keys"); !errors.Is(err, errNoBuiltinKeys) {
		t.Fatalf("check-keys error %v, want %v", err, errNoBuiltinKeys)
	}
	f.pemText = ""
	setBuiltinKeys(t, f.pub)
	if err := f.run(t, "sign", "--manifest", manifestPath, "--out", manifestPath+".sig"); err == nil || !strings.Contains(err.Error(), EnvSigningKey) {
		t.Fatalf("missing key error %v", err)
	}
}

func TestPublicKeyMatchesKeygen(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	var out bytes.Buffer
	if err := run([]string{"public-key"}, strings.NewReader(f.pemText), &out, os.Getenv, quietLogger()); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != releasekeys.Encode(f.pub) {
		t.Fatalf("public-key printed %q", out.String())
	}
	// keygen never overwrites a key.
	if err := run([]string{"keygen", f.keyFile}, nil, io.Discard, os.Getenv, quietLogger()); err == nil {
		t.Fatal("keygen overwrote an existing file")
	}
}

var errInjected = errors.New("injected failure")

// failingKeyFile writes through to a real file and then fails Write or Close
// as a full disk does.
type failingKeyFile struct {
	*os.File
	writeErr error
	closeErr error
}

func (f failingKeyFile) Write(b []byte) (int, error) {
	if f.writeErr != nil {
		f.File.Write(b[:len(b)/2])
		return len(b) / 2, f.writeErr
	}
	return f.File.Write(b)
}

func (f failingKeyFile) Close() error {
	err := f.File.Close()
	if f.closeErr != nil {
		return f.closeErr
	}
	return err
}

func failingKeygenOps(writeErr, closeErr error) keygenOps {
	ops := osKeygenOps
	ops.create = func(name string) (keyFile, error) {
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		return failingKeyFile{File: f, writeErr: writeErr, closeErr: closeErr}, nil
	}
	return ops
}

func TestKeygenRemovesKeyFileOnWriteOrCloseFailure(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ writeErr, closeErr error }{
		"write": {writeErr: errInjected},
		"close": {closeErr: errInjected},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "release.pem")
			var out bytes.Buffer
			err := runKeygenWith([]string{path}, &out, quietLogger(), failingKeygenOps(tc.writeErr, tc.closeErr))
			if !errors.Is(err, errInjected) {
				t.Fatalf("error %v, want the injected failure", err)
			}
			if out.Len() != 0 {
				t.Fatalf("keygen printed %q after a failure", out.String())
			}
			if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("key file after failure: %v, want it removed", statErr)
			}
			// A retry at the same path succeeds.
			if err := runKeygen([]string{path}, &out, quietLogger()); err != nil {
				t.Fatalf("retry: %v", err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
				t.Fatalf("mode %v, want 0600", info.Mode().Perm())
			}
			if strings.TrimSpace(out.String()) == "" {
				t.Fatal("retry printed no public key")
			}
		})
	}
}

func TestKeygenReportsCleanupFailure(t *testing.T) {
	t.Parallel()
	errRemove := errors.New("remove failed")
	path := filepath.Join(t.TempDir(), "release.pem")
	ops := failingKeygenOps(errInjected, nil)
	ops.remove = func(string) error { return errRemove }
	err := runKeygenWith([]string{path}, io.Discard, quietLogger(), ops)
	if !errors.Is(err, errInjected) || !errors.Is(err, errRemove) {
		t.Fatalf("error %v, want both the write and the cleanup failure", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error %q does not name %s", err, path)
	}
}

func TestKeygenKeepsExistingFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "release.pem")
	if err := os.WriteFile(path, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runKeygenWith([]string{path}, io.Discard, quietLogger(), failingKeygenOps(errInjected, nil)); err == nil {
		t.Fatal("keygen overwrote an existing file")
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "existing" {
		t.Fatalf("existing key file is %q, %v; want it untouched", got, err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errInjected }

func TestKeygenKeepsKeyFileOnStdoutFailure(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "release.pem")
	err := runKeygen([]string{path}, failingWriter{}, quietLogger())
	if !errors.Is(err, errInjected) {
		t.Fatalf("error %v, want the stdout failure", err)
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Fatalf("key file after a stdout failure: %v, want it kept", statErr)
	}
}

func TestUsageErrors(t *testing.T) {
	t.Parallel()
	var usage usageError
	for _, args := range [][]string{
		nil,
		{"unknown"},
		{"keygen"},
		{"sign", "--manifest", "m.json"},
		{"add-release", "--version", "1.0.0"},
		{"verify", "--manifest", "m", "--signature", "s", "extra"},
	} {
		if err := run(args, nil, io.Discard, os.Getenv, quietLogger()); !errors.As(err, &usage) {
			t.Errorf("args %q: error %v, want a usage error", args, err)
		}
	}
}

type failingTempFile struct {
	tempFile
	writeErr error
}

func (f failingTempFile) Write(b []byte) (int, error) {
	if f.writeErr != nil {
		// Write part of the data first, as a full disk does.
		f.tempFile.Write(b[:len(b)/2])
		return len(b) / 2, f.writeErr
	}
	return f.tempFile.Write(b)
}

func TestWriteFileAtomicKeepsExistingBytesOnFailure(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*fileOps){
		"write": func(o *fileOps) {
			o.createTemp = func(dir, pattern string) (tempFile, error) {
				f, err := os.CreateTemp(dir, pattern)
				return failingTempFile{tempFile: f, writeErr: errInjected}, err
			}
		},
		"create": func(o *fileOps) {
			o.createTemp = func(string, string) (tempFile, error) { return nil, errInjected }
		},
		"chmod":  func(o *fileOps) { o.chmod = func(string, os.FileMode) error { return errInjected } },
		"rename": func(o *fileOps) { o.rename = func(string, string) error { return errInjected } },
	}
	for name, inject := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "out.json")
			if err := os.WriteFile(path, []byte("old bytes"), 0o644); err != nil {
				t.Fatal(err)
			}
			ops := osFileOps
			inject(&ops)
			if err := writeFileAtomic(path, []byte("new bytes that are longer"), 0o644, ops); !errors.Is(err, errInjected) {
				t.Fatalf("error %v, want the injected failure", err)
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != "old bytes" {
				t.Fatalf("output %q (%v), want the old bytes", got, err)
			}
			entries, _ := os.ReadDir(dir)
			if len(entries) != 1 {
				t.Fatalf("directory holds %d entries, want only the output (temporary file left behind)", len(entries))
			}
		})
	}
}

func TestWriteFileAtomicCreatesAndReplaces(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "out")
	for _, content := range []string{"first", "second, replaced"} {
		if err := writeFileAtomic(path, []byte(content), 0o644, osFileOps); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != content {
			t.Fatalf("output %q (%v), want %q", got, err, content)
		}
		if runtime.GOOS != "windows" {
			if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
				t.Fatalf("mode %v, want 0644", info.Mode().Perm())
			}
		}
	}
}

// A destination whose basename is at the 255-byte file name limit can be
// written and replaced: the temporary name does not derive from the basename.
func TestWriteFileAtomicLongBasename(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, strings.Repeat("a", 255))
	if err := os.WriteFile(path, []byte("old bytes"), 0o644); err != nil {
		t.Skipf("the filesystem rejects a 255-byte file name: %v", err)
	}
	for _, content := range []string{"first replacement", "second, replaced"} {
		if err := writeFileAtomic(path, []byte(content), 0o600, osFileOps); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != content {
			t.Fatalf("output %q (%v), want %q", got, err, content)
		}
		if runtime.GOOS != "windows" {
			if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
				t.Fatalf("mode %v, want 0600", info.Mode().Perm())
			}
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 1 {
			t.Fatalf("directory holds %d entries, want only the output", len(entries))
		}
	}

	ops := osFileOps
	ops.rename = func(string, string) error { return errInjected }
	if err := writeFileAtomic(path, []byte("failed write"), 0o600, ops); !errors.Is(err, errInjected) {
		t.Fatalf("error %v, want the injected failure", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "second, replaced" {
		t.Fatalf("output %q (%v), want the earlier bytes", got, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("directory holds %d entries, want only the output (temporary file left behind)", len(entries))
	}
}

// The commands keep an existing manifest and signature when the replacement
// fails: the output directory is read-only, so no temporary file can be made.
func TestCommandsKeepExistingOutputsOnWriteFailure(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a read-only directory that the user cannot write")
	}
	f := newFixture(t)
	art := f.artifacts(t, "a", "one", PlatformLinuxAmd64)
	manifest := filepath.Join(f.dir, "m.json")
	if err := f.addRelease(t, "", "0.1.0", art, manifest, "linux-amd64"); err != nil {
		t.Fatal(err)
	}
	if err := f.run(t, "sign", "--manifest", manifest, "--out", manifest+".sig"); err != nil {
		t.Fatal(err)
	}
	art2 := f.artifacts(t, "b", "two", PlatformLinuxAmd64)
	outDir := filepath.Join(f.dir, "locked")
	if err := os.Mkdir(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(outDir, "m.json")
	f.writeSignedCurrent(t, out, []byte("old manifest"))
	oldSig, _ := os.ReadFile(out + ".sig")
	if err := os.Chmod(outDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(outDir, 0o755) })
	if err := f.addRelease(t, manifest, "0.2.0", art2, out, "linux-amd64"); err == nil {
		t.Fatal("add-release succeeded in a read-only directory")
	}
	if err := f.run(t, "sign", "--manifest", manifest, "--out", out+".sig"); err == nil {
		t.Fatal("sign succeeded in a read-only directory")
	}
	if got, _ := os.ReadFile(out); string(got) != "old manifest" {
		t.Fatalf("manifest %q, want the old bytes", got)
	}
	if got, _ := os.ReadFile(out + ".sig"); string(got) != string(oldSig) {
		t.Fatalf("signature changed to %q", got)
	}
}

// TestVerifySignatureAcceptsBothBase64Paddings checks that the verifier
// accepts what update.DecodeSignature accepts: the padded and the unpadded
// standard alphabet, surrounded by whitespace.
func TestVerifySignatureAcceptsBothBase64Paddings(t *testing.T) {
	t.Parallel()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`{"schema":1}`)
	raw := ed25519.Sign(priv, manifest)
	otherRaw := ed25519.Sign(otherPriv, manifest)
	keys := []ed25519.PublicKey{pub}
	// An Ed25519 signature has 64 bytes, so the padded form ends in "==".
	padded := base64.StdEncoding.EncodeToString(raw)
	unpadded := base64.RawStdEncoding.EncodeToString(raw)
	if !strings.HasSuffix(padded, "==") || strings.Contains(unpadded, "=") {
		t.Fatalf("unexpected encodings %q and %q", padded, unpadded)
	}

	tests := []struct {
		name string
		sig  string
		keys []ed25519.PublicKey
		want error
	}{
		{name: "padded", sig: padded, keys: keys},
		{name: "unpadded", sig: unpadded, keys: keys},
		{name: "padded with newline", sig: padded + "\n", keys: keys},
		{name: "unpadded with surrounding whitespace", sig: " \t" + unpadded + "\r\n", keys: keys},
		{name: "empty", sig: "", keys: keys, want: errUnverified},
		{name: "malformed base64", sig: "not base64!!", keys: keys, want: errUnverified},
		{name: "URL alphabet", sig: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0xfb}, ed25519.SignatureSize)), keys: keys, want: errUnverified},
		{name: "63 bytes padded", sig: base64.StdEncoding.EncodeToString(raw[:63]), keys: keys, want: errUnverified},
		{name: "63 bytes unpadded", sig: base64.RawStdEncoding.EncodeToString(raw[:63]), keys: keys, want: errUnverified},
		{name: "65 bytes unpadded", sig: base64.RawStdEncoding.EncodeToString(append(append([]byte{}, raw...), 0)), keys: keys, want: errUnverified},
		{name: "signature of a non-built-in key, padded", sig: base64.StdEncoding.EncodeToString(otherRaw), keys: keys, want: errUnverified},
		{name: "signature of a non-built-in key, unpadded", sig: base64.RawStdEncoding.EncodeToString(otherRaw), keys: keys, want: errUnverified},
		{name: "second built-in key, unpadded", sig: base64.RawStdEncoding.EncodeToString(otherRaw), keys: []ed25519.PublicKey{pub, otherPub}},
		{name: "no built-in keys", sig: padded, want: errNoBuiltinKeys},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := verifySignature(manifest, []byte(tc.sig), tc.keys)
			if !errors.Is(err, tc.want) {
				t.Fatalf("verifySignature error %v, want %v", err, tc.want)
			}
		})
	}
}
