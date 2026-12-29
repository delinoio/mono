// SPDX-License-Identifier: FSL-1.1-ALv2

// Package images owns the layout of the locally built base images in the
// state directory:
//
//	images/linux/      vmlinux and rootfs.ext4 (see cmds/ownsand-agent/images/linux)
//	images/macos/      disk.img, aux.img, hardware-model and image.json
//	images/windows/    disk.vhdx and image.json
//
// `ownsand-agent image build` writes a macOS or Windows image into a build
// directory next to its final directory and renames it into place only after
// the image booted and its guest helper answered, so a runtime never sees a
// partial image. A process that ends between the two renames of the install
// leaves the previous image in `<dir>.old`; Recover restores it (see the
// agent contract).
package images

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/lockfile"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// Directory names below images/ in the state directory.
const (
	LinuxDir   = "linux"
	MacOSDir   = "macos"
	WindowsDir = "windows"
)

// File names of the macOS base image. A macOS snapshot holds the same
// files (with the disk and the auxiliary storage of the sandbox) plus the
// machine identifier and, for a memory-state snapshot, vm.state.
const (
	MacOSDisk          = "disk.img"
	MacOSAuxStorage    = "aux.img"
	MacOSHardwareModel = "hardware-model"
	MacOSMachineID     = "machine-id"
)

// WindowsDisk is the file name of the Windows base image disk: a dynamic
// VHDX with a GPT layout (EFI system partition, MSR and the Windows
// partition last, so the guest can extend it).
const WindowsDisk = "disk.vhdx"

// MetadataFile describes a built image.
const MetadataFile = "image.json"

// Metadata is the content of image.json. It holds no secrets.
type Metadata struct {
	GuestOS ownsandv1.GuestOs `json:"guest_os"`
	// Source names the IPSW build version or the Windows image name and
	// edition; it never holds a path of the operator.
	Source    string    `json:"source"`
	BuiltAt   time.Time `json:"built_at"`
	DiskBytes int64     `json:"disk_bytes"`
	// MinimumCPUCount and MinimumMemoryMiB are the smallest resources that
	// the guest needs (for macOS, the restore image requirements).
	MinimumCPUCount  int32 `json:"minimum_cpu_count"`
	MinimumMemoryMiB int64 `json:"minimum_memory_mib"`
	// GuestVersion is the guest helper version installed in the image.
	GuestVersion string `json:"guest_version,omitempty"`
}

// Dir returns the image directory of a guest OS below imagesDir.
func Dir(imagesDir string, os ownsandv1.GuestOs) (string, error) {
	switch os {
	case ownsandv1.GuestOs_GUEST_OS_LINUX:
		return filepath.Join(imagesDir, LinuxDir), nil
	case ownsandv1.GuestOs_GUEST_OS_MACOS:
		return filepath.Join(imagesDir, MacOSDir), nil
	case ownsandv1.GuestOs_GUEST_OS_WINDOWS:
		return filepath.Join(imagesDir, WindowsDir), nil
	}
	return "", fmt.Errorf("images: no image directory for guest OS %v", os)
}

// ReadMetadata reads image.json of an image directory.
func ReadMetadata(dir string) (Metadata, error) {
	var m Metadata
	b, err := os.ReadFile(filepath.Join(dir, MetadataFile))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("images: parse %s: %w", MetadataFile, err)
	}
	return m, nil
}

// WriteMetadata writes image.json into an image directory.
func WriteMetadata(dir string, m Metadata) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, MetadataFile), append(b, '\n'), 0o600)
}

// BuildDir returns the build directory of an image directory.
func BuildDir(dir string) string { return dir + ".build" }

// OldDir returns the directory that holds the previous generation of an
// image directory while Install exchanges the two.
func OldDir(dir string) string { return dir + ".old" }

// InvalidDir returns the directory that Recover moves an invalid image
// directory to before it restores the backup, so nothing is deleted. Recovery
// and Install remove it, so an input must not live inside it.
func InvalidDir(dir string) string { return dir + ".invalid" }

// rename is os.Rename; tests replace it to inject a failure or an
// interruption between the two renames of Install.
var rename = os.Rename

// renameFunc has the signature of os.Rename. Install and Recover read the
// package-level rename once per call and pass it down, so a test can also
// inject a rename that only one invocation uses.
type renameFunc = func(oldpath, newpath string) error

