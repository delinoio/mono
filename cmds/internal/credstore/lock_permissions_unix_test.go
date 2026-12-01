// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package credstore

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestLockPermissionsAcrossProcesses(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	run := func(action string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperCredentialMutation$")
		cmd.Env = append(os.Environ(), envHelperDir+"="+s.Dir, "CREDSTORE_TEST_MUTATION="+action)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", action, err, out)
		}
	}
	lockPath := filepath.Join(s.Dir, LockFileName)
	run("save")
	original := requireFileMode(t, lockPath, 0o600)
	requireFileMode(t, s.Path(), 0o600)
	run("rotate")
	credentials, err := s.Load()
	if err != nil || credentials.RefreshToken != "r1" {
		t.Fatal("refresh did not publish the rotated token")
	}
	run("save")
	requireFileMode(t, s.Path(), 0o600)
	run("delete")
	if _, err := s.Load(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Load after Delete: %v", err)
	}
	if !os.SameFile(original, requireFileMode(t, lockPath, 0o600)) {
		t.Fatal("credential mutations replaced the persistent lock")
	}
}

func TestConcurrentFirstSaveUnderOwnerMaskingUmask(t *testing.T) {
	root := t.TempDir()
	existing := filepath.Join(root, "existing")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(existing, "missing")
	s := Store{Dir: filepath.Join(parent, "store")}

	const contenders = 6
	var commands [contenders]*exec.Cmd
	var output [contenders]bytes.Buffer
	for i := range commands {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperCredentialMutation$")
		cmd.Env = append(os.Environ(), envHelperDir+"="+s.Dir, "CREDSTORE_TEST_MUTATION=save")
		cmd.Stdout, cmd.Stderr = &output[i], &output[i]
		if err := cmd.Start(); err != nil {
			t.Errorf("start save %d: %v", i, err)
			break
		}
		commands[i] = cmd
	}
	for i, cmd := range commands {
		if cmd != nil {
			if err := cmd.Wait(); err != nil {
				t.Errorf("save %d: %v\n%s", i, err, &output[i])
			}
		}
	}
	if t.Failed() {
		return
	}

	requireFileMode(t, existing, os.ModeDir|0o755)
	requireFileMode(t, parent, os.ModeDir|0o700)
	requireFileMode(t, s.Dir, os.ModeDir|0o700)
	requireFileMode(t, s.Path(), 0o600)
	requireFileMode(t, filepath.Join(s.Dir, LockFileName), 0o600)
	c, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.SessionID != "s" || c.RefreshToken != "r0" {
		t.Fatal("concurrent saves did not publish complete credentials")
	}
	for dir, wantEntries := range map[string]int{existing: 1, parent: 1, s.Dir: 2} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != wantEntries {
			t.Errorf("%s contains %d entries, want %d", dir, len(entries), wantEntries)
		}
	}
}

func TestHelperCredentialMutation(t *testing.T) {
	action := os.Getenv("CREDSTORE_TEST_MUTATION")
	if action == "" {
		t.Skip("helper process only")
	}
	s := Store{Dir: os.Getenv(envHelperDir)}
	if s.Dir == "" {
		t.Fatal("missing store directory")
	}
	defer syscall.Umask(syscall.Umask(0o022))
	var err error
	switch action {
	case "save":
		syscall.Umask(0o200)
		err = s.Save(&Credentials{SessionID: "s", RefreshToken: "r0"})
	case "rotate":
		err = s.SaveIfCurrent("s", "r0", &Credentials{SessionID: "s", RefreshToken: "r1"})
	case "delete":
		err = s.Delete()
	default:
		t.Fatalf("unknown mutation %q", action)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestRepairLockPreservesInodeAndExclusion(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := s.Save(&Credentials{RefreshToken: "r"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Dir, LockFileName)
	original := requireFileMode(t, path, 0o600)
	release := startLockHelper(t, s.Dir, false)
	for _, mode := range []os.FileMode{0o000, 0o400} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		f, err := openLockFile(path)
		if err != nil {
			t.Fatal(err)
		}
		ok, err := tryLockFile(f)
		_ = f.Close()
		if err != nil || ok {
			t.Fatalf("tryLockFile during repair at mode %04o: acquired=%v, err=%v", mode, ok, err)
		}
		if !os.SameFile(original, requireFileMode(t, path, 0o600)) {
			t.Fatal("permission repair replaced the lock")
		}
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if !contenderAcquires(t, s.Dir) {
		t.Fatal("lock remained held after helper release")
	}
}

func TestLockRejectsSymlink(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	target := filepath.Join(s.Dir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(s.Dir, LockFileName)); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(&Credentials{RefreshToken: "r"}); !errors.Is(err, syscall.ELOOP) {
		t.Fatalf("Save with a symlink as the lock: %v", err)
	}
	requireFileMode(t, target, 0o400)
}

func requireFileMode(t *testing.T, path string, mode os.FileMode) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode(); got != mode {
		t.Fatalf("%s mode = %v, want %v", filepath.Base(path), got, mode)
	}
	return info
}
