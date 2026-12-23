// SPDX-License-Identifier: FSL-1.1-ALv2

package codex

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
	"github.com/delinoio/mono/servers/sandrun-api/internal/webhook"
)

// TestSignatureVector checks the test vector of the Standard Webhooks
// reference libraries.
func TestSignatureVector(t *testing.T) {
	key, err := webhook.StandardWebhookKey("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw")
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"test": 2432232314}`)
	if got := Sign(key, "msg_p5jXN8AQM9LWM0D4loKWxJek", "1614265330", body); got != "g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=" {
		t.Fatalf("signature %s", got)
	}
	h := http.Header{}
	h.Set("webhook-id", "msg_p5jXN8AQM9LWM0D4loKWxJek")
	h.Set("webhook-timestamp", "1614265330")
	h.Set("webhook-signature", "v1,Zm9v v1a,x v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE=")
	at := time.Unix(1614265330, 0)
	if err := VerifySignature(key, h, body, at); err != nil {
		t.Fatalf("valid: %v", err)
	}
	if err := VerifySignature(key, h, body, at.Add(SignatureTolerance)); err != nil {
		t.Fatalf("at the tolerance: %v", err)
	}
	for name, fn := range map[string]func(http.Header) []byte{
		"changed body":    func(http.Header) []byte { return []byte(`{"test": 2432232315}`) },
		"no id":           func(h http.Header) []byte { h.Del("webhook-id"); return body },
		"no timestamp":    func(h http.Header) []byte { h.Del("webhook-timestamp"); return body },
		"text timestamp":  func(h http.Header) []byte { h.Set("webhook-timestamp", "soon"); return body },
		"no signature":    func(h http.Header) []byte { h.Del("webhook-signature"); return body },
		"v1 without data": func(h http.Header) []byte { h.Set("webhook-signature", "v1,"); return body },
		"other id":        func(h http.Header) []byte { h.Set("webhook-id", "msg_other"); return body },
	} {
		hh := h.Clone()
		if err := VerifySignature(key, hh, fn(hh), at); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := VerifySignature(key, h, body, at.Add(SignatureTolerance+time.Second)); err == nil {
		t.Error("stale: accepted")
	}
	if err := VerifySignature(key, h, body, at.Add(-SignatureTolerance-time.Second)); err == nil {
		t.Error("future: accepted")
	}
}

func TestSecretKey(t *testing.T) {
	if k, err := webhook.StandardWebhookKey("plain-secret"); err != nil || string(k) != "plain-secret" {
		t.Fatalf("without prefix: %q %v", k, err)
	}
	for _, bad := range []string{"whsec_", "whsec_not base64!", "whsec_YQ"} {
		if _, err := webhook.StandardWebhookKey(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestNeedsConnection(t *testing.T) {
	s := &Session{}
	if s.NeedsConnection() {
		t.Fatal("no environment")
	}
	s.Environment = &struct {
		Type               string `json:"type"`
		ID                 string `json:"id"`
		RemoteURL          string `json:"remote_url"`
		WorkspaceDirectory string `json:"workspace_directory"`
	}{Type: "self_hosted", ID: "env", RemoteURL: "https://api.openai.com/v1/agents/api"}
	if s.NeedsConnection() {
		t.Fatal("no required action")
	}
	s.RequiredActions = append(s.RequiredActions, struct {
		Type          string `json:"type"`
		EnvironmentID string `json:"environment_id"`
	}{Type: "environment_connection"})
	if !s.NeedsConnection() {
		t.Fatal("connection required")
	}
	s.Environment.Type = "openai_hosted"
	if s.NeedsConnection() {
		t.Fatal("not self-hosted")
	}
}

func TestValidRemote(t *testing.T) {
	long := "https://relay.openai.example/" + strings.Repeat("a", 2048-len("https://relay.openai.example/"))
	for u, want := range map[string]bool{
		"https://relay.openai.example/env/1":                       true,
		"https://relay.openai.example/" + strings.Repeat("a", 300): true,
		long:                                true,
		long + "a":                          false,
		"https://":                          false,
		"https:///executor":                 false,
		"https://:443/executor":             false,
		"https://[::1/executor":             false,
		"https://relay.openai.example:bad":  false,
		"https://relay.openai.example/%":    false,
		"http://relay.openai.example":       false,
		"https://relay.openai.example/a b":  false,
		"https://relay.openai.example/\x00": false,
	} {
		if got := validRemote(u); got != want {
			t.Errorf("validRemote(%q) = %v", u, got)
		}
	}
}

func TestValidWorkspace(t *testing.T) {
	for dir, ok := range map[string]bool{"/workspace": true, "/home/u/w": true, "workspace": false, "/a/../b": false, "/a\nb": false, "": false} {
		if validWorkspace(dir) != ok {
			t.Errorf("%q", dir)
		}
	}
}

// TestNodeChecksums checks only that nodeChecksumsVersion equals NodeVersion,
// that NodeVersion starts with "24." and that each of the four digests in
// nodeSHA256 has 64 characters. It does not compare the digest values with
// SHASUMS256.txt. Renovate updates the version only, so copy the four .tar.gz
// digests from that file into nodeSHA256 and set nodeChecksumsVersion.
func TestNodeChecksums(t *testing.T) {
	if nodeChecksumsVersion != NodeVersion {
		t.Fatalf("nodeSHA256 is for %s, NodeVersion is %s: copy the four .tar.gz sums from SHASUMS256.txt", nodeChecksumsVersion, NodeVersion)
	}
	if !strings.HasPrefix(NodeVersion, "24.") {
		t.Fatalf("NodeVersion %s is not Node.js 24", NodeVersion)
	}
	for _, k := range []string{"linux-x64", "linux-arm64", "darwin-x64", "darwin-arm64"} {
		if len(nodeSHA256[k]) != 64 {
			t.Errorf("%s: %q", k, nodeSHA256[k])
		}
	}
}

// TestInstallScript runs the install script with stub programs.
func TestInstallScript(t *testing.T) {
	if s := InstallScript(sandrunv1.GuestOs_GUEST_OS_WINDOWS); s != "exit 18\n" {
		t.Fatalf("Windows: %q", s)
	}
	if runtime.GOOS == "windows" {
		t.Skip("installer fixture requires /bin/sh on a POSIX host")
	}
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skipf("installer fixture requires /bin/sh: %v", err)
	}
	type installCase struct {
		stubs       map[string]string
		systemCodex string
		hostTools   []string
		muslLoader  string
		code        int
		output      string
	}
	// Redirect the loader paths so the script can probe both Linux libc cases
	// without reading the host's /lib.
	script := strings.ReplaceAll(InstallScript(sandrunv1.GuestOs_GUEST_OS_LINUX),
		"/lib/ld-musl-", `"$HOME"/ld-musl-`)
	run := func(t *testing.T, tc installCase) (int, string) {
		t.Helper()
		home := t.TempDir()
		bin := filepath.Join(home, ".local", "bin")
		tools := filepath.Join(home, "tools")
		for _, d := range []string{bin, tools} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for _, name := range tc.hostTools {
			p, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("installer fixture requires host tool %s: %v", name, err)
			}
			if err := os.Symlink(p, filepath.Join(tools, name)); err != nil {
				t.Fatal(err)
			}
		}
		writeStub := func(dir, name, body string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		writeStub(tools, "uname", `case "$1" in -s) echo Linux ;; -m) echo x86_64 ;; *) exit 1 ;; esac`)
		for name, body := range tc.stubs {
			writeStub(bin, name, body)
		}
		if tc.systemCodex != "" {
			writeStub(tools, "codex", tc.systemCodex)
		}
		if tc.muslLoader != "" {
			if err := os.WriteFile(filepath.Join(home, tc.muslLoader), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.Env = []string{"HOME=" + home, "PATH=" + tools, "TMPDIR=" + home, "npm_config_omit=optional"}
		out, err := cmd.CombinedOutput()
		var exitErr *exec.ExitError
		if err != nil && !errors.As(err, &exitErr) {
			t.Fatalf("run installer fixture: %v", err)
		}
		return cmd.ProcessState.ExitCode(), string(out)
	}
	npmChecks := `[ "$NPM_CONFIG_PREFIX" = "$HOME/.local" ] || exit 9
