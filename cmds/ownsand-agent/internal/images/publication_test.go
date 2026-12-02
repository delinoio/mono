// SPDX-License-Identifier: FSL-1.1-ALv2

package images

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestPublicationLockBlocksNewReadersUntilRelease(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WindowsDir)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteMetadata(dir, Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_WINDOWS}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, WindowsDisk), []byte("A"), 0o600); err != nil {
		t.Fatal(err)
	}
	writer, err := tryLock(publicationLockPath(dir), exclusiveLock)
	if err != nil {
		t.Fatal(err)
	}
	called := false
	read := func() error {
		called = true
		return nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := WithBaseImage(ctx, dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS, read); !errors.Is(err, context.DeadlineExceeded) || called {
		t.Errorf("read during publication = %v, called = %t", err, called)
	}
	if err := writer.Release(); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	if err := WithBaseImage(ctx, dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS, read); err != nil || !called {
		t.Fatalf("read after publication = %v, called = %t", err, called)
	}
}

func TestRecoverDefersWhilePublicationHasReaders(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WindowsDir)
	old := OldDir(dir)
	if err := os.Mkdir(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteMetadata(old, Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_WINDOWS}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, WindowsDisk), []byte("A"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := tryLock(publicationLockPath(dir), sharedLock)
	if err != nil {
		t.Fatal(err)
	}
	second, err := tryLock(publicationLockPath(dir), sharedLock)
	if err != nil {
		_ = reader.Release()
		t.Fatal(err)
	}
	if res, err := Recover(dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS); res != RecoverDeferred || err != nil {
		t.Errorf("Recover with two readers = %v, %v", res, err)
	}
	if err := errors.Join(second.Release(), reader.Release()); err != nil {
		t.Fatal(err)
	}
	if res, err := Recover(dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS); res != RecoverRestored || err != nil {
		t.Fatalf("Recover after both readers release = %v, %v", res, err)
	}
}

// writeWindowsImage writes a complete Windows image into dir with a source
// that identifies its generation.
func writeWindowsImage(t *testing.T, dir, source string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteMetadata(dir, Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_WINDOWS, Source: source}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, WindowsDisk), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestProbeBaseImageDefersWhileInstallHoldsPublicationBetweenRenames(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WindowsDir)
	writeWindowsImage(t, dir, "generation-1")
	writeWindowsImage(t, BuildDir(dir), "generation-2")
	build, err := TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer build.releaseAndLog()

	paused := make(chan struct{})
	resume := make(chan struct{})
	restore := SetRename(func(oldpath, newpath string) error {
		if err := os.Rename(oldpath, newpath); err != nil {
			return err
		}
		if newpath == OldDir(dir) {
			// Install holds exclusive publication access and the canonical
			// directory is absent: pause here.
			close(paused)
			<-resume
		}
		return nil
	})
	defer restore()
	installed := make(chan error, 1)
	go func() { installed <- Install(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS) }()
	<-paused

	res := ProbeBaseImage(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	if res.State != ProbeDeferred || !errors.Is(res.Err, ErrLocked) {
		t.Errorf("probe between the renames = %v, %v; want deferred with ErrLocked", res.State, res.Err)
	}
	// Deferral must not recover the backup behind the installer.
	if _, err := os.Stat(OldDir(dir)); err != nil {
		t.Errorf("the backup moved during the probe: %v", err)
	}
	close(resume)
	if err := <-installed; err != nil {
		t.Fatal(err)
	}
	res = ProbeBaseImage(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	if res.State != ProbePresent || res.Metadata.Source != "generation-2" || res.Err != nil {
		t.Errorf("probe after install = %+v; want present with the replacement generation", res)
	}
}

func TestProbeBaseImageStagingKeepsInstalledImageReportable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WindowsDir)
	writeWindowsImage(t, dir, "installed")
	build, err := TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer build.releaseAndLog()
	res := ProbeBaseImage(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	if res.State != ProbePresent || res.Metadata.Source != "installed" {
		t.Errorf("probe while only the build lock is held = %+v", res)
	}
}

func TestProbeBaseImageRecoversInterruptedInstall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WindowsDir)
	writeWindowsImage(t, OldDir(dir), "backup")
	res := ProbeBaseImage(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	if res.State != ProbePresent || res.Metadata.Source != "backup" {
		t.Fatalf("probe with only a complete backup = %+v; want present from the restored backup", res)
	}
	if !Complete(dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS) {
		t.Error("the probe did not restore the backup")
	}
}

func TestProbeBaseImageDefersWhileBuildLockBlocksRecovery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WindowsDir)
	writeWindowsImage(t, OldDir(dir), "backup")
	build, err := TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer build.releaseAndLog()
	res := ProbeBaseImage(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	if res.State != ProbeDeferred || !errors.Is(res.Err, ErrLocked) {
		t.Errorf("probe with a backup and a busy build lock = %v, %v; want deferred with ErrLocked", res.State, res.Err)
	}
}

func TestProbeBaseImageReportsConfirmedFailures(t *testing.T) {
	guest := ownsandv1.GuestOs_GUEST_OS_WINDOWS
	t.Run("missing image", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), WindowsDir)
		res := ProbeBaseImage(t.Context(), dir, guest)
		if res.State != ProbeAbsent || !errors.Is(res.Err, ErrIncompleteBaseImage) {
			t.Errorf("missing image = %v, %v", res.State, res.Err)
		}
	})
	t.Run("missing disk", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), WindowsDir)
		writeWindowsImage(t, dir, "x")
		if err := os.Remove(filepath.Join(dir, WindowsDisk)); err != nil {
			t.Fatal(err)
		}
		res := ProbeBaseImage(t.Context(), dir, guest)
		if res.State != ProbeAbsent || !errors.Is(res.Err, os.ErrNotExist) {
			t.Errorf("missing disk = %v, %v", res.State, res.Err)
		}
	})
	t.Run("invalid metadata", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), WindowsDir)
		writeWindowsImage(t, dir, "x")
		if err := os.WriteFile(filepath.Join(dir, MetadataFile), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		res := ProbeBaseImage(t.Context(), dir, guest)
		if res.State != ProbeAbsent || res.Err == nil || !errors.Is(res.Err, ErrIncompleteBaseImage) {
			t.Errorf("invalid metadata = %v, %v", res.State, res.Err)
		}
	})
	t.Run("wrong guest OS", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), WindowsDir)
		writeWindowsImage(t, dir, "x")
		if err := WriteMetadata(dir, Metadata{GuestOS: ownsandv1.GuestOs_GUEST_OS_MACOS}); err != nil {
			t.Fatal(err)
		}
		if res := ProbeBaseImage(t.Context(), dir, guest); res.State != ProbeAbsent {
			t.Errorf("wrong guest OS = %v, %v", res.State, res.Err)
		}
	})
}

func TestProbeBaseImageCancellationNeverReportsMissingImage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WindowsDir)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res := ProbeBaseImage(ctx, dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	if res.State != ProbeDeferred || !errors.Is(res.Err, context.Canceled) {
		t.Errorf("canceled probe = %v, %v; want deferred with context.Canceled", res.State, res.Err)
	}
}

func TestProbeBaseImageReportsRecoveryFailureCause(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WindowsDir)
	writeWindowsImage(t, OldDir(dir), "backup")
	boom := errors.New("rename denied")
	restore := SetRename(func(string, string) error { return boom })
	defer restore()
	res := ProbeBaseImage(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	if res.State != ProbeAbsent || !errors.Is(res.Err, boom) {
		t.Errorf("probe with failing recovery = %v, %v; want absent keeping the cause", res.State, res.Err)
	}
}
