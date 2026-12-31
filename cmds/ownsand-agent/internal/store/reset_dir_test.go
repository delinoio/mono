// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ResetDir needs no healthy layout: it deletes an identity and a regular
// file at images, which Open rejects, and keeps the directory itself.
func TestResetDirDeletesDamagedLayout(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	dir := t.TempDir()
	for _, name := range []string{IdentityFile, ImagesDir} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("Open accepted a regular file at images")
	}
	if err := ResetDir(dir); err != nil {
		t.Fatalf("ResetDir: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != EnrollmentLockFile {
		t.Fatalf("entries %v, error %v", entries, err)
	}
	if err := ResetDir(dir); err != nil {
		t.Fatalf("second ResetDir: %v", err)
	}
}

func TestResetDirBeforeWipeHoldsLockAndPreservesStateOnFailure(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	dir := t.TempDir()
	record := filepath.Join(dir, VMsDir, "sb1", "launch.json")
	if err := os.MkdirAll(filepath.Dir(record), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, []byte("record"), 0o600); err != nil {
		t.Fatal(err)
	}
	stopErr := errors.New("VM exit unconfirmed")
	err := ResetDirBeforeWipe(dir, func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		if err := ResetDirContext(ctx, dir); !errors.Is(err, ErrEnrollmentBusy) {
			t.Fatalf("another reset acquired the enrollment lock: %v", err)
		}
		return stopErr
	})
	if !errors.Is(err, stopErr) {
		t.Fatalf("reset error %v, want %v", err, stopErr)
	}
	if data, err := os.ReadFile(record); err != nil || string(data) != "record" {
		t.Fatalf("launch record after failure: %q, %v", data, err)
	}
	if err := ResetDirBeforeWipe(dir, func() error {
		if _, err := os.Stat(record); err != nil {
			t.Fatalf("launch record missing before retry wipe: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("launch record after retry: %v", err)
	}
}

func TestResetDirKeepsHeldLockAndStateUntilRetry(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	dir := t.TempDir()
	unlock := lockEnrollment(t, openStore(t, dir))
	defer unlock()
	lockPath := filepath.Join(dir, EnrollmentLockFile)
	before, err := os.Stat(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{IdentityFile, AgentFile} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("state"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := ResetDirContext(ctx, dir); !errors.Is(err, ErrEnrollmentBusy) {
		t.Fatalf("reset while enrollment holds the lock: %v, want ErrEnrollmentBusy", err)
	}
	for _, name := range []string{IdentityFile, AgentFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("busy reset changed %s: %v", name, err)
		}
	}
	unlock()
	if err := ResetDir(dir); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(lockPath)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("reset changed the enrollment lock: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != EnrollmentLockFile {
		t.Fatalf("entries %v, error %v", entries, err)
	}
}

func TestResetDirKeepsStateAfterDeadline(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	dir := t.TempDir()
	lockEnrollment(t, openStore(t, dir))()
	lockPath := filepath.Join(dir, EnrollmentLockFile)
	before, err := os.Stat(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{IdentityFile, AgentFile} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if err := ResetDirContext(ctx, dir); !errors.Is(err, ErrEnrollmentBusy) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expired reset = %v, want ErrEnrollmentBusy and DeadlineExceeded", err)
	}
	for _, name := range []string{IdentityFile, AgentFile} {
		if data, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(data) != name {
			t.Fatalf("expired reset changed %s: contents %q, error %v", name, data, err)
		}
	}
	after, err := os.Stat(lockPath)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("expired reset changed the enrollment lock: %v", err)
	}
	if err := ResetDirContext(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{IdentityFile, AgentFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("live reset did not delete %s: %v", name, err)
		}
	}
	after, err = os.Stat(lockPath)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("live reset changed the enrollment lock: %v", err)
	}
}

func TestResetDirHandlesEnrollmentLockCasing(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	dir := t.TempDir()
	path := filepath.Join(dir, strings.ToUpper(EnrollmentLockFile))
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, EnrollmentLockFile))
	caseSensitive := errors.Is(err, os.ErrNotExist)
	if err != nil && !caseSensitive {
		t.Fatal(err)
	}
	if err := ResetDir(dir); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries %v, error %v", entries, err)
	}
	wantName := filepath.Base(path)
	if caseSensitive {
		wantName = EnrollmentLockFile
	}
	if got := entries[0].Name(); got != wantName {
		t.Fatalf("retained lock %q, want %q", got, wantName)
	}
}

func TestResetDirRejectsMalformedEnrollmentLock(t *testing.T) {
	t.Parallel()
	requireTrustedProcess(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, EnrollmentLockFile), 0o700); err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(dir, IdentityFile)
	if err := os.WriteFile(identity, []byte("identity"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := ResetDir(dir)
	if err == nil {
		t.Fatal("reset accepted a directory as the enrollment lock")
	}
	// Any error would satisfy a bare nil check, including the rejection of a
	// state root that the process may not own. Only the lock open reports the
	// malformed lock, and acquireEnrollmentLock wraps it with this prefix.
	if !strings.Contains(err.Error(), "store: open enrollment lock") {
		t.Fatalf("reset error = %v, want the enrollment lock rejection", err)
	}
	var rejection *StatePathError
	if errors.As(err, &rejection) && rejection.Reason != StatePathNotRegularFile {
		t.Fatalf("reset rejected the lock as %q, want %q", rejection.Reason, StatePathNotRegularFile)
	}
	if data, err := os.ReadFile(identity); err != nil || string(data) != "identity" {
		t.Fatalf("reset changed the identity: contents %q, error %v", data, err)
	}
}

// An absent directory counts as empty and stays absent.
func TestResetDirAbsentDirectoryIsEmpty(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "absent")
	if err := ResetDir(dir); err != nil {
		t.Fatalf("ResetDir: %v", err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("ResetDir created the directory: %v", err)
	}
}

// An empty path and a path that is a regular file are invalid.
func TestResetDirRejectsInvalidDirectory(t *testing.T) {
	t.Parallel()
	if err := ResetDir(""); err == nil {
		t.Error("ResetDir accepted an empty path")
	}
	file := filepath.Join(t.TempDir(), "state")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ResetDir(file); err == nil {
		t.Error("ResetDir accepted a regular file")
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("ResetDir changed the file: %v", err)
	}
}

// A failed deletion is reported, and the other entries are still deleted.
func TestResetDirReportsFailedDeletionAndContinues(t *testing.T) { //nolint:paralleltest // Not parallel: replaces removeAll.
	requireTrustedProcess(t)
	dir := t.TempDir()
	stuck := filepath.Join(dir, "a-stuck")
	if err := os.Mkdir(stuck, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stuck, "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The removal of a tree makes its read-only directories writable, so a
	// read-only directory no longer makes the removal fail; a seam does.
	orig := removeAll
	t.Cleanup(func() { removeAll = orig })
	removeAll = func(path string) error {
		// Reset deletes under the resolved state root, which can differ
		// from t.TempDir() (for example /var is a symlink on macOS), so
		// match the entry by name.
		if filepath.Base(path) == filepath.Base(stuck) {
			return errors.New("stuck entry")
		}
		return orig(path)
	}
	for _, name := range []string{IdentityFile, ImagesDir} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := ResetDir(dir); err == nil {
		t.Fatal("ResetDir did not report the entry that it could not delete")
	}
	for _, name := range []string{IdentityFile, ImagesDir} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s still exists: %v", name, err)
		}
	}
}