// MacOSStorage checks that the installed disk and auxiliary storage are
// regular files at their expected names. It returns the disk's file info
// so create can also check its logical size.
func MacOSStorage(dir string) (os.FileInfo, error) {
	regularFile := func(name string) (os.FileInfo, error) {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", name)
		}
		return info, nil
	}
	disk, err := regularFile(MacOSDisk)
	if err != nil {
		return nil, err
	}
	if _, err := regularFile(MacOSAuxStorage); err != nil {
		return nil, err
	}
	return disk, nil
}

// Complete reports whether dir has metadata for guestOS and all files that
// the guest OS needs.
func Complete(dir string, guestOS ownsandv1.GuestOs) bool {
	return validateComplete(dir, guestOS) == nil
}

func readMetadataForGuestOS(dir string, guestOS ownsandv1.GuestOs) (Metadata, error) {
	// Lstat, not Stat: metadata that links to another generation (for example
	// the current one) must not count as proof that this generation is
	// complete, because the link would dangle or change meaning after the
	// directories are exchanged.
	info, err := os.Lstat(filepath.Join(dir, MetadataFile))
	if err != nil {
		return Metadata{}, err
	}
	if !info.Mode().IsRegular() {
		return Metadata{}, fmt.Errorf("%s is not a regular file", MetadataFile)
	}
	m, err := ReadMetadata(dir)
	if err != nil {
		return Metadata{}, err
	}
	if m.GuestOS != guestOS {
		return Metadata{}, fmt.Errorf("%s declares guest OS %v, want %v", MetadataFile, m.GuestOS, guestOS)
	}
	return m, nil
}

// validateComplete checks the required regular files for the guest OS.
func validateComplete(dir string, guestOS ownsandv1.GuestOs) error {
	if _, err := readMetadataForGuestOS(dir, guestOS); err != nil {
		return err
	}
	var name string
	switch guestOS {
	case ownsandv1.GuestOs_GUEST_OS_MACOS:
		if _, err := MacOSStorage(dir); err != nil {
			return err
		}
		name = MacOSHardwareModel
	case ownsandv1.GuestOs_GUEST_OS_WINDOWS:
		name = WindowsDisk
	default:
		return fmt.Errorf("%s declares guest OS %v, which has no locally built image", MetadataFile, guestOS)
	}
	// Lstat, not Stat: a symlink (for example one into the previous
	// generation) must not count as a complete required file, because Install
	// would publish it and the link would dangle after the swap.
	info, err := os.Lstat(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", name)
	}
	return nil
}

// RecoverResult is the outcome of Recover.
type RecoverResult int

const (
	// RecoverNone means that the image directory is complete and nothing
	// changed (a leftover backup stays until the next Install).
	RecoverNone RecoverResult = iota
	// RecoverNoBackup means that the image directory is missing or invalid
	// and no complete backup exists, so there is nothing to restore. The
	// build directory is never a candidate: it may be unfinished.
	RecoverNoBackup
	// RecoverRestored means that Recover renamed the backup back to the
	// image directory.
	RecoverRestored
	// RecoverDeferred means that an image lock is held, in this or another
	// process, for example an Install that is between its two renames.
	// Recover changed nothing; the holder completes or fails and a later
	// call recovers if it is still needed.
	RecoverDeferred
)

func (r RecoverResult) String() string {
	switch r {
	case RecoverNone:
		return "none"
	case RecoverNoBackup:
		return "no-backup"
	case RecoverRestored:
		return "restored"
	case RecoverDeferred:
		return "deferred"
	}
	return fmt.Sprintf("RecoverResult(%d)", int(r))
}

// Recover repairs an image directory after an interrupted Install. Install
// moves the old image to `<dir>.old` and then renames the build directory to
// dir, so a process that ended between the two renames leaves no dir and the
// only complete image in `<dir>.old`. When dir is missing or not a complete
// image for guestOS and `<dir>.old` is a complete image for guestOS, Recover
// renames the backup back to dir (an invalid dir moves to `<dir>.invalid`
// first). A complete dir takes precedence over any leftover backup, and
// Recover never touches the build directory.
//
// Recover takes the build lock, publication gate and publication lock without
// waiting when there is a backup to restore. It returns RecoverDeferred if a
// lock is busy.
func Recover(dir string, guestOS ownsandv1.GuestOs) (RecoverResult, error) {
	if res, needed := recoveryNeeded(dir, guestOS); !needed {
		return res, nil
	}
	res, err := recoverWithLocks(dir, guestOS, tryLock)
	if errors.Is(err, ErrLocked) {
		slog.Debug("image recovery deferred: an image lock is held", "dir", dir)
		return RecoverDeferred, nil
	}
	return res, err
}

