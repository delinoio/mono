// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/delinoio/mono/internal/semver"
)

// manifestSchema is the manifest schema that this tool writes. It must equal
// update.ManifestSchema; the tests check it.
const manifestSchema = 1

// maxManifestBytes is the largest manifest that the agent downloads
// (update.maxManifestBytes). A larger manifest would stop every update.
const maxManifestBytes = 1 << 20

// maxSignatureBytes must equal update.MaxSignatureBytes, the largest signature
// file that the agent downloads. The tests check it.
const maxSignatureBytes = 4096

// maxArtifactBytes must equal update.MaxArtifactBytes. The tests check it.
const maxArtifactBytes = 512 << 20

// manifest mirrors update.Manifest. The tool does not import package update,
// because that package pulls in the generated protocol bindings and their
// third-party modules, and the tool runs next to the signing key. The tests
// check that every manifest the tool writes verifies and decodes with
// package update.
type manifest struct {
	Schema          int       `json:"schema"`
	Sequence        uint64    `json:"sequence"`
	Releases        []release `json:"releases"`
	RevokedVersions []string  `json:"revoked_versions"`
}

type release struct {
	Version    string     `json:"version"`
	Default    bool       `json:"default"`
	Artifacts  []artifact `json:"artifacts"`
	Installers []artifact `json:"installers,omitempty"`
}

type artifact struct {
	Platform string `json:"platform"`
	URL      string `json:"url"`
	SHA256   string `json:"sha256"`
}

// Platform is a release platform, `<GOOS>-<GOARCH>`.
type Platform string

// Supported release platforms. The planner (scripts/ci/deploy-plan.mjs)
// accepts the same set.
const (
	PlatformLinuxAmd64   Platform = "linux-amd64"
	PlatformLinuxArm64   Platform = "linux-arm64"
	PlatformDarwinAmd64  Platform = "darwin-amd64"
	PlatformDarwinArm64  Platform = "darwin-arm64"
	PlatformWindowsAmd64 Platform = "windows-amd64"
	PlatformWindowsArm64 Platform = "windows-arm64"
)

var platforms = []Platform{
	PlatformLinuxAmd64,
	PlatformLinuxArm64,
	PlatformDarwinAmd64,
	PlatformDarwinArm64,
	PlatformWindowsAmd64,
	PlatformWindowsArm64,
}

func parsePlatform(s string) (Platform, error) {
	for _, p := range platforms {
		if string(p) == s {
			return p, nil
		}
	}
	return "", fmt.Errorf("unsupported platform %q", s)
}

// assetName is the release asset name of the executable of a platform. The
// release workflow (scripts/ci/release-binaries.sh) uses the same names.
func assetName(binary string, p Platform) string {
	if strings.HasPrefix(string(p), "windows-") {
		return binary + "-" + string(p) + ".exe"
	}
	return binary + "-" + string(p)
}

// releaseVersion is the version form that the agent accepts as an update
// target: MAJOR.MINOR.PATCH without a prefix or a pre-release suffix.
var releaseVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// checkReleaseVersion reports whether v is a release version the agent can
// use as an update target. The spelling check alone accepts a component such
// as 9223372036854775808 that the agent's semver parser rejects as too large,
// so a manifest with such a version would pass the tool and then fail every
// comparison. The regular expression is stricter than semver.Parse (which also
// accepts a "v" prefix and a pre-release suffix), so both checks are needed.
func checkReleaseVersion(v string) error {
	if !releaseVersion.MatchString(v) {
		return fmt.Errorf("release version %q is not MAJOR.MINOR.PATCH", v)
	}
	if _, err := semver.Parse(v); err != nil {
		return fmt.Errorf("release version %q: %w", v, err)
	}
	return nil
}

