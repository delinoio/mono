// SPDX-License-Identifier: FSL-1.1-ALv2

package images

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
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

// publicationPauseTimeouts bound the waits of the paused-install fixture so a
// regression fails the test promptly instead of hanging until the package
// timeout.
type publicationPauseTimeouts struct {
	// Pause bounds the wait for the installer to reach the pause point.
	Pause time.Duration
	// Probe bounds the wait for the probe to return while the installer is
	// paused.
	Probe time.Duration
	// Join bounds the wait for the installer to finish after it is released.
	Join time.Duration
}

// errPausedWaitTimeout reports that the installer never reached the pause point,
// so the probe never started. errProbeWaitTimeout reports that the probe started
// and did not return while the installer was paused. Callers tell the two apart
// with errors.Is, so a pause failure cannot pass as a probe timeout.
var (
	errPausedWaitTimeout = errors.New("timed out waiting for the installer to pause between the renames")
	errProbeWaitTimeout  = errors.New("timed out waiting for the probe while the installer was paused")
)

var defaultPublicationPauseTimeouts = publicationPauseTimeouts{
	Pause: 10 * time.Second,
	Probe: 10 * time.Second,
	Join:  10 * time.Second,
}

// probeWhileInstallPaused runs Install against dir, pauses it between its two
// renames while it holds exclusive publication access, and runs probe at that
// point. It returns the probe result and the installer's result. Every wait is
// bounded by timeouts. The installer is released exactly once and joined once,
// so the caller can release the build lock afterwards when the join succeeds.
// The paused install uses its own rename callback instead of the shared hook.
// failFirstRename makes the first rename fail with that error, which models an
// early install failure before the pause point.
func probeWhileInstallPaused(ctx context.Context, dir string, timeouts publicationPauseTimeouts, failFirstRename error, probe func() ProbeResult) (ProbeResult, error, error) {
	paused := make(chan struct{})
	resume := make(chan struct{})
	var resumeOnce sync.Once
	release := func() { resumeOnce.Do(func() { close(resume) }) }
	var pauseOnce sync.Once
	var renames atomic.Int32
	// The callback belongs to this installer invocation only. It never touches
	// the package-level rename, so a timed-out join cannot race with a later
	// write of that variable while the installer is still running.
	renameFn := func(oldpath, newpath string) error {
		if renames.Add(1) == 1 && failFirstRename != nil {
			return failFirstRename
		}
		if err := os.Rename(oldpath, newpath); err != nil {
			return err
		}
		if newpath == OldDir(dir) {
			// Install holds exclusive publication access and the canonical
			// directory is absent: pause here.
			pauseOnce.Do(func() { close(paused) })
			<-resume
		}
		return nil
	}
	installed := make(chan error, 1)
	go func() { installed <- install(ctx, dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS, renameFn) }()
	// join releases the installer and waits for it at most timeouts.Join, once.
	// The deferred call only matters for returns before the normal join; it
	// never waits a second time after a timed-out join, so the helper stays
	// within its wait budget. A delayed installer keeps running with its own
	// rename callback.
	var installErr error
	joined := false
	join := func() {
		if joined {
			return
		}
		joined = true
		release()
		select {
		case installErr = <-installed:
		case <-time.After(timeouts.Join):
			installErr = errors.New("timed out waiting for the installer to finish")
		}
	}
	defer join()

	var res ProbeResult
	select {
	case <-paused:
	case err := <-installed:
		joined = true
		if err == nil {
			err = errors.New("install finished without pausing between the renames")
		}
		return res, nil, err
	case <-time.After(timeouts.Pause):
		return res, errPausedWaitTimeout, nil
	}

	probed := make(chan ProbeResult, 1)
	go func() { probed <- probe() }()
	var probeErr error
	select {
	case res = <-probed:
	case <-time.After(timeouts.Probe):
		probeErr = errProbeWaitTimeout
	}
	join()
	return res, probeErr, installErr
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

	var backupErr error
	res, probeErr, installErr := probeWhileInstallPaused(t.Context(), dir, defaultPublicationPauseTimeouts, nil, func() ProbeResult {
		res := ProbeBaseImage(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
		// Deferral must not recover the backup behind the installer.
		_, backupErr = os.Stat(OldDir(dir))
		return res
	})
	if probeErr != nil {
		t.Fatal(probeErr)
	}
	if res.State != ProbeDeferred || !errors.Is(res.Err, ErrLocked) {
		t.Errorf("probe between the renames = %v, %v; want deferred with ErrLocked", res.State, res.Err)
	}
	if backupErr != nil {
		t.Errorf("the backup moved during the probe: %v", backupErr)
	}
	if installErr != nil {
		t.Fatal(installErr)
	}
	res = ProbeBaseImage(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
	if res.State != ProbePresent || res.Metadata.Source != "generation-2" || res.Err != nil {
		t.Errorf("probe after install = %+v; want present with the replacement generation", res)
	}
}

func TestProbeWhileInstallPausedReportsEarlyInstallFailurePromptly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WindowsDir)
	writeWindowsImage(t, dir, "generation-1")
	writeWindowsImage(t, BuildDir(dir), "generation-2")
	build, err := TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer build.releaseAndLog()

	injected := errors.New("injected early rename failure")
	probed := false
	// The pause wait is far longer than the elapsed bound below, so a fixture
	// that waited for the pause would fail the elapsed check.
	timeouts := publicationPauseTimeouts{Pause: time.Minute, Probe: time.Minute, Join: time.Minute}
	start := time.Now()
	_, probeErr, installErr := probeWhileInstallPaused(t.Context(), dir, timeouts, injected, func() ProbeResult {
		probed = true
		return ProbeResult{}
	})
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Errorf("early install failure took %v to report", elapsed)
	}
	if probeErr != nil || probed {
		t.Errorf("probe ran after an early install failure: probed = %t, err = %v", probed, probeErr)
	}
	if !errors.Is(installErr, injected) {
		t.Errorf("install error = %v; want the injected rename failure", installErr)
	}
}

