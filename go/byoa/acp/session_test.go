// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	byoav1 "github.com/delinoio/mono/protos/delino/byoa/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestExecuteWorkingDirectory(t *testing.T) {
	t.Parallel()
	runDirectory := canonicalTempDir(t)
	inside := filepath.Join(runDirectory, "inside")
	outside := canonicalTempDir(t)
	expected := filepath.Join(filepath.Dir(outside), "outside")
	if err := os.Mkdir(expected, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(runDirectory, "link")

	callSession := newSession(nil, nil, runDirectory)
	if err := os.Symlink(outside, link); err == nil {
		call := callSession.merge(toolUpdate{
			ID: "tool", Kind: "execute",
			RawInput: json.RawMessage(`{"command":"pwd","cwd":"link/../outside"}`),
		})
		want := expected
		if filepath.Separator == '\\' {
			// Windows junctions and symlinks are unresolved reparse points.
			want = filepath.Join(runDirectory, "outside")
		}
		if !call.GetWorkingDirectoryOutsideRun() || call.GetWorkingDirectory() != want {
			t.Fatalf("working directory = %q outside=%v, want %q outside", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun(), want)
		}
	} else {
		t.Logf("symlink traversal subcase unavailable: %v", err)
	}
	if filepath.Separator == '/' {
		backslashDirectory := filepath.Join(runDirectory, `safe\dir`)
		if err := os.Symlink(outside, backslashDirectory); err == nil {
			call := callSession.merge(toolUpdate{
				ID: "backslash", Kind: "execute",
				RawInput: json.RawMessage(`{"cwd":` + mustJSON(t, `safe\dir/..`) + `}`),
			})
			if !call.GetWorkingDirectoryOutsideRun() || call.GetWorkingDirectory() != filepath.Dir(outside) {
				t.Fatalf("backslash filename traversal = %q outside=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun())
			}
		} else {
			t.Logf("backslash filename symlink subcase unavailable: %v", err)
		}
	}

	call := callSession.merge(toolUpdate{ID: "tool", Kind: "execute", RawInput: json.RawMessage(`{"workdir":"inside"}`)})
	if call.GetWorkingDirectoryOutsideRun() || call.GetWorkingDirectory() != inside {
		t.Fatalf("relative workdir = %q outside=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun())
	}
	call = callSession.merge(toolUpdate{ID: "tool", Kind: "execute"})
	if call.GetWorkingDirectory() != inside || call.GetWorkingDirectoryOutsideRun() {
		t.Fatalf("empty update lost working directory: %q outside=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun())
	}
	rootAlias := runDirectory + "-alias"
	if err := os.Symlink(runDirectory, rootAlias); err == nil {
		aliasInside := filepath.Join(rootAlias, "inside")
		call = callSession.merge(toolUpdate{
			ID: "tool", Kind: "execute",
			RawInput: json.RawMessage(`{"Cwd":` + mustJSON(t, aliasInside) + `}`),
		})
		want, wantOutside := inside, false
		if filepath.Separator == '\\' {
			want, wantOutside = aliasInside, true
		}
		if call.GetWorkingDirectory() != want || call.GetWorkingDirectoryOutsideRun() != wantOutside {
			t.Fatalf("symlinked run root = %q outside=%v, want %q outside=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun(), want, wantOutside)
		}
	} else {
		t.Logf("symlinked run root subcase unavailable: %v", err)
	}
	call = callSession.merge(toolUpdate{
		ID: "tool", Kind: "execute",
		Locations: []struct {
			Path string `json:"path"`
		}{{Path: "inside"}, {Path: outside}},
	})
	if call.GetWorkingDirectory() != outside || !call.GetWorkingDirectoryOutsideRun() {
		t.Fatalf("outside location was not preferred: %q outside=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun())
	}
	call = callSession.merge(toolUpdate{
		ID: "tool", Kind: "execute",
		Locations: []struct {
			Path string `json:"path"`
		}{{Path: ""}},
	})
	if call.GetWorkingDirectory() != outside || !call.GetWorkingDirectoryOutsideRun() {
		t.Fatalf("empty location update lost directory facts: %q outside=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun())
	}
	file := filepath.Join(runDirectory, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{"file" + string(filepath.Separator) + "..", "file" + string(filepath.Separator) + "."} {
		call = callSession.merge(toolUpdate{
			ID: invalid, Kind: "execute",
			RawInput: json.RawMessage(`{"cwd":` + mustJSON(t, invalid) + `}`),
		})
		if !call.GetWorkingDirectoryOutsideRun() {
			t.Errorf("file intermediate %q was accepted inside the run", invalid)
		}
	}
	call = callSession.merge(toolUpdate{
		ID: "file", Kind: "execute",
		RawInput: json.RawMessage(`{"cwd":` + mustJSON(t, file) + `}`),
	})
	if !call.GetWorkingDirectoryOutsideRun() || call.GetWorkingDirectory() != file {
		t.Fatalf("file target = %q outside=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun())
	}
}

func TestExecuteWorkingDirectoryLengthAndUNC(t *testing.T) {
	t.Parallel()
	runDirectory := canonicalTempDir(t)
	callSession := newSession(nil, nil, runDirectory)
	long, err := json.Marshal(map[string]string{"cwd": strings.Repeat("x", 4097)})
	if err != nil {
		t.Fatal(err)
	}
	call := callSession.merge(toolUpdate{ID: "long", Kind: "execute", RawInput: long})
	if call.GetWorkingDirectory() != "" || !call.GetTruncated() || !call.GetWorkingDirectoryOutsideRun() {
		t.Fatalf("long directory = %q outside=%v truncated=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun(), call.GetTruncated())
	}
	call = callSession.merge(toolUpdate{ID: "unc", Kind: "execute", RawInput: json.RawMessage(`{"cwd":"\\\\server\\share"}`)})
	if filepath.Separator == '\\' {
		if !call.GetWorkingDirectoryOutsideRun() {
			t.Fatalf("UNC directory was not marked outside: %+v", call)
		}
	} else {
		literal := `\\server\share`
		if err := os.Mkdir(filepath.Join(runDirectory, literal), 0o700); err != nil {
			t.Fatal(err)
		}
		call = callSession.merge(toolUpdate{ID: "native-separators", Kind: "execute", RawInput: json.RawMessage(`{"cwd":"\\\\server\\share"}`)})
		want := filepath.Join(runDirectory, literal)
		if call.GetWorkingDirectoryOutsideRun() || call.GetWorkingDirectory() != want {
			t.Fatalf("native separator path = %q outside=%v, want %q inside", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun(), want)
		}
	}
}

func TestExecuteWorkingDirectoryOmitsInvalidUTF8(t *testing.T) {
	t.Parallel()
	callSession := newSession(nil, nil, string([]byte{'/', 't', 'm', 'p', '/', 0xff}))
	call := callSession.merge(toolUpdate{
		ID: "invalid", Kind: "execute", RawInput: json.RawMessage(`{"cwd":"child"}`),
	})
	if call.GetWorkingDirectory() != "" || !call.GetTruncated() || !call.GetWorkingDirectoryOutsideRun() {
		t.Fatalf("invalid path = %q outside=%v truncated=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun(), call.GetTruncated())
	}
	if _, err := protojson.Marshal(&byoav1.PermissionRequest{ToolCall: call}); err != nil {
		t.Fatalf("permission event could not be encoded: %v", err)
	}
}

func TestWindowsUNCDetectionAcceptsMixedSeparators(t *testing.T) {
	t.Parallel()
	if filepath.Separator != '\\' {
		t.Skip("Windows path semantics")
	}
	for _, path := range []string{`\\server\share`, `//server/share`, `/\server/share`, `\/server/share`} {
		if !isUNCPath(path) {
			t.Errorf("did not recognize UNC path %q", path)
		}
	}
}

func TestWindowsRootedPathsAreNotRunRelative(t *testing.T) {
	t.Parallel()
	if filepath.Separator != '\\' {
		t.Skip("Windows path semantics")
	}
	for _, path := range []string{`\outside`, `/outside`} {
		if !isWindowsCurrentDriveRootedPath(path) {
			t.Errorf("did not recognize drive-rooted path %q", path)
		}
		got, outside := resolveToolDirectory(`C:\run`, path)
		if !outside || got != filepath.Clean(path) {
			t.Errorf("rooted path %q = %q outside=%v", path, got, outside)
		}
	}
	got, outside := resolveToolDirectory(`\\server\share\run`, `child`)
	if !outside || got != `\\server\share\run\child` {
		t.Errorf("UNC base child = %q outside=%v", got, outside)
	}
}

func canonicalTempDir(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

func mustJSON(t *testing.T, value string) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}