func recoverWithLocks(dir string, guestOS ownsandv1.GuestOs, acquire func(string, lockfile.Mode) (*Lock, error)) (RecoverResult, error) {
	build, err := acquire(LockPath(dir), lockfile.Exclusive)
	if err != nil {
		return RecoverNone, fmt.Errorf("images: recover %s: %w", dir, err)
	}
	defer build.releaseAndLog()
	gate, err := markPublicationPending(dir, acquire)
	if err != nil {
		return RecoverNone, fmt.Errorf("images: recover %s: %w", dir, err)
	}
	defer gate.releasePublicationGate()
	publication, err := acquire(publicationLockPath(dir), lockfile.Exclusive)
	if err != nil {
		return RecoverNone, fmt.Errorf("images: recover %s: %w", dir, err)
	}
	defer publication.releaseAndLog()
	return recoverLocked(dir, guestOS, rename)
}

// ErrIncompleteBaseImage means the published directory does not hold a
// complete image for the requested guest OS.
var ErrIncompleteBaseImage = errors.New("images: incomplete base image")

// WithBaseImage validates the installed image for guestOS and keeps it stable
// until read returns. Read must finish all work that uses the base directory
// before returning. When a backup needs recovery, release shared access before
// taking the recovery locks, then select the image again.
func WithBaseImage(ctx context.Context, dir string, guestOS ownsandv1.GuestOs, read func() error) error {
	for {
		lock, err := waitForLock(ctx, func() (*Lock, error) { return trySharedPublication(dir) })
		if err != nil {
			return fmt.Errorf("images: read %s: %w", dir, err)
		}
		if validationErr := validateComplete(dir, guestOS); validationErr == nil || !Complete(OldDir(dir), guestOS) {
			defer lock.releaseAndLog()
			if err := ctx.Err(); err != nil {
				return err
			}
			if validationErr != nil {
				return fmt.Errorf("%w: %s: %w", ErrIncompleteBaseImage, dir, validationErr)
			}
			return read()
		}
		lock.releaseAndLog()
		if _, err := recoverWithLocks(dir, guestOS, func(path string, mode lockfile.Mode) (*Lock, error) {
			return waitLock(ctx, path, mode)
		}); err != nil {
			return err
		}
	}
}

// ProbeState is the outcome of ProbeBaseImage.
type ProbeState int

const (
	// ProbePresent means the installed image is complete for the guest OS. The
	// returned metadata comes from the same installed generation as the disk
	// check, because both ran under shared publication access.
	ProbePresent ProbeState = iota
	// ProbeAbsent means the probe confirmed that no complete image is
	// installed (and no complete backup could be restored), or that checking
	// or recovering the image failed for a reason other than lock contention.
	// ProbeResult.Err holds the cause.
	ProbeAbsent
	// ProbeDeferred means the probe could not sample the image: an install or
	// a recovery holds an image lock, or the context ended. The image state is
	// unknown, so a caller must keep its previous answer and probe again later;
	// it must not treat Deferred as a missing image. ProbeResult.Err holds the
	// cause (ErrLocked or the context error).
	ProbeDeferred
)

func (s ProbeState) String() string {
	switch s {
	case ProbePresent:
		return "present"
	case ProbeAbsent:
		return "absent"
	case ProbeDeferred:
		return "deferred"
	}
	return fmt.Sprintf("ProbeState(%d)", int(s))
}

// ProbeResult is the result of ProbeBaseImage.
type ProbeResult struct {
	State ProbeState
	// Metadata is valid when State is ProbePresent.
	Metadata Metadata
	// Err is the cause when State is ProbeAbsent or ProbeDeferred. For
	// ProbeAbsent it wraps ErrIncompleteBaseImage when the image is not
	// complete, so a caller can tell a confirmed missing image from a
	// failed recovery.
	Err error
}

// maxProbeAttempts bounds the recover-and-recheck loop of ProbeBaseImage. A
// loop that keeps finding a recoverable backup after a successful recovery
// means another install or recovery keeps replacing the image, so the probe defers.
const maxProbeAttempts = 4