func TestProbeWhileInstallPausedBoundsProbeWaitAndCleansUp(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WindowsDir)
	writeWindowsImage(t, dir, "generation-1")
	writeWindowsImage(t, BuildDir(dir), "generation-2")
	build, err := TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer build.releaseAndLog()

	// The probe models a regression that waits for the installer's release.
	stuck := make(chan struct{})
	defer close(stuck)
	timeouts := publicationPauseTimeouts{Pause: 10 * time.Second, Probe: 100 * time.Millisecond, Join: 10 * time.Second}
	_, probeErr, installErr := probeWhileInstallPaused(t.Context(), dir, timeouts, nil, func() ProbeResult {
		<-stuck
		return ProbeResult{}
	})
	// The probe must have started and timed out. A pause failure returns a
	// different error and never runs the probe.
	if !errors.Is(probeErr, errProbeWaitTimeout) {
		t.Errorf("probe error = %v; want the probe wait timeout", probeErr)
	}
	// The installer was released and joined, so it completed the publication.
	if installErr != nil {
		t.Errorf("install after the probe timed out = %v; want the installer released and joined", installErr)
	}
	// generation-1 was already complete before the install, so Complete alone
	// would pass without the publication. The staged generation must be
	// canonical after the installer resumes.
	if got := Complete(dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS); !got {
		t.Error("the installer did not finish publishing after the probe timeout")
	}
	meta, err := ReadMetadata(dir)
	if err != nil {
		t.Fatalf("read the published image metadata: %v", err)
	}
	if meta.Source != "generation-2" {
		t.Errorf("canonical image source = %q; want the staged generation-2", meta.Source)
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

func TestProbeBaseImageDefersWhenContextEndsDuringFailedRecovery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), WindowsDir)
	writeWindowsImage(t, OldDir(dir), "backup")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	boom := errors.New("rename denied")
	// The rename hook cancels the probe context and fails the recovery, so the
	// failure coincides with the end of the context.
	restore := SetRename(func(string, string) error {
		cancel()
		return boom
	})
	defer restore()
	res := ProbeBaseImageRead(ctx, dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS, nil)
	if res.State != ProbeDeferred || !errors.Is(res.Err, context.Canceled) {
		t.Errorf("probe canceled during failed recovery = %v, %v; want deferred with context.Canceled", res.State, res.Err)
	}
}

