// SPDX-License-Identifier: Apache-2.0

package sandruncmd

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/delinoio/mono/go/sandrun"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestSessionDownloadRejectsEmptyDestination(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.env[EnvOrganization] = f.org
	f.httpClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected RPC: %s", r.URL.Path)
		return nil, errors.New("unexpected RPC")
	})}
	const marker = "keep"
	markerPath := filepath.Join(f.wd, "marker.txt")
	if err := os.WriteFile(markerPath, []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}

	r := f.run("", "session", "download", "session-id", "guest.txt", "")
	if r.code != ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, "local-path must not be empty") {
		t.Errorf("download exit = %d, stdout = %q, stderr = %q, want an empty destination usage error", r.code, r.stdout, r.stderr)
	}
	entries, err := os.ReadDir(f.wd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "marker.txt" {
		t.Errorf("working directory entries = %v, want only marker.txt", entries)
	}
	if data, err := os.ReadFile(markerPath); err != nil || string(data) != marker {
		t.Errorf("marker.txt = %q, error = %v, want %q", data, err, marker)
	}
}

func TestSessionDownloadEscapesGuestEntryNames(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands")
	}
	f := newFixture(t)
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, f.wd)
	f.env[EnvAPIKey] = f.srv.APIKey
	f.env[EnvOrganization] = f.org
	created := f.ok("", "--output", "json", "session", "create", "linux")
	var session sandrunv1.DevSession
	if err := protojson.Unmarshal([]byte(created.stdout), &session); err != nil {
		t.Fatal(err)
	}
	id := session.GetDevSessionId()

	const name = "café\x1b\x07\n\r\t.txt"
	const escaped = `café\x1b\x07\n\r\t.txt`
	f.ok("", "session", "exec", id, "--", "sh", "-c",
		`mkdir rejected warnings && ln -s ../outside-sample "rejected/$1" && mkfifo "warnings/$1"`, "fixture", name)

	const progress = "download: preparing\ndownload: downloading\ndownload: applying\n"
	rejected := f.run("", "session", "download", id, "rejected", "rejected-output")
	want := progress + "error: sandrun: the archive entry " + escaped + " is a symbolic link that resolves outside the destination\n"
	if rejected.code != ExitError || rejected.stderr != want {
		t.Fatalf("rejected exit = %d, stderr = %q, want exit %d and %q", rejected.code, rejected.stderr, ExitError, want)
	}

	const warningSuffix = ": skipped an archive entry of an unsupported type"
	warned := f.ok("", "session", "download", id, "warnings", "text-output")
	want = progress + "warning: " + escaped + warningSuffix + "\n"
	if warned.stderr != want {
		t.Fatalf("text stderr = %q, want %q", warned.stderr, want)
	}

	warned = f.ok("", "--output", "json", "session", "download", id, "warnings", "json-output")
	var download sandrun.DownloadResult
	if err := json.Unmarshal([]byte(warned.stdout), &download); err != nil {
		t.Fatal(err)
	}
	if warned.stderr != "" || !slices.Equal(download.Warnings, []string{name + warningSuffix}) {
		t.Fatalf("JSON download warnings = %q, stderr = %q", download.Warnings, warned.stderr)
	}
}

func TestSessionDownloadEscapesDestinationInSummary(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the fake guest runs POSIX sh commands and Windows file names cannot hold a newline")
	}
	f := newFixture(t)
	f.srv.AddDevSessionProfile(f.org, "linux", sandrunv1.GuestOs_GUEST_OS_LINUX, f.wd)
	f.env[EnvAPIKey] = f.srv.APIKey
	f.env[EnvOrganization] = f.org
	created := f.ok("", "--output", "json", "session", "create", "linux")
	var session sandrunv1.DevSession
	if err := protojson.Unmarshal([]byte(created.stdout), &session); err != nil {
		t.Fatal(err)
	}
	id := session.GetDevSessionId()
	f.ok("", "session", "exec", id, "--", "sh", "-c", `printf data > file.txt`)

	const textName, jsonName = "text\nout.txt", "json\nout.txt"
	text := f.ok("", "session", "download", id, "file.txt", textName)
	if want := "Downloaded 1 files (4 bytes) to " + filepath.Join(f.wd, `text\nout.txt`) + ".\n"; text.stdout != want {
		t.Errorf("text stdout = %q, want %q", text.stdout, want)
	}
	if data, err := os.ReadFile(filepath.Join(f.wd, textName)); err != nil || string(data) != "data" {
		t.Errorf("downloaded file = %q, error = %v, want data under the raw name", data, err)
	}

	r := f.ok("", "--output", "json", "session", "download", id, "file.txt", jsonName)
	var download sandrun.DownloadResult
	if err := json.Unmarshal([]byte(r.stdout), &download); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(f.wd, jsonName); download.LocalPath != want {
		t.Errorf("JSON LocalPath = %q, want %q", download.LocalPath, want)
	}
}