// ProbeBaseImage samples the installed image for guestOS without waiting. It
// uses the lock order and the backup recheck of WithBaseImage: it takes shared
// publication access, checks the disk and reads the metadata under that one
// access, and when the installed image is incomplete but a complete backup
// exists, it releases shared access, takes the recovery locks, recovers the
// backup and checks again.
//
// An Install that marks the publication gate makes the probe return
// ProbeDeferred with ErrLocked while existing readers finish or the image is
// being exchanged. A recovery that holds a lock also defers. A complete
// installed image stays reportable while only the build lock is held (staging).
//
// When ctx ends the probe returns ProbeDeferred with the context error, so a
// canceled caller never sees a false missing-image result.
func ProbeBaseImage(ctx context.Context, dir string, guestOS ownsandv1.GuestOs) ProbeResult {
	return ProbeBaseImageRead(ctx, dir, guestOS, nil)
}

// ProbeBaseImageRead is ProbeBaseImage for a caller that must read more of the
// installed image than its metadata, for example the macOS hardware model.
// When the installed image is complete, read runs under the same shared
// publication access as the check, so what it reads comes from the generation
// that the check validated. Read must only read the image and return before
// the probe releases access. A read error is a confirmed failure of the
// installed image: the probe returns ProbeAbsent with the error. Read is not
// called when the image is deferred or incomplete, and may be nil.
func ProbeBaseImageRead(ctx context.Context, dir string, guestOS ownsandv1.GuestOs, read func(Metadata) error) ProbeResult {
	deferred := func(err error) ProbeResult {
		return ProbeResult{State: ProbeDeferred, Err: fmt.Errorf("images: probe %s: %w", dir, err)}
	}
	for attempt := 0; attempt < maxProbeAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return deferred(err)
		}
		lock, err := trySharedPublication(dir)
		if errors.Is(err, ErrLocked) {
			return deferred(err)
		}
		if err != nil {
			// A lock failure that coincides with a canceled ctx says nothing
			// about the image, so it must not become a confirmed absence.
			if ctxErr := ctx.Err(); ctxErr != nil {
				return deferred(ctxErr)
			}
			return ProbeResult{State: ProbeAbsent, Err: fmt.Errorf("images: probe %s: %w", dir, err)}
		}
		m, validationErr := readCompleteMetadata(dir, guestOS)
		if validationErr == nil || !Complete(OldDir(dir), guestOS) {
			var readErr error
			if validationErr == nil && read != nil {
				readErr = read(m)
			}
			lock.releaseAndLog()
			if err := ctx.Err(); err != nil {
				return deferred(err)
			}
			if validationErr != nil {
				return ProbeResult{State: ProbeAbsent, Err: fmt.Errorf("%w: %s: %w", ErrIncompleteBaseImage, dir, validationErr)}
			}
			if readErr != nil {
				return ProbeResult{State: ProbeAbsent, Err: fmt.Errorf("images: probe %s: read the installed image: %w", dir, readErr)}
			}
			return ProbeResult{State: ProbePresent, Metadata: m}
		}
		// Release shared access before recovery: recovery needs exclusive
		// publication access, which a held shared lock would block.
		lock.releaseAndLog()
		if _, err := recoverWithLocks(dir, guestOS, tryLock); err != nil {
			if errors.Is(err, ErrLocked) {
				return deferred(err)
			}
			// Same as the lock failure above: a recovery that fails while ctx
			// ended is not a confirmed failure of the image.
			if ctxErr := ctx.Err(); ctxErr != nil {
				return deferred(ctxErr)
			}
			return ProbeResult{State: ProbeAbsent, Err: err}
		}
	}
	return deferred(ErrLocked)
}

// readCompleteMetadata validates that dir is a complete image for guestOS and
// returns its metadata. The caller holds publication access.
func readCompleteMetadata(dir string, guestOS ownsandv1.GuestOs) (Metadata, error) {
	if err := validateComplete(dir, guestOS); err != nil {
		return Metadata{}, err
	}
	return readMetadataForGuestOS(dir, guestOS)
}

// recoveryNeeded reports whether a backup should be restored. A caller
// that will rename directories must recheck under exclusive publication access.
func recoveryNeeded(dir string, guestOS ownsandv1.GuestOs) (RecoverResult, bool) {
	if Complete(dir, guestOS) {
		return RecoverNone, false
	}
	if !Complete(OldDir(dir), guestOS) {
		return RecoverNoBackup, false
	}
	return RecoverNone, true
}