func TestProbeBaseImageReadRunsUnderSharedPublicationAccess(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), WindowsDir)
	writeWindowsImage(t, dir, "generation-1")
	var exclusiveErr, sharedErr error
	var seen Metadata
	res := ProbeBaseImageRead(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS, func(m Metadata) error {
		seen = m
		// An installer needs exclusive publication access, so it must be
		// locked out while the reader still reads the image.
		writer, err := tryLock(publicationLockPath(dir), exclusiveLock)
		if err == nil {
			writer.releaseAndLog()
		}
		exclusiveErr = err
		// A probe that holds an exclusive lock also locks out the writer, so
		// the writer check alone cannot tell shared access from exclusive
		// access. A second reader can enter only while the probe holds shared
		// access.
		reader, err := tryLock(publicationLockPath(dir), sharedLock)
		if err == nil {
			reader.releaseAndLog()
		}
		sharedErr = err
		return nil
	})
	if res.State != ProbePresent || res.Err != nil || seen.Source != "generation-1" {
		t.Fatalf("probe = %+v, read saw %q; want present with generation-1", res, seen.Source)
	}
	if !errors.Is(exclusiveErr, ErrLocked) {
		t.Errorf("exclusive access during the read = %v, want ErrLocked", exclusiveErr)
	}
	if sharedErr != nil {
		t.Errorf("second reader's shared access during the read = %v, want nil", sharedErr)
	}
	// The probe released shared access when it returned.
	writer, err := tryLock(publicationLockPath(dir), exclusiveLock)
	if err != nil {
		t.Fatalf("exclusive access after the probe: %v", err)
	}
	writer.releaseAndLog()
}

func TestProbeBaseImageReadSkipsReadWhenDeferredOrIncomplete(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), WindowsDir)
	writeWindowsImage(t, dir, "generation-1")
	called := false
	read := func(Metadata) error {
		called = true
		return nil
	}
	writer, err := tryLock(publicationLockPath(dir), exclusiveLock)
	if err != nil {
		t.Fatal(err)
	}
	res := ProbeBaseImageRead(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS, read)
	writer.releaseAndLog()
	if res.State != ProbeDeferred || !errors.Is(res.Err, ErrLocked) || called {
		t.Fatalf("probe during publication = %+v, read called = %t; want deferred without a read", res, called)
	}
	missing := filepath.Join(t.TempDir(), WindowsDir)
	res = ProbeBaseImageRead(t.Context(), missing, ownsandv1.GuestOs_GUEST_OS_WINDOWS, read)
	if res.State != ProbeAbsent || !errors.Is(res.Err, ErrIncompleteBaseImage) || called {
		t.Fatalf("probe of a missing image = %+v, read called = %t; want absent without a read", res, called)
	}
}

func TestProbeBaseImageReadErrorIsAConfirmedFailure(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), WindowsDir)
	writeWindowsImage(t, dir, "generation-1")
	readErr := errors.New("read failed")
	res := ProbeBaseImageRead(t.Context(), dir, ownsandv1.GuestOs_GUEST_OS_WINDOWS, func(Metadata) error { return readErr })
	if res.State != ProbeAbsent || !errors.Is(res.Err, readErr) || errors.Is(res.Err, ErrIncompleteBaseImage) {
		t.Fatalf("probe = %+v; want absent with the read error and not an incomplete image", res)
	}
}