[ "$npm_config_omit" = optional ] || exit 9
[ "$1" = install ] && [ "$2" = -g ] && [ "$3" = --include=optional ] || exit 8
[ "$4" = "@openai/codex@` + CodexVersion + `" ] || exit 8
`
	npm := npmChecks + `printf '#!/bin/sh\n[ "$1" = "--version" ]\n' > "$HOME/.local/bin/codex"; chmod +x "$HOME/.local/bin/codex"`
	brokenNPM := npmChecks + `printf '#!/bin/sh\nexit 1\n' > "$HOME/.local/bin/codex"; chmod +x "$HOME/.local/bin/codex"`
	chmod := []string{"chmod"}
	downloadTools := []string{"mktemp", "rm"}
	cases := map[string]installCase{
		"codex present":      {stubs: map[string]string{"codex": `[ "$1" = "--version" ]`, "node": "echo 24", "npm": "exit 1"}},
		"working install":    {stubs: map[string]string{"node": "echo 24", "npm": npm}, hostTools: chmod},
		"broken launcher":    {stubs: map[string]string{"node": "echo 24", "npm": brokenNPM}, hostTools: chmod, code: 15},
		"missing launcher":   {stubs: map[string]string{"node": "echo 24", "npm": npmChecks + "exit 0"}, code: 15},
		"cached older codex": {stubs: map[string]string{"node": "echo 24", "npm": npm}, systemCodex: "exit 1", hostTools: chmod},
		"node 20 present":    {stubs: map[string]string{"node": "echo 20", "npm": npm}, hostTools: chmod},
		"npm fails":          {stubs: map[string]string{"node": "echo 22", "npm": "exit 1"}, code: 14},
		"node 14, no download": {
			stubs: map[string]string{
				"node": "echo 14", "npm": npm, "curl": "echo 'stub download failed'; exit 22", "tar": "exit 1",
				"sha256sum": "exit 7",
			},
			hostTools: downloadTools, code: 12, output: "stub download failed\n",
		},
		"no node, no tar": {code: 11},
		"no node, no downloader": {
			stubs: map[string]string{"tar": "exit 1", "sha256sum": "exit 7"}, hostTools: downloadTools, code: 10,
		},
		// The downloaded Node.js comes before Node.js 14 on PATH. The curl stub writes a marker at its -o path.
		// The sha256sum and tar stubs pass only when the archive path they receive holds that marker, so the
		// case fails when the downloader, the checksum step and the extractor use different paths.
		// The stubs use shell builtins only: the fixture PATH holds just the listed host tools.
		"node 14, download": {
			stubs: map[string]string{
				"node": "echo 14", "npm": npm,
				"curl":      `[ "$4" = -o ] || exit 8; printf 'archive-marker\n' > "$5"`,
				"sha256sum": `read -r marker < "$1" && [ "$marker" = archive-marker ] || exit 7; echo ` + nodeSHA256["linux-x64"],
				"tar": `[ "$1" = xzf ] || exit 8; read -r marker < "$2" && [ "$marker" = archive-marker ] || exit 7
mkdir -p "$4/bin" && printf '#!/bin/sh\necho 24\n' > "$4/bin/node" && chmod +x "$4/bin/node"`,
			},
			hostTools: []string{"cut", "mktemp", "rm", "mkdir", "mv", "chmod"},
		},
		"musl x86_64, no node":  {muslLoader: "ld-musl-x86_64.so.1", code: 17},
		"musl aarch64, no node": {muslLoader: "ld-musl-aarch64.so.1", code: 17},
		"musl, node present": {
			stubs: map[string]string{"node": "echo 24", "npm": npm}, hostTools: chmod, muslLoader: "ld-musl-x86_64.so.1",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			code, out := run(t, tc)
			if code != tc.code || out != tc.output {
				t.Errorf("exit %d with output %q, want exit %d with output %q", code, out, tc.code, tc.output)
			}
		})
	}
}
