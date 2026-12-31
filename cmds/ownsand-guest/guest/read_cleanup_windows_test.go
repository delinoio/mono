// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsReadSnapshotCleanupDenial(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		held string
		deny string
	}{
		{name: "denial only", deny: "a-denied"},
		{name: "handle first", held: "a-held", deny: "z-denied"},
		{name: "denial first", held: "z-held", deny: "a-denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			disableWindowsFixtureBackupPrivileges(t)
			state := t.TempDir()
			old := filepath.Join(state, "reads", "snapshots-old")
			nested := filepath.Join(old, "nested")
			if err := os.MkdirAll(nested, 0o700); err != nil {
				t.Fatal(err)
			}
			denied := filepath.Join(nested, tc.deny)
			if err := os.WriteFile(denied, []byte("synthetic snapshot"), 0o600); err != nil {
				t.Fatal(err)
			}
			var held *os.File
			if tc.held != "" {
				held = holdReadStartupFile(t, filepath.Join(nested, tc.held))
			}
			lock := prepareReadCleanupFixture(t, state)
			restore := denyReadCleanupDeletion(t, denied)
			if held != nil {
				if err := os.Remove(held.Name()); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
					t.Fatalf("independent handle fixture: %v, want ERROR_SHARING_VIOLATION", err)
				}
			}

			var logs bytes.Buffer
			cfg := Config{StateDir: state, Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
			assertPreparedReadCleanupFailure(t, lock, cfg.Logger, windows.ERROR_ACCESS_DENIED, "snapshots-old")
			if logs.Len() != 0 {
				t.Fatalf("unexpected warning on fatal cleanup: %s", &logs)
			}
			if held != nil {
				if err := held.Close(); err != nil {
					t.Fatal(err)
				}
			}
			restore()

			startAfterReadCleanupFailure(t, cfg, old)
		})
	}
}

func TestWindowsReadSnapshotCleanupRootDenial(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		heldFile bool
	}{
		{name: "empty root"},
		{name: "root with held snapshot", heldFile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			disableWindowsFixtureBackupPrivileges(t)
			state := t.TempDir()
			root := filepath.Join(state, "reads")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			var held *os.File
			var entries []string
			if tc.heldFile {
				held = holdReadStartupFile(t, filepath.Join(root, "snapshots-old", "held"))
				entries = []string{"snapshots-old"}
			}
			lock := prepareReadCleanupFixture(t, state)
			restore := denyReadCleanupDeletion(t, root)

			cfg := Config{StateDir: state}
			assertPreparedReadCleanupFailure(t, lock, slog.Default(), windows.ERROR_ACCESS_DENIED, entries...)
			if held != nil {
				if err := held.Close(); err != nil {
					t.Fatal(err)
				}
			}
			restore()
			startAfterReadCleanupFailure(t, cfg, filepath.Join(root, "snapshots-old"))
		})
	}
}

func disableWindowsFixtureBackupPrivileges(t *testing.T) {
	t.Helper()
	// Windows directory operations can request backup intent. Test ordinary
	// DACL enforcement even if the runner has backup or restore privileges.
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	if err := windows.ImpersonateSelf(windows.SecurityImpersonation); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := windows.RevertToSelf(); err != nil {
			t.Error(err)
		}
	})
	var token windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_ADJUST_PRIVILEGES, true, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	for _, name := range []string{"SeBackupPrivilege", "SeRestorePrivilege"} {
		var id windows.LUID
		if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr(name), &id); err != nil {
			t.Fatal(err)
		}
		disabled := windows.Tokenprivileges{PrivilegeCount: 1, Privileges: [1]windows.LUIDAndAttributes{{Luid: id}}}
		if err := windows.AdjustTokenPrivileges(token, false, &disabled, 0, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func prepareReadCleanupFixture(t *testing.T, state string) *stateLock {
	t.Helper()
	lock, err := lockStateDir(state)
	if err != nil {
		t.Fatalf("prepare state for cleanup: %v", err)
	}
	t.Cleanup(lock.release)
	return lock
}

func assertPreparedReadCleanupFailure(t *testing.T, lock *stateLock, logger *slog.Logger, cause error, wantEntries ...string) {
	t.Helper()
	// Install the denial after state preparation. This is the same cleanup
	// stage that New runs with the lock held.
	defer lock.release()
	root := filepath.Join(lock.dir, "reads")
	reads, err := newReadManager(root, time.Now, logger)
	if reads != nil {
		reads.close(readCloseGrace)
		t.Fatal("read manager started despite a fatal cleanup error")
	}
	assertReadCleanupFailure(t, root, err, cause, wantEntries...)
}

func TestWindowsReadSnapshotCleanupKeepsJunctionTarget(t *testing.T) {
	t.Parallel()
	// The second case keeps characters that cmd.exe parses specially in the
	// names of the junction and its target. The fixture creates the junction
	// without a shell, so these names reach Windows as written.
	for _, tc := range []struct {
		name   string
		link   string
		target string
	}{
		{name: "ordinary", link: "junction", target: "target"},
		{name: "punctuation", link: "junction&^%(link)!", target: "target&^%(dir)!;,=@#$+'~[]{} x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state := t.TempDir()
			old := filepath.Join(state, "reads", "snapshots-old")
			held := holdReadStartupFile(t, filepath.Join(old, "held"))
			target := filepath.Join(t.TempDir(), tc.target)
			if err := os.Mkdir(target, 0o700); err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(target, "keep")
			if err := os.WriteFile(marker, []byte("outside tree"), 0o600); err != nil {
				t.Fatal(err)
			}
			originalACL := windowsStateSecurity(t, marker).String()
			link := filepath.Join(old, tc.link)
			createJunction(t, link, target)

			// Keep the junction present through the initial RemoveAll so the
			// fallback must inspect it too.
			name, err := windows.UTF16PtrFromString(extendedPath(link))
			if err != nil {
				t.Fatal(err)
			}
			handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING,
				windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = windows.CloseHandle(handle) })

			srv, err := New(Config{StateDir: state})
			if err != nil {
				t.Fatalf("start with held snapshot file and junction: %v", err)
			}
			t.Cleanup(func() { _ = srv.Close() })
			if filepath.Base(srv.reads.dir) == filepath.Base(old) || !exists(t, link) {
				t.Fatal("helper did not retain the held link in a separate snapshot directory")
			}
			if got, err := os.ReadFile(marker); err != nil || string(got) != "outside tree" {
				t.Fatalf("junction target marker = %q, %v", got, err)
			}
			if got := windowsStateSecurity(t, marker).String(); got != originalACL {
				t.Fatalf("junction target ACL changed from %q to %q", originalACL, got)
			}
			if err := held.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// createJunction makes link a junction (mount point) to the existing directory
// target. It sets the reparse point itself with FSCTL_SET_REPARSE_POINT, so
// link and target are literal paths: unlike mklink through cmd.exe, no shell
// parses characters such as &, ^, % or ( in them. It fails the test unless the
// result is a reparse point that resolves to target.
func createJunction(t *testing.T, link, target string) {
	t.Helper()
	target, err := filepath.Abs(target)
	if err != nil {
		t.Fatal(err)
	}
	buf, err := mountPointReparseBuffer(target)
	if err != nil {
		t.Fatal(err)
	}
	link = extendedPath(link)
	if err := os.Mkdir(link, 0o700); err != nil {
		t.Fatalf("create junction directory: %v", err)
	}
	name, err := windows.UTF16PtrFromString(link)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		t.Fatalf("open junction directory: %v", err)
	}
	var returned uint32
	err = windows.DeviceIoControl(handle, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &returned, nil)
	if closeErr := windows.CloseHandle(handle); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatalf("set junction reparse point: %v", err)
	}

	attrs, err := windows.GetFileAttributes(name)
	if err != nil {
		t.Fatal(err)
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		t.Fatalf("junction %q has attributes %#x, want the reparse point flag", link, attrs)
	}
	if got, err := os.Readlink(link); err != nil || !strings.EqualFold(got, target) {
		t.Fatalf("junction %q resolves to %q, %v, want %q", link, got, err, target)
	}
}