// recoverLocked requires the build lock and exclusive access to the publication
// gate and publication lock. It moves directories with renameFn so a caller can
// scope an injected rename to one invocation.
func recoverLocked(dir string, guestOS ownsandv1.GuestOs, renameFn renameFunc) (RecoverResult, error) {
	if res, needed := recoveryNeeded(dir, guestOS); !needed {
		return res, nil
	}
	old := OldDir(dir)
	if _, err := os.Lstat(dir); err == nil {
		// An invalid image directory: keep it for inspection and make room.
		invalid := InvalidDir(dir)
		if err := os.RemoveAll(invalid); err != nil {
			return RecoverNone, fmt.Errorf("images: recover %s: %w", dir, err)
		}
		if err := renameFn(dir, invalid); err != nil {
			return RecoverNone, fmt.Errorf("images: recover %s: move the invalid image aside: %w", dir, err)
		}
		slog.Warn("moved an invalid image directory aside before restoring the backup", "dir", dir, "invalid_dir", invalid)
	} else if !errors.Is(err, os.ErrNotExist) {
		return RecoverNone, fmt.Errorf("images: recover %s: %w", dir, err)
	}
	if err := renameFn(old, dir); err != nil {
		return RecoverNone, fmt.Errorf("images: recover %s: restore the backup: %w", dir, err)
	}
	slog.Warn("restored the previous image after an interrupted install", "dir", dir, "backup_dir", old)
	return RecoverRestored, nil
}

// Install replaces the image directory dir with the finished build
// directory for guestOS. The caller holds the build lock. Install closes the
// publication gate to new readers before it waits for exclusive publication
// access. It holds both locks while it recovers the previous image, validates
// the staged image and exchanges directories.
//
// The old image moves aside first and stays until the new image is in place,
// so at every point of the exchange one complete image exists, under dir or
// under `<dir>.old`. Install first recovers the backup, so an exchange that an
// earlier process left half done is repaired instead of deleted, and it
// removes a leftover `<dir>.old` if dir holds a complete image for guestOS
// or the backup is incomplete for guestOS. When the second rename fails,
// the old image moves back. Canceling ctx before
// the exchange leaves the current image (including any recovered backup) in
// place. Once the exchange starts, Install follows the recovery rules above
// even if ctx ends.
func Install(ctx context.Context, dir string, guestOS ownsandv1.GuestOs) error {
	return install(ctx, dir, guestOS, rename)
}

// install implements Install and moves directories with renameFn. Tests pass
// their own renameFn to scope an injected failure or pause to one call instead
// of swapping the package-level rename that another goroutine may still read.
func install(ctx context.Context, dir string, guestOS ownsandv1.GuestOs, renameFn renameFunc) error {
	gate, err := markPublicationPending(dir, func(path string, mode lockfile.Mode) (*Lock, error) {
		return waitLock(ctx, path, mode)
	})
	if err != nil {
		return fmt.Errorf("images: install %s: %w", dir, err)
	}
	defer gate.releasePublicationGate()
	lock, err := waitLock(ctx, publicationLockPath(dir), lockfile.Exclusive)
	if err != nil {
		return fmt.Errorf("images: install %s: %w", dir, err)
	}
	defer lock.releaseAndLog()
	if _, err := recoverLocked(dir, guestOS, renameFn); err != nil {
		return err
	}
	build := BuildDir(dir)
	if err := validateComplete(build, guestOS); err != nil {
		return fmt.Errorf("images: validate staged image %s: %w", build, err)
	}
	old := OldDir(dir)
	// If a complete backup remains, recoverLocked found a complete canonical
	// image for this guest OS. Otherwise the backup cannot serve this slot.
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	moved := true
	if err := renameFn(dir, old); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		moved = false
	}
	if err := renameFn(build, dir); err != nil {
		if !moved {
			return err
		}
		// Put the old image back so a failed install keeps it.
		if rerr := renameFn(old, dir); rerr != nil {
			slog.Error("restoring the old image after a failed install failed; the next recovery restores it from the backup",
				"dir", dir, "backup_dir", old, "error", rerr)
			return errors.Join(err, fmt.Errorf("images: restore the old image: %w", rerr))
		}
		return err
	}
	if err := os.RemoveAll(old); err != nil {
		slog.Warn("remove the previous image failed; the next install removes it", "backup_dir", old, "error", err)
	}
	if err := os.RemoveAll(InvalidDir(dir)); err != nil {
		slog.Warn("remove the invalid image directory failed", "invalid_dir", InvalidDir(dir), "error", err)
	}
	return nil
}
