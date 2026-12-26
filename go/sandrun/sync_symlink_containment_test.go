// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

// writeFiles writes files by slash path below dir.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// linkGuestDir replaces a directory of the guest workspace with a symbolic
// link to target, as a guest process can.
func linkGuestDir(t *testing.T, ws, dir, target string) {
	t.Helper()
	full := filepath.Join(ws, filepath.FromSlash(dir))
	if err := os.RemoveAll(full); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, full); err != nil {
		t.Fatal(err)
	}
}

func checkFileContent(t *testing.T, name, want string) {
	t.Helper()
	if got, err := os.ReadFile(name); err != nil || string(got) != want {
		t.Errorf("%s = %q, %v, want %q", name, got, err, want)
	}
}

// TestSyncKeepsDeletionsInsideTheWorkspace replaces guest directories with
// symbolic links that leave the workspace and then deletes the files that the
// manifest lists below them.
func TestSyncKeepsDeletionsInsideTheWorkspace(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{
		"linked/deep/file.txt": "managed",
		"linked/gone.txt":      "managed",
		"plain/file.txt":       "managed",
		"keep.txt":             "keep",
	}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	// The outside directory holds one of the two managed names, so the other
	// deletion finds nothing to remove.
	writeFiles(t, outside, map[string]string{"deep/file.txt": "outside"})
	linkGuestDir(t, ws, "linked", outside)
	writeFiles(t, ws, map[string]string{"plain/guest.log": "guest"})
	for _, name := range []string{"linked", "plain"} {
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}

	res, err := c.Sync(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	checkFileContent(t, filepath.Join(outside, "deep", "file.txt"), "outside")
	if _, err := os.Stat(filepath.Join(ws, "plain", "file.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ordinary managed file should be deleted: %v", err)
	}
	checkFileContent(t, filepath.Join(ws, "plain", "guest.log"), "guest")
	checkFileContent(t, filepath.Join(ws, "keep.txt"), "keep")
	// linked/gone.txt was already absent and plain/file.txt was removed.
	if res.Deleted != 2 {
		t.Errorf("Deleted = %d, want 2", res.Deleted)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], `"linked/deep/file.txt": skipped deletion`) {
		t.Errorf("Warnings = %q", res.Warnings)
	}
	m := guestManifest(t, ds)
	if len(m.Files) != 1 || m.Files["keep.txt"] == (manifestEntry{}) {
		t.Errorf("manifest files = %v, want only keep.txt", m.Files)
	}
}

// TestSyncKeepsReplacementRemovalsInsideTheWorkspace turns a file into a
// directory locally while the guest parent of that file is a symbolic link.
func TestSyncKeepsReplacementRemovalsInsideTheWorkspace(t *testing.T) {
	t.Parallel()
	needPOSIX(t)
	c, srv, org := newTestClient(t, "")
	ds := newSession(t, c, srv, org, sandrunv1.GuestOs_GUEST_OS_LINUX)
	ws := ds.GetWorkspacePath()
	dir := newRepo(t, map[string]string{"parent/item": "managed"}, nil, "")
	params := SyncParams{OrganizationID: org, DevSessionID: ds.GetDevSessionId(), LocalDir: dir}
	if _, err := c.Sync(t.Context(), params); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{"item": "outside"})
	linkGuestDir(t, ws, "parent", outside)
	if err := os.Remove(filepath.Join(dir, "parent", "item")); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"parent/item/child.txt": "child"})

	// The extraction can replace the link with a directory, or fail on a tar
	// that keeps it. Neither outcome may touch the file outside.
	res, err := c.Sync(t.Context(), params)
	if err == nil && !slices.ContainsFunc(res.Warnings, func(w string) bool {
		return strings.Contains(w, `"parent/item": skipped deletion`)
	}) {
		t.Errorf("Warnings = %q", res.Warnings)
	}
	checkFileContent(t, filepath.Join(outside, "item"), "outside")
}

// TestApplyScriptSkipsLinkedRemovals runs the apply command on every removal
// list with paths below a symbolic link that leaves the workspace.
func TestApplyScriptSkipsLinkedRemovals(t *testing.T) {
	needPOSIX(t)
	t.Parallel()
	ws := filepath.Join(t.TempDir(), "workspace")
	outside := t.TempDir()
	// A path can hold a line break, so the report encodes it.
	const odd = "link/line\nbreak "
	writeFiles(t, outside, map[string]string{"strict": "o", "replace": "o", "alias": "o", "line\nbreak ": "o"})
	writeFiles(t, ws, map[string]string{"real/strict": "r", "real/replace": "r", "real/alias": "r"})
	for _, name := range []string{"empty/prune", "empty/aliasPrune", "old"} {
		if err := os.MkdirAll(filepath.Join(outside, filepath.FromSlash(name)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"realEmpty/prune", "realEmpty/aliasPrune", "realOld"} {
		if err := os.MkdirAll(filepath.Join(ws, filepath.FromSlash(name)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(ws, "link")); err != nil {
		t.Fatal(err)
	}

	lists := t.TempDir()
	env := []string{"PATH=" + os.Getenv("PATH"), guestEnvWorkspace + "=" + ws}
	for _, list := range []struct {
		env   string
		paths []string
	}{
		{guestEnvDeletes, []string{"real/strict", "link/strict", odd, "link/missing"}},
		{guestEnvAliasReplace, []string{"real/alias", "incoming", "link/alias", "incoming"}},
		{guestEnvReplaceFiles, []string{"real/replace", "link/replace"}},
		{guestEnvPrunes, []string{"realEmpty/prune", "link/empty/prune"}},
		// A second spelling with ./ names the same directory on any volume.
		{guestEnvAliasPrunes, []string{
			"realOld", "./realOld", "realEmpty/aliasPrune",
			"realOld", "./realOld", "link/empty/aliasPrune",
		}},
	} {
		name := filepath.Join(lists, list.env)
		if err := os.WriteFile(name, pathList(list.paths, false), 0o644); err != nil {
			t.Fatal(err)
		}
		env = append(env, list.env+"="+name)
	}
	args, err := guestCommand(sandrunv1.GuestOs_GUEST_OS_LINUX, opApply)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			t.Fatalf("apply: %v: %s", err, exit.Stderr)
		}
		t.Fatal(err)
	}

	for _, name := range []string{"strict", "replace", "alias", "line\nbreak "} {
		checkFileContent(t, filepath.Join(outside, name), "o")
	}
	for _, name := range []string{"empty/prune", "empty/aliasPrune"} {
		if _, err := os.Stat(filepath.Join(outside, filepath.FromSlash(name))); err != nil {
			t.Errorf("outside directory %s: %v", name, err)
		}
	}
	for _, name := range []string{"real/strict", "real/replace", "real/alias", "realEmpty/prune", "realEmpty/aliasPrune"} {
		if _, err := os.Lstat(filepath.Join(ws, filepath.FromSlash(name))); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("in-workspace entry %s should be removed: %v", name, err)
		}
	}
	var scan linkFailureScan
	scan.write(out)
	scan.end()
	slices.Sort(scan.skipped)
	want := []string{"link/alias", odd, "link/replace", "link/strict"}
	slices.Sort(want)
	if !slices.Equal(scan.skipped, want) || !scan.pruneDone || scan.lost {
		t.Errorf("scan = skipped %q done %v lost %v, want %q", scan.skipped, scan.pruneDone, scan.lost, want)
	}
}
