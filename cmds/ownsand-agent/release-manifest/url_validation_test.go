// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newRelease refuses a prefix that is not a well-formed https URL with a
// host, or that carries a query or fragment, before the tool writes a
// manifest: the asset name is appended to the prefix, so a query would hide
// the name and a hostless URL cannot be downloaded.
func TestNewReleaseRejectsMalformedURLPrefixes(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	bad := []string{
		"",
		"https://",
		"https:///releases",
		"https:///",
		"https://:443/releases",
		"https://user@/releases",
		"http://example.test/releases",
		"example.test/releases",
		"https:example.test/releases",
		"https://example .test/releases",
		"https://example.test/re leases",
		"https://example.test/%zz",
		"https://example.test:port/releases",
		"https://example.test:65536/releases",
		"https://example.test:18446744073709551616/releases",
		"https://example.test/releases?channel=stable",
		"https://example.test/releases/?channel=stable",
		"https://example.test/releases?",
		"https://example.test/releases/?",
		"https://example.test/releases#frag",
		"https://example.test/releases#",
		"https://example.test/releases/#",
		"https://example.test?",
		"https://example.test#",
	}
	for _, prefix := range bad {
		f := newFixture(t)
		art := f.artifacts(t, "a", "x", PlatformLinuxAmd64)
		out := filepath.Join(f.dir, "out.json")
		err := f.run(t, "add-release", "--version", "1.2.3", "--binary", "ownsand-agent", "--platforms", "linux-amd64",
			"--artifacts", art, "--url-prefix", prefix, "--out", out)
		if err == nil {
			t.Errorf("url prefix %q accepted", prefix)
		}
		if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
			t.Errorf("a rejected url prefix %q wrote %s", prefix, out)
		}
	}
}

func TestNewReleaseKeepsValidURLPrefixes(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	cases := map[string]string{
		"https://example.test/releases":                                             "https://example.test/releases/",
		"https://example.test/releases/":                                            "https://example.test/releases/",
		"https://example.test":                                                      "https://example.test/",
		"https://example.test:/releases":                                            "https://example.test:/releases/",
		"https://example.test:0/releases":                                           "https://example.test:0/releases/",
		"https://example.test:8443/releases":                                        "https://example.test:8443/releases/",
		"https://example.test:65535/releases":                                       "https://example.test:65535/releases/",
		"https://github.com/delinoio/mono/releases/download/ownsand-agent%401.2.3":  "https://github.com/delinoio/mono/releases/download/ownsand-agent%401.2.3/",
		"https://github.com/delinoio/mono/releases/download/ownsand-agent%401.2.3/": "https://github.com/delinoio/mono/releases/download/ownsand-agent%401.2.3/",
	}
	for prefix, wantBase := range cases {
		f := newFixture(t)
		art := f.artifacts(t, "a", "x", PlatformLinuxAmd64)
		r, err := newRelease(releaseInput{
			Version:     "1.2.3",
			Binary:      "ownsand-agent",
			Platforms:   []Platform{PlatformLinuxAmd64},
			ArtifactDir: art,
			URLPrefix:   prefix,
		})
		if err != nil {
			t.Errorf("url prefix %q rejected: %v", prefix, err)
			continue
		}
		want := wantBase + assetName("ownsand-agent", PlatformLinuxAmd64)
		if len(r.Artifacts) != 1 || r.Artifacts[0].URL != want {
			t.Errorf("url prefix %q gave %+v, want URL %q", prefix, r.Artifacts, want)
		}
	}
}

// decodeManifest, which `sign` runs before it signs, refuses an artifact URL
// that is hostless or malformed, and still accepts a complete URL with a
// query.
func TestDecodeManifestChecksArtifactURLs(t *testing.T) {
	t.Parallel()
	manifestWith := func(url string) []byte {
		return []byte(`{"schema":1,"sequence":1,"releases":[{"version":"1.2.3","default":true,"artifacts":[{"platform":"linux-amd64","url":"` + url + `","sha256":"` + strings.Repeat("a", 64) + `"}]}],"revoked_versions":[]}`)
	}
	bad := []string{
		"",
		"https://",
		"https:///a",
		"https://:443/a",
		"https://user@/a",
		"http://example.test/a",
		"https:example.test/a",
		"https://example .test/a",
		"https://example.test/%zz",
		"https://example.test:port/a",
		"https://example.test:65536/a?download=1",
		"https://example.test:18446744073709551616/a?download=1",
	}
	for _, u := range bad {
		if _, err := decodeManifest(manifestWith(u)); err == nil || !strings.Contains(err.Error(), "artifact URL") {
			t.Errorf("decodeManifest for %q = %v, want an artifact URL error", u, err)
		}
	}
	good := []string{
		"https://example.test/a",
		"https://example.test/ownsand-agent%401.2.3/ownsand-agent-linux-amd64",
		"https://example.test/a?token=1&x=y",
		"https://example.test:/a",
		"https://example.test:0/a",
		"https://example.test:8443/a?",
		"https://example.test:65535/a?download=1",
	}
	for _, u := range good {
		if _, err := decodeManifest(manifestWith(u)); err != nil {
			t.Errorf("decodeManifest rejected artifact URL %q: %v", u, err)
		}
	}
}

