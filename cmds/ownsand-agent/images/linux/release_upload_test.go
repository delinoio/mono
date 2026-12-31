// SPDX-License-Identifier: FSL-1.1-ALv2

package linux

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPublishManifestLast(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Linux release workflow")
	}
	for _, name := range []string{"bash", "base64", "jq", "sha256sum"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("%s unavailable: %v", name, err)
		}
	}
	fixture := t.TempDir()
	write := func(name, data string) {
		if err := writeFixtureScript(filepath.Join(fixture, name), []byte(data), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write("curl", `#!/usr/bin/env bash
set -euo pipefail
url="${!#}"
printf '%s\n' "${url##*/}" >>"$RECORD"
[[ "$*" != *sample-password* ]]
if [[ "$url" == *"$FAIL"* ]]; then printf 503; else printf 200; fi
`)
	source, kernel, root := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	payload := fmt.Sprintf(`{"format":"ownsand-linux-image-v1","arch":"amd64","sources":{"sha256":"%s"},"kernel":{"sha256":"%s"},"rootfs":{"sha256":"%s"}}`, source, kernel, root)
	write("manifest.json", fmt.Sprintf(`{"payload":"%s"}`, base64.StdEncoding.EncodeToString([]byte(payload))))
	for _, file := range []string{"sources.tar", "rootfs.ext4.gz", "vmlinux.gz"} {
		write(file, "fixture")
	}
	const success = "success"
	for _, fail := range []string{success, kernel} {
		record := filepath.Join(fixture, "record-"+fail)
		cmd := exec.Command("bash", "release-upload.sh", "amd64", fixture)
		cmd.Env = append(os.Environ(), "PATH="+fixture+":"+os.Getenv("PATH"), "RECORD="+record, "FAIL="+fail,
			"RELEASES_R2_ACCOUNT_ID="+strings.Repeat("0", 32), "RELEASES_R2_BUCKET=fixture", "RELEASES_R2_ACCESS_KEY_ID=sample-user", "RELEASES_R2_SECRET_ACCESS_KEY=sample-password")
		out, err := cmd.CombinedOutput()
		if (err == nil) != (fail == success) {
			t.Fatalf("upload %s: %v, %s", fail, err, out)
		}
		files, err := os.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		want := source + ".tar\n" + kernel + ".gz\n"
		if fail == success {
			want += root + ".gz\nmanifest.json\n"
		}
		if string(files) != want {
			t.Fatalf("uploads: %q, want %q", files, want)
		}
	}
}