func assertReadStartupCleanupFailure(t *testing.T, cfg Config, cause error, wantEntries ...string) {
	t.Helper()
	srv, err := New(cfg)
	if srv != nil {
		_ = srv.Close()
	}
	if !errors.Is(err, cause) || srv != nil {
		t.Fatalf("start: server returned = %t, error = %v, want %v", srv != nil, err, cause)
	}
	assertReadCleanupFailure(t, filepath.Join(cfg.StateDir, "reads"), err, cause, wantEntries...)
	lock, err := lockStateDir(cfg.StateDir)
	if err != nil {
		t.Fatalf("take state lock after failed start: %v", err)
	}
	lock.release()
}

func assertReadCleanupFailure(t *testing.T, root string, err, cause error, wantEntries ...string) {
	t.Helper()
	if !errors.Is(err, cause) {
		t.Fatalf("cleanup error = %v, want %v", err, cause)
	}
	if want := "guest: clear read snapshots: " + cause.Error(); err.Error() != want {
		t.Errorf("startup error = %q, want %q", err, want)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, wantEntries) {
		t.Fatalf("reads after failed start: %v, want %v", names, wantEntries)
	}
}

func startAfterReadCleanupFailure(t *testing.T, cfg Config, old string) {
	t.Helper()
	srv, err := New(cfg)
	if err != nil {
		t.Fatalf("start after removing the deletion block: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old snapshot directory after restart: %v, want not exist", err)
	}
	if info, err := os.Stat(srv.reads.dir); err != nil || !info.IsDir() {
		t.Fatalf("fresh snapshot directory: %v", err)
	}
}

// Windows permits deletion via either DELETE on the entry or
// FILE_DELETE_CHILD on its parent. Deny both, and prove the denial
// before letting the helper touch the fixture.
func denyReadCleanupDeletion(t *testing.T, path string) func() {
	t.Helper()
	const fileDeleteChild windows.ACCESS_MASK = 0x40
	restoreParent := denyReadCleanupAccess(t, filepath.Dir(path), fileDeleteChild)
	restoreEntry := denyReadCleanupAccess(t, path, windows.DELETE)
	if err := os.Remove(path); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Fatalf("native denied deletion of %s: %v, want ERROR_ACCESS_DENIED (%d)", filepath.Base(path), err, windows.ERROR_ACCESS_DENIED)
	}
	t.Logf("native denied deletion: ERROR_ACCESS_DENIED (%d)", windows.ERROR_ACCESS_DENIED)
	return func() {
		restoreEntry()
		restoreParent()
	}
}

func denyReadCleanupAccess(t *testing.T, path string, access windows.ACCESS_MASK) func() {
	t.Helper()
	path = extendedPath(path)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	original, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	var pins runtime.Pinner
	pins.Pin(user.User.Sid)
	defer pins.Unpin()
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: access,
		AccessMode:        windows.DENY_ACCESS,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}}, original)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	restore := sync.OnceFunc(func() {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return
		} else if err != nil {
			t.Errorf("check target before restoring DACL: %v", err)
			return
		}
		flags := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION)
		if control&windows.SE_DACL_PROTECTED != 0 {
			flags = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
		}
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, flags, nil, nil, original, nil); err != nil {
			t.Errorf("restore DACL: %v", err)
		}
	})
	t.Cleanup(restore)
	return restore
}