func TestSignRefusesHostlessArtifactURL(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	manifestPath := filepath.Join(f.dir, "m.json")
	body := `{"schema":1,"sequence":1,"releases":[{"version":"1.2.3","default":true,"artifacts":[{"platform":"linux-amd64","url":"https:///a","sha256":"` + strings.Repeat("a", 64) + `"}]}],"revoked_versions":[]}`
	if err := os.WriteFile(manifestPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sigPath := manifestPath + ".sig"
	if err := f.run(t, "sign", "--manifest", manifestPath, "--out", sigPath); err == nil ||
		!strings.Contains(err.Error(), `artifact URL "https:///a": has no host`) {
		t.Fatalf("sign with hostless artifact URL = %v, want an artifact URL error", err)
	}
	if _, err := os.Stat(sigPath); !os.IsNotExist(err) {
		t.Fatalf("stat signature after rejection = %v, want file to be absent", err)
	}

	validBody := strings.Replace(body, "https:///a", "https://example.test/a", 1)
	if err := os.WriteFile(manifestPath, []byte(validBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.run(t, "sign", "--manifest", manifestPath, "--out", sigPath); err != nil {
		t.Fatalf("sign with valid artifact URL: %v", err)
	}
	if err := f.run(t, "verify", "--manifest", manifestPath, "--signature", sigPath); err != nil {
		t.Fatalf("verify signature for manifest with valid artifact URL: %v", err)
	}
}

// The manifest is published, so add-release, sign and verify refuse an artifact
// URL with user information. No diagnostic repeats the URL, also when another
// check refuses it, and add-release leaves an existing output as it was.
func TestReleaseManifestRefusesUserInformation(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	const secret = "inert-placeholder"
	manifestWith := func(url string) []byte {
		return []byte(`{"schema":1,"sequence":1,"releases":[{"version":"1.2.2","default":true,"artifacts":[{"platform":"linux-amd64","url":"` + url + `","sha256":"` + strings.Repeat("a", 64) + `"}]}],"revoked_versions":[]}`)
	}
	urls := []string{
		"https://" + secret + "@example.test/a",
		"https://user:" + secret + "@example.test/a",
		"https://:" + secret + "@example.test/a?download=1",
		"https://@example.test/a",
		"https://user:" + secret + "@/a",
		"https://user:" + secret + " @example.test/a",
		"https://user:" + secret + "@example.test:65536/a",
		"http://user:" + secret + "@example.test/a",
	}
	for _, u := range urls {
		f := newFixture(t)
		art := f.artifacts(t, "a", "x", PlatformLinuxAmd64)
		out := filepath.Join(f.dir, "out.json")
		if err := os.WriteFile(out, []byte("previous"), 0o644); err != nil {
			t.Fatal(err)
		}
		requireRefused := func(command string, err error) {
			t.Helper()
			switch {
			case err == nil:
				t.Errorf("%s accepted %q", command, u)
			case strings.Contains(err.Error(), secret):
				t.Errorf("%s repeated the user information of %q: %v", command, u, err)
			}
		}
		requireRefused("add-release --url-prefix", f.run(t, "add-release", "--version", "1.2.3", "--binary", "ownsand-agent",
			"--platforms", "linux-amd64", "--artifacts", art, "--url-prefix", u, "--out", out))
		requireRefused("add-release --url-prefix with a query", f.run(t, "add-release", "--version", "1.2.3", "--binary", "ownsand-agent",
			"--platforms", "linux-amd64", "--artifacts", art, "--url-prefix", u+"#x", "--out", out))

		manifestPath := filepath.Join(f.dir, "m.json")
		if err := os.WriteFile(manifestPath, manifestWith(u), 0o644); err != nil {
			t.Fatal(err)
		}
		sigPath := manifestPath + ".sig"
		requireRefused("sign", f.run(t, "sign", "--manifest", manifestPath, "--out", sigPath))
		if _, err := os.Stat(sigPath); !os.IsNotExist(err) {
			t.Errorf("stat signature after refusing %q = %v, want file to be absent", u, err)
		}
		// A validly signed current manifest does not carry the entry forward.
		f.writeSignedCurrent(t, manifestPath, manifestWith(u))
		requireRefused("add-release --current", f.run(t, "add-release", "--current", manifestPath, "--current-signature", sigPath,
			"--version", "1.2.3", "--binary", "ownsand-agent", "--platforms", "linux-amd64", "--artifacts", art,
			"--url-prefix", "https://example.test/releases", "--out", out))
		requireRefused("verify", f.run(t, "verify", "--manifest", manifestPath, "--signature", sigPath))

		if b, err := os.ReadFile(out); err != nil || string(b) != "previous" {
			t.Errorf("output after refusing %q = %q, %v; want the previous content", u, b, err)
		}
	}
}
