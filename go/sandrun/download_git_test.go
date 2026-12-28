// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
)

func TestDownloadScrubsGitControls(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	client, server, org := newTestClient(t, "")
	session := newSession(t, client, server, org, posixGuestOS())
	workspace := session.GetWorkspacePath()

	preserved := map[string]string{
		"repo/.GiT/HEAD":                         "ref: refs/heads/main\n",
		"repo/.GiT/objects/12/object":            "object payload",
		"repo/.GiT/refs/heads/main":              "branch reference\n",
		"repo/.GiT/packed-refs":                  "packed references\n",
		"repo/.GiT/index":                        "index data",
		"repo/.GiT/logs/HEAD":                    "reflog data",
		"repo/README.md":                         "working file",
		"bare/head":                              "ref: refs/heads/main\n",
		"bare/Objects/payload":                   "bare object",
		"bare/Refs/heads/main":                   "bare branch\n",
		"linked/HEAD":                            "ref: refs/heads/main\n",
		"linked/CommonDir":                       "../common-alias\n",
		"common/objects/payload":                 "shared object",
		"ordinary/objects/foo":                   "ordinary file",
		"ordinary/refs/bar":                      "ordinary reference",
		"ordinary/hooks/info.txt":                "ordinary note",
		"ordinary/config":                        "ordinary config",
		"attachment.txt":                         "linked attachment",
		"reftable/HEAD":                          "ref: refs/heads/main\n",
		"reftable/refs/placeholder":              "ref placeholder",
		"reftable/objects/pack/data":             "pack data",
		"repo/.GiT/modules/vendor/sub/HEAD":      "ref: refs/heads/main\n",
		"repo/.GiT/modules/vendor/sub/objects/a": "submodule object",
		"repo/.GiT/modules/vendor/sub/refs/main": "submodule reference",
		"repo/.GiT/worktrees/linked/HEAD":        "ref: refs/heads/main\n",
		"repo/.GiT/worktrees/linked/commondir":   "../..\n",
	}
	removed := map[string]string{
		"repo/.GiT/CoNfIg":                           "[remote \"origin\"]\n\turl = fixture\n",
		"repo/.GiT/config.worktree":                  "[core]\n\tbare = false\n",
		"repo/.GiT/HooKs/nested/notes.txt":           "inert notes",
		"bare/CONFIG":                                "inert config",
		"linked/ConFig.Worktree":                     "inert worktree config",
		"common/HOOKS/notes.txt":                     "inert notes",
		"repo/.GiT/modules/vendor/sub/config":        "inert submodule config",
		"repo/.GiT/worktrees/linked/config.worktree": "inert linked config",
	}
	for name, contents := range preserved {
		writeDownloadFixture(t, workspace, name, contents)
	}
	for name, contents := range removed {
		writeDownloadFixture(t, workspace, name, contents)
	}
	const generated = "[core]\n\trepositoryformatversion = 1\n[extensions]\n\tobjectformat = sha256\n\trefstorage = reftable\n"
	writeDownloadFixture(t, workspace, "reftable/config", `[Core]
	bare = false
[Extensions] ObjectFormat = "sha256" # local format
	refStorage = ref"table" ; local format
[include]
	path = fixture
`)
	writeDownloadFixture(t, workspace, "indirect/checkout/.git", "gitdir: ../../bare\n")
	preserved["reftable/config"] = generated
	preserved["indirect/checkout/.git"] = "gitdir: ../../bare\n"

	if err := os.Link(filepath.Join(workspace, "attachment.txt"), filepath.Join(workspace, "repo/.GiT/HooKs/keep.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(workspace, "attachment.txt"), filepath.Join(workspace, "attachment-copy.txt")); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{
		"common/config":         "../ordinary/config",
		"common-alias":          "common",
		"link-directory/.git":   "../bare",
		"link-to-git":           "link-directory/.git",
		"link-to-control":       "repo/.GiT/HooKs/nested/notes.txt",
		"link-to-link":          "link-to-control",
		"ordinary/dangling":     "absent",
		"ordinary/payload-link": "objects/foo",
	}
	if err := os.Mkdir(filepath.Join(workspace, "link-directory"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(workspace, name)); err != nil {
			t.Fatal(err)
		}
	}
	dest := filepath.Join(t.TempDir(), "result")
	result, err := client.Download(t.Context(), DownloadParams{
		OrganizationID: org, DevSessionID: session.GetDevSessionId(), GuestPath: ".", LocalPath: dest,
	})
	if err != nil {
		t.Fatal(err)
	}
	var wantBytes int64
	for name, want := range preserved {
		body, err := os.ReadFile(filepath.Join(dest, name))
		if err != nil || string(body) != want {
			t.Errorf("downloaded %s = %q, %v, want %q", name, body, err, want)
		}
		wantBytes += int64(len(want))
	}
	for _, name := range []string{"common/config", "link-directory/.git", "link-to-git", "link-to-control", "link-to-link", "repo/.GiT/HooKs"} {
		removed[name] = ""
	}
	for name := range removed {
		if _, err := os.Lstat(filepath.Join(dest, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("removed %s: %v", name, err)
		}
	}
	for _, name := range []string{"common-alias", "ordinary/dangling", "ordinary/payload-link"} {
		got, err := os.Readlink(filepath.Join(dest, name))
		if err != nil || got != links[name] {
			t.Errorf("link %s = %q, %v", name, got, err)
		}
	}
	alias, err := os.ReadFile(filepath.Join(dest, "attachment-copy.txt"))
	if err != nil || string(alias) != preserved["attachment.txt"] {
		t.Errorf("hard link = %q, %v", alias, err)
	}
	wantFiles := len(preserved) + 3 + 1 // three symlinks and one hard link
	if !result.Directory || result.Files != wantFiles || result.Bytes != wantBytes {
		t.Errorf("download result = %+v, want %d files and %d bytes", result, wantFiles, wantBytes)
	}
	wantWarnings := []string{"bare", "common", "linked", "reftable", "repo/.GiT", "repo/.GiT/modules/vendor/sub", "repo/.GiT/worktrees/linked", "link-directory/.git"}
	if len(result.Warnings) != len(wantWarnings) {
		t.Fatalf("warnings = %v, want one for each of %v", result.Warnings, wantWarnings)
	}
	for i, name := range wantWarnings {
		if !strings.HasPrefix(result.Warnings[i], name+": ") {
			t.Errorf("warning %d = %q, want %s", i, result.Warnings[i], name)
		}
	}
}

func TestDownloadTreatsGitPathAsMetadataRoot(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	client, server, org := newTestClient(t, "")
	session := newSession(t, client, server, org, posixGuestOS())
	for _, tc := range []struct{ name, guest, dest string }{
		{"guest path", ".GiT", "export"},
		{"local path", "export", ".GiT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writeDownloadFixture(t, session.GetWorkspacePath(), tc.guest+"/CONFIG", "guest settings")
			writeDownloadFixture(t, session.GetWorkspacePath(), tc.guest+"/data", "history")
			dest := filepath.Join(t.TempDir(), tc.dest)
			result, err := client.Download(t.Context(), DownloadParams{
				OrganizationID: org, DevSessionID: session.GetDevSessionId(), GuestPath: tc.guest, LocalPath: dest,
			})
			if err != nil {
				t.Fatal(err)
			}
			if result == nil || result.Files != 1 || result.Bytes != 7 || len(result.Warnings) != 1 {
				t.Fatalf("download result = %+v", result)
			}
			checkDownloadedFiles(t, dest, []string{"data"}, []string{"history"})
		})
	}
}

func TestDownloadRejectsGitControlPathsBeforeProbe(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	client, server, org := newTestClient(t, "")
	session := newSession(t, client, server, org, posixGuestOS())
	writeDownloadFixture(t, session.GetWorkspacePath(), "report.txt", "report")
	local := t.TempDir()
	writeDownloadFixture(t, local, "existing", "existing")
	writeDownloadFixture(t, local, ".GiT/WoRkTrEeS/deep/item/config.worktree", "previous")
	if err := os.Symlink(".GiT/WoRkTrEeS/deep/item", filepath.Join(local, "alias")); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ name, guest, local string }{
		{"guest config", ".GIT/./CONFIG", "existing"},
		{"guest module hooks", "./.git/Modules/vendor/sub/inner/HOOKS/note.txt", "existing"},
		{"guest worktree config", ".git/worktrees/x/y/z/config.worktree", "existing"},
		{"missing local parent", "report.txt", ".git/modules/new/module/Config"},
		{"local worktree alias", "report.txt", "alias/Config.Worktree"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(server.ExecRequests())
			result, err := client.Download(t.Context(), DownloadParams{
				OrganizationID: org, DevSessionID: session.GetDevSessionId(),
				GuestPath: tc.guest, LocalPath: filepath.Join(local, tc.local),
			})
			if result != nil || connect.CodeOf(err) != connect.CodeFailedPrecondition {
				t.Fatalf("download = %+v, %v", result, err)
			}
			if len(server.ExecRequests()) != before || len(server.ReadRequests()) != 0 {
				t.Fatal("rejected download contacted the guest")
			}
		})
	}
	if got, err := os.ReadFile(filepath.Join(local, "existing")); err != nil || string(got) != "existing" {
		t.Errorf("previous destination = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(local, "alias/config.worktree")); err != nil || string(got) != "previous" {
		t.Errorf("previous worktree config = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(local, ".git/modules")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("rejected download created parent directories: %v", err)
	}
}

func writeDownloadFixture(t *testing.T, dir, name, contents string) {
	t.Helper()
	file := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}