var binaryName = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Errors of the manifest update.
var (
	errNewerRelease              = errors.New("the manifest already lists a newer release")
	errChangedRelease            = errors.New("the manifest already lists this version with other artifacts")
	errRevokedRelease            = errors.New("the manifest revokes this version")
	errUnverified                = errors.New("the current manifest signature does not verify with a built-in release key")
	errNoBuiltinKeys             = errors.New("the agent has no built-in release public key; add one to cmds/ownsand-agent/internal/releasekeys")
	errKeyNotBuiltin             = errors.New("the signing key is not a built-in release key of the agent")
	errManifestNoSequence        = errors.New("the manifest has no positive sequence")
	errManifestSequenceExhausted = errors.New("the manifest sequence has reached its maximum")
	errSignatureTooLong          = fmt.Errorf("the signature file is larger than %d bytes, the most that the agent downloads", maxSignatureBytes)
	errManifestTooLong           = fmt.Errorf("the manifest is larger than %d bytes, the most that the agent downloads", maxManifestBytes)
)

// decodeManifest decodes and validates manifest bytes. Unknown fields fail,
// so that the tool never drops a field that a newer schema added.
func decodeManifest(b []byte) (*manifest, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var m manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("decode manifest: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("decode manifest: data after the manifest object")
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func (m *manifest) requireSequence() error {
	if m.Sequence == 0 {
		return errManifestNoSequence
	}
	return nil
}

func (m *manifest) validate() error {
	if m.Schema != manifestSchema {
		return fmt.Errorf("unsupported manifest schema %d", m.Schema)
	}
	seen := map[string]bool{}
	for _, r := range m.Releases {
		if err := checkReleaseVersion(r.Version); err != nil {
			return err
		}
		if seen[r.Version] {
			return fmt.Errorf("release %s is listed twice", r.Version)
		}
		seen[r.Version] = true
		if len(r.Artifacts) == 0 {
			return fmt.Errorf("release %s has no artifacts", r.Version)
		}
		platformsSeen := map[string]bool{}
		for _, group := range [][]artifact{r.Artifacts, r.Installers} {
			clear(platformsSeen)
			for _, a := range group {
				if _, err := parsePlatform(a.Platform); err != nil {
					return fmt.Errorf("release %s: %w", r.Version, err)
				}
				if platformsSeen[a.Platform] {
					return fmt.Errorf("release %s lists platform %s twice", r.Version, a.Platform)
				}
				platformsSeen[a.Platform] = true
				if err := checkHTTPSURL(a.URL); err != nil {
					return fmt.Errorf("release %s: artifact URL %s: %w", r.Version, quoteURL(a.URL), err)
				}
				if !sha256Hex.MatchString(a.SHA256) {
					return fmt.Errorf("release %s: artifact SHA-256 %q is not lowercase hex", r.Version, a.SHA256)
				}
			}
		}
	}
	for _, v := range m.RevokedVersions {
		if _, err := semver.Parse(v); err != nil {
			return fmt.Errorf("revoked version %q: %w", v, err)
		}
	}
	return nil
}

// quoteURL returns raw as a quoted string for a diagnostic. A URL with "@" can
// carry user information, which is a credential, so the diagnostic omits it.
// The test is on the raw text because a URL that does not parse has no parsed
// user information to remove.
func quoteURL(raw string) string {
	if strings.Contains(raw, "@") {
		return `(not shown because it contains "@")`
	}
	return strconv.Quote(raw)
}

// checkHTTPSURL requires an absolute HTTPS URL with a host and without user
// information, because the manifest is published, and checks the numeric range
// of a nonempty port. A complete artifact URL may carry a query. newRelease
// rejects queries and fragments in prefixes.
func checkHTTPSURL(raw string) error {
	if !strings.HasPrefix(raw, "https://") || strings.ContainsAny(raw, " \t\r\n") {
		return errors.New("is not an https URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("is not a valid URL")
	}
	if u.User != nil {
		return errors.New("must not contain user information")
	}
	if u.Scheme != "https" || u.Opaque != "" || u.Hostname() == "" {
		return errors.New("has no host")
	}
	if port := u.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return errors.New("has a port outside the range 0 to 65535")
		}
	}
	return nil
}

// encode returns the manifest bytes that the release workflow signs and
// uploads: indented JSON with a final newline.
func (m *manifest) encode() ([]byte, error) {
	if m.Releases == nil {
		m.Releases = []release{}
	}
	if m.RevokedVersions == nil {
		m.RevokedVersions = []string{}
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	if len(b) > maxManifestBytes {
		return nil, errManifestTooLong
	}
	return b, nil
}

func emptyManifest() *manifest {
	return &manifest{Schema: manifestSchema, Releases: []release{}, RevokedVersions: []string{}}
}

type installerSelection uint8

const (
	noInstallers installerSelection = iota
	macOSInstaller
	allInstallers
)

// releaseInput is one new release.
type releaseInput struct {
	Version   string
	Binary    string
	Platforms []Platform
	// ArtifactDir holds the executables, named by assetName.
	ArtifactDir string
	Installers  installerSelection
	// URLPrefix is the download URL of the release assets, without a
	// trailing slash.
	URLPrefix string
}

// newRelease builds the release entry: the SHA-256 and download URL of the
// executable of every platform.
func newRelease(in releaseInput) (release, error) {
	if err := checkReleaseVersion(in.Version); err != nil {
		return release{}, err
	}
	if !binaryName.MatchString(in.Binary) {
		return release{}, fmt.Errorf("binary name %q is not a lowercase kebab-case name", in.Binary)
	}
	if len(in.Platforms) == 0 {
		return release{}, errors.New("no platforms")
	}
	// A prefix cannot carry a query or fragment: the asset name is appended
	// to it, so the name would land inside the query or fragment. Checking
	// the raw text also refuses an empty "?" or "#", which url.Parse drops.
	prefix := strings.TrimSuffix(in.URLPrefix, "/")
	if strings.ContainsAny(prefix, "?#") {
		return release{}, fmt.Errorf("URL prefix %s must not contain a query or fragment", quoteURL(in.URLPrefix))
	}
	if err := checkHTTPSURL(prefix); err != nil {
		return release{}, fmt.Errorf("URL prefix %s: %w", quoteURL(in.URLPrefix), err)
	}
	r := release{Version: in.Version, Default: true}
	seen := map[Platform]bool{}
	for _, p := range in.Platforms {
		if seen[p] {
			return release{}, fmt.Errorf("platform %s is listed twice", p)
		}
		seen[p] = true
		executable, err := hashArtifact(in, p, prefix, assetName(in.Binary, p))
		if err != nil {
			return release{}, err
		}
		r.Artifacts = append(r.Artifacts, executable)
		if in.Installers != noInstallers {
			var suffix string
			switch p {
			case PlatformDarwinArm64:
				suffix = ".pkg"
			case PlatformWindowsAmd64, PlatformWindowsArm64:
				if in.Installers != allInstallers {
					continue
				}
				suffix = "-setup.exe"
			default:
				continue
			}
			installer, err := hashArtifact(in, p, prefix, in.Binary+"-"+string(p)+suffix)
			if err != nil {
				return release{}, err
			}
			r.Installers = append(r.Installers, installer)
		}
	}
	if in.Installers == macOSInstaller && !seen[PlatformDarwinArm64] {
		return release{}, errors.New("the macOS installer requires the darwin-arm64 executable")
	}
	return r, nil
}

func hashArtifact(in releaseInput, p Platform, prefix, name string) (artifact, error) {
	path := filepath.Join(in.ArtifactDir, name)
	info, err := os.Lstat(path)
	if err != nil {
		return artifact{}, fmt.Errorf("artifact of %s: %w", p, err)
	}
	size := info.Size()
	if !info.Mode().IsRegular() || size == 0 {
		return artifact{}, fmt.Errorf("artifact of %s (%s) is not a nonempty regular file", p, path)
	}
	if size > maxArtifactBytes {
		return artifact{}, fmt.Errorf("artifact of %s (%q) is %d bytes, exceeds the %d-byte update limit", p, path, size, maxArtifactBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return artifact{}, err
	}
	sum := sha256.Sum256(data)
	return artifact{
		Platform: string(p),
		URL:      prefix + "/" + name,
		SHA256:   hex.EncodeToString(sum[:]),
	}, nil
}

// addRelease adds r to m and makes it the only default release. It is
// idempotent: when m already lists r with the same artifacts (a rerun of the
// publish job), it only restores the default flags. It advances the sequence
// when the manifest changes or has no sequence yet. It fails when m lists the
// version with other artifacts, lists a newer version or revokes the
// version, so a rerun of an old run never replaces a newer default.
func addRelease(m *manifest, r release) error {
	for _, v := range m.RevokedVersions {
		if c, err := semver.CompareStrings(v, r.Version); err == nil && c == 0 {
			return fmt.Errorf("%s: %w", r.Version, errRevokedRelease)
		}
	}
	index := -1
	for i, existing := range m.Releases {
		c, err := semver.CompareStrings(existing.Version, r.Version)
		if err != nil {
			return err
		}
		switch {
		case c > 0:
			return fmt.Errorf("%s is newer than %s: %w", existing.Version, r.Version, errNewerRelease)
		case c == 0:
			if !sameArtifacts(existing.Artifacts, r.Artifacts) || !sameArtifacts(existing.Installers, r.Installers) {
				return fmt.Errorf("%s: %w", r.Version, errChangedRelease)
			}
			index = i
		}
	}
	changed := index < 0 || m.Sequence == 0
	if index < 0 {
		m.Releases = append(m.Releases, r)
		index = len(m.Releases) - 1
	}
	for i := range m.Releases {
		isDefault := i == index
		if m.Releases[i].Default != isDefault {
			changed = true
			m.Releases[i].Default = isDefault
		}
	}
	if err := m.validate(); err != nil {
		return err
	}
	if changed {
		if m.Sequence == math.MaxUint64 {
			return errManifestSequenceExhausted
		}
		m.Sequence++
	}
	return nil
}

func sameArtifacts(a, b []artifact) bool {
	if len(a) != len(b) {
		return false
	}
	byPlatform := map[string]artifact{}
	for _, x := range a {
		byPlatform[x.Platform] = x
	}
	for _, y := range b {
		if x, ok := byPlatform[y.Platform]; !ok || x != y {
			return false
		}
	}
	return true
}

// decodeSignature decodes the base64 content of a `.sig` file. Like
// update.DecodeSignature, it accepts the padded and the unpadded standard
// alphabet and requires exactly one Ed25519 signature. This package may not
// import internal/update (see imports_test.go), so it keeps this equivalent.
func decodeSignature(sigText []byte) ([]byte, error) {
	s := strings.TrimSpace(string(sigText))
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		if sig, err := enc.DecodeString(s); err == nil && len(sig) == ed25519.SignatureSize {
			return sig, nil
		}
	}
	return nil, errUnverified
}

// verifySignature checks a base64 detached Ed25519 signature over the exact
// manifest bytes with any of keys, as update.Verify does.
func verifySignature(manifestBytes, sigText []byte, keys []ed25519.PublicKey) error {
	if len(keys) == 0 {
		return errNoBuiltinKeys
	}
	sig, err := decodeSignature(sigText)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if ed25519.Verify(k, manifestBytes, sig) {
			return nil
		}
	}
	return errUnverified
}

// sign returns the content of the `.sig` file: the base64 detached Ed25519
// signature of the manifest bytes and a newline. The key must be one of the
// built-in keys.
func sign(manifestBytes []byte, key ed25519.PrivateKey, keys []ed25519.PublicKey) ([]byte, error) {
	if len(keys) == 0 {
		return nil, errNoBuiltinKeys
	}
	pub, ok := key.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("the signing key is not an Ed25519 key")
	}
	builtin := false
	for _, k := range keys {
		if k.Equal(pub) {
			builtin = true
			break
		}
	}
	if !builtin {
		return nil, errKeyNotBuiltin
	}
	sigText := []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, manifestBytes)) + "\n")
	if err := verifySignature(manifestBytes, sigText, keys); err != nil {
		return nil, err
	}
	return sigText, nil
}
