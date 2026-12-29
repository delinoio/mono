// SPDX-License-Identifier: Apache-2.0

package acp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExecuteWorkingDirectory(t *testing.T) {
	runDirectory := t.TempDir()
	inside := filepath.Join(runDirectory, "inside")
	outside := t.TempDir()
	expected := filepath.Join(filepath.Dir(outside), "outside")
	if err := os.Mkdir(expected, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(runDirectory, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	callSession := newSession(nil, nil, runDirectory)
	call := callSession.merge(toolUpdate{
		ID: "tool", Kind: "execute",
		RawInput: json.RawMessage(`{"command":"pwd","cwd":"link/../outside"}`),
	})
	if !call.GetWorkingDirectoryOutsideRun() || call.GetWorkingDirectory() != expected {
		t.Fatalf("resolved working directory = %q outside=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun())
	}

	call = callSession.merge(toolUpdate{ID: "tool", Kind: "execute", RawInput: json.RawMessage(`{"workdir":"inside"}`)})
	if call.GetWorkingDirectoryOutsideRun() || call.GetWorkingDirectory() != inside {
		t.Fatalf("relative workdir = %q outside=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun())
	}
	call = callSession.merge(toolUpdate{ID: "tool", Kind: "execute"})
	if call.GetWorkingDirectory() != inside || call.GetWorkingDirectoryOutsideRun() {
		t.Fatalf("empty update lost working directory: %q outside=%v", call.GetWorkingDirectory(), call.GetWorkingDirectoryOutsideRun())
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
}

func TestExecuteWorkingDirectoryLengthAndUNC(t *testing.T) {
	runDirectory := t.TempDir()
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
	if !call.GetWorkingDirectoryOutsideRun() {
		t.Fatalf("UNC directory was not marked outside: %+v", call)
	}
	if call.GetWorkingDirectory() == "" {
		t.Fatal("UNC directory should be shown when within the length limit")
	}
}
