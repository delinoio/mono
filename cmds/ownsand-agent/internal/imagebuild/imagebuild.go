// SPDX-License-Identifier: FSL-1.1-ALv2

// Package imagebuild builds the macOS and Windows base images on the device
// (`ownsand-agent image build`). Delino distributes no macOS or Windows
// image: a Mac installs macOS from an Apple restore image (IPSW), and a
// Windows host applies the Windows image of an ISO file that an admin
// supplies. Each build installs the guest helper, boots the image once
// until the guest helper answers, shuts the guest down and then installs
// the image directory (see package images). A per-destination file lock (see
// ErrBuildInProgress) keeps two builds from sharing one staging directory.
//
// See docs/cmds-ownsand-agent-foundation.md#images.
package imagebuild

import (
	"cmp"
	"context"
	"debug/macho"
	"debug/pe"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// ErrUnsupported reports an image build that this host cannot run.
var ErrUnsupported = errors.New("imagebuild: not supported on this host")

// UsageError reports a missing required option or an invalid explicit helper.
type UsageError struct{ error }

func (e *UsageError) Unwrap() error { return e.error }

// Options configure a build.
type Options struct {
	// ImagesDir is images/ in the state directory.
	ImagesDir string
	GuestOS   ownsandv1.GuestOs
	// IPSW is the macOS restore image; empty downloads the latest restore
	// image that this Mac supports.
	IPSW string
	// ISO is the Windows installation ISO file (required for Windows).
	ISO string
	// Edition selects the Windows image in the ISO by its index or name;
	// empty selects the first image.
	Edition string
	// DiskGiB is the disk size of the image; zero selects the default of
	// the guest OS.
	DiskGiB int64
	// CPUCount and MemoryMiB are the resources of the build VM; zero
	// selects the default of the guest OS.
	CPUCount  int32
	MemoryMiB int64
	// GuestBinary is the guest helper executable for the guest OS; empty
	// finds it next to the agent executable, then on PATH.
	GuestBinary string
	Logger      *slog.Logger
}

// DefaultGuestOS returns the guest OS whose image this host builds: macOS on
// macOS hosts and Windows on Windows hosts.
func DefaultGuestOS() ownsandv1.GuestOs {
	switch runtime.GOOS {
	case "darwin":
		return ownsandv1.GuestOs_GUEST_OS_MACOS
	case "windows":
		return ownsandv1.GuestOs_GUEST_OS_WINDOWS
	}
	return ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED
}

// ParseGuestOS parses the --os flag value.
func ParseGuestOS(s string) (ownsandv1.GuestOs, error) {
	switch s {
	case "":
		if os := DefaultGuestOS(); os != ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED {
			return os, nil
		}
		return ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED, fmt.Errorf("%w: this host builds no local base image; Linux base images come from cmds/ownsand-agent/images/linux", ErrUnsupported)
	case "macos":
		return ownsandv1.GuestOs_GUEST_OS_MACOS, nil
	case "windows":
		return ownsandv1.GuestOs_GUEST_OS_WINDOWS, nil
	case "linux":
		return ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED, fmt.Errorf("%w: Linux base images are not built by the agent; use cmds/ownsand-agent/images/linux/build-image.sh", ErrUnsupported)
	}
	return ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED, fmt.Errorf("imagebuild: unknown guest OS %q (want macos or windows)", s)
}

// Build builds the image of opts.GuestOS and installs it.
func Build(ctx context.Context, opts Options) error {
	if opts.ImagesDir == "" {
		return errors.New("imagebuild: the images directory is required")
	}
	prepared, err := Prepare(opts)
	if err != nil {
		return err
	}
	return prepared.Build(ctx, opts.ImagesDir, opts.Logger)
}

// PreparedBuild holds the validated build options and the resolved helper.
type PreparedBuild struct {
	opts     Options
	imageDir string
	build    imageBuilder
}

type imageBuilder func(context.Context, string, Options) error

// Prepare checks the build inputs and host support before opening agent state
// or taking a lock.
// The images directory and logger are supplied when the prepared build runs.
func Prepare(opts Options) (*PreparedBuild, error) {
	if err := ValidateResources(opts.DiskGiB, int64(opts.CPUCount), opts.MemoryMiB); err != nil {
		return nil, err
	}
	imageDir, err := images.Dir("", opts.GuestOS)
	if err != nil {
		return nil, err
	}
	var selectBuilder func() (imageBuilder, error)
	switch opts.GuestOS {
	case ownsandv1.GuestOs_GUEST_OS_MACOS:
		opts.GuestBinary, err = guestBinary(opts.GuestBinary, "ownsand-guest", checkDarwinARM64)
		selectBuilder = macOSBuilder
	case ownsandv1.GuestOs_GUEST_OS_WINDOWS:
		if opts.ISO == "" {
			return nil, &UsageError{errors.New("imagebuild: a Windows image build needs --iso <path to a Windows ISO>")}
		}
		opts.GuestBinary, err = guestBinary(opts.GuestBinary, "ownsand-guest.exe", checkWindowsAMD64)
		selectBuilder = windowsBuilder
	default:
		return nil, fmt.Errorf("%w: guest OS %v", ErrUnsupported, opts.GuestOS)
	}
	if err != nil {
		return nil, err
	}
	build, err := selectBuilder()
	if err != nil {
		return nil, err
	}
	return &PreparedBuild{opts: opts, imageDir: imageDir, build: build}, nil
}

// Build takes the destination lock and runs the prepared build. An already
// canceled build returns the context error before it opens the images
// directory, so the staging directory of an earlier failed build stays for
// inspection.
func (p *PreparedBuild) Build(ctx context.Context, imagesDir string, logger *slog.Logger) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if imagesDir == "" {
		return errors.New("imagebuild: the images directory is required")
	}
	if logger == nil {
		logger = slog.Default()
	}
	opts := p.opts
	opts.ImagesDir = imagesDir
	opts.Logger = logger
	dir := filepath.Join(imagesDir, p.imageDir)
	return withBuildLock(dir, logger, func() error { return p.build(ctx, dir, opts) })
}

// withBuildLock runs build while this process holds the exclusive build lock
// of the image directory dir. The lock covers the whole build: the removal
// of a stale staging directory, the install and the cleanup. A second build
// of the same destination, in this or another process, fails at once with
// *BuildInProgressError and leaves the staging directory untouched; builds of
// other destinations do not contend.
func withBuildLock(dir string, logger *slog.Logger, build func() error) (err error) {
	lock, err := acquireBuildLock(dir, logger)
	if err != nil {
		return err
	}
	defer func() {
		if rerr := lock.release(); rerr != nil {
			logger.Warn("release the image build lock failed", "lock_path", buildLockPath(dir), "error", rerr)
		}
	}()
	return build()
}

// guestBinary finds the guest helper for the guest OS and checks that it is
// an executable of the guest platform.
func guestBinary(path, name string, check func(string) error) (string, error) {
	explicit := path != ""
	if path == "" {
		if exe, err := os.Executable(); err == nil {
			candidate := filepath.Join(filepath.Dir(exe), name)
			if st, err := os.Stat(candidate); err == nil && st.Mode().IsRegular() {
				path = candidate
			}
		}
	}
	if path == "" {
		if p, err := exec.LookPath(name); err == nil {
			path = p
		}
	}
	if path == "" {
		return "", fmt.Errorf("imagebuild: the guest helper %s was not found next to the agent or on PATH; pass --guest-binary", name)
	}
	if err := check(path); err != nil {
		if _, readFailure := errors.AsType[*os.PathError](err); explicit && !readFailure {
			return "", &UsageError{err}
		}
		return "", err
	}
	return path, nil
}

// executableReader keeps filesystem errors that the format parsers may
// include as text. EOF from a truncated executable is a format error.
type executableReader struct {
	*os.File
	readErr error
}

func (r *executableReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := r.File.ReadAt(p, off)
	if err != nil && err != io.EOF && r.readErr == nil {
		r.readErr = err
	}
	return n, err
}

func openGuestExecutable(path string) (*os.File, error) {
	file, err := openExecutableFile(path)
	if err != nil {
		return nil, err
	}
	// Check the opened descriptor, including when the path is a symlink.
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		file.Close()
		if info.IsDir() {
			// Preserve the filesystem error for a directory used as a helper.
			return nil, &os.PathError{Op: "read", Path: path, Err: syscall.EISDIR}
		}
		return nil, errors.New("a regular executable file is required")
	}
	return file, nil
}

func readExecutable[T any](path, platform string, parse func(io.ReaderAt) (T, error)) (T, error) {
	var executable T
	file, err := openGuestExecutable(path)
	if err == nil {
		defer file.Close()
		reader := &executableReader{File: file}
		executable, err = parse(reader)
		if reader.readErr != nil {
			err = reader.readErr
		}
	}
	if err != nil {
		return executable, fmt.Errorf("imagebuild: the guest helper %s is not a %s executable: %w", path, platform, err)
	}
	return executable, nil
}

// readDarwinARM64 opens thin Mach-O files and selects arm64 from FAT_MAGIC
// universal files. The caller checks the selected file's CPU and type.
func readDarwinARM64(r io.ReaderAt) (*macho.File, error) {
	var magic [4]byte
	if _, err := r.ReadAt(magic[:], 0); err != nil || binary.BigEndian.Uint32(magic[:]) != macho.MagicFat {
		return macho.NewFile(r)
	}

	fat, err := macho.NewFatFile(r)
	if err != nil {
		return nil, err
	}

	// NewFatFile parses slices within their declared ranges. Check that the
	// ranges also fit the container and that each entry names its own slice.
	slices.SortFunc(fat.Arches, func(a, b macho.FatArch) int {
		return cmp.Compare(a.Offset, b.Offset)
	})
	previousEnd := 8 + 20*int64(len(fat.Arches)) // fat_header and fat_arch entries
	var arm64 *macho.File
	for _, arch := range fat.Arches {
		start := int64(arch.Offset)
		end := start + int64(arch.Size)
		if start < previousEnd || arch.Align >= 32 || start%(1<<arch.Align) != 0 {
			return nil, fmt.Errorf("invalid offset or alignment for universal Mach-O slice at %#x", start)
		}
		var lastByte [1]byte
		if _, err := r.ReadAt(lastByte[:], end-1); err != nil {
			return nil, fmt.Errorf("read end of universal Mach-O slice at %#x: %w", start, err)
		}
		if arch.Cpu != arch.File.Cpu || arch.SubCpu != arch.File.SubCpu {
			return nil, fmt.Errorf("universal Mach-O entry for %v does not match its embedded Mach-O header", arch.Cpu)
		}
		if arch.Cpu == macho.CpuArm64 {
			arm64 = arch.File
		}
		previousEnd = end
	}
	if arm64 == nil {
		return nil, errors.New("universal Mach-O has no arm64 slice; macOS guests need arm64 (GOOS=darwin GOARCH=arm64)")
	}
	return arm64, nil
}

func checkDarwinARM64(path string) error {
	f, err := readExecutable(path, "macOS", readDarwinARM64)
	if err != nil {
		return err
	}
	if f.Cpu != macho.CpuArm64 {
		return fmt.Errorf("imagebuild: the guest helper %s is built for %v; macOS guests need arm64 (GOOS=darwin GOARCH=arm64)", path, f.Cpu)
	}
	// A relocatable object, a dynamic library or a core file of the right CPU
	// cannot run as the guest helper, so the file type must be MH_EXECUTE.
	if f.Type != macho.TypeExec {
		return fmt.Errorf("imagebuild: the guest helper %s is a Mach-O file of type %v, not an executable (MH_EXECUTE); build it with go build for GOOS=darwin GOARCH=arm64", path, f.Type)
	}
	return nil
}

// PE/COFF file header characteristics bits. debug/pe exports no constants for
// them.
const (
	imageFileExecutableImage = 0x0002
	imageFileDLL             = 0x2000
)

func checkWindowsAMD64(path string) error {
	f, err := readExecutable(path, "Windows", pe.NewFile)
	if err != nil {
		return err
	}
	if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
		return fmt.Errorf("imagebuild: the guest helper %s is not an amd64 executable; Windows guests need GOOS=windows GOARCH=amd64", path)
	}
	// A COFF object file (no IMAGE_FILE_EXECUTABLE_IMAGE flag and no optional
	// header) or a DLL of the right machine cannot run as the guest helper.
	if f.Characteristics&imageFileExecutableImage == 0 || f.OptionalHeader == nil {
		return fmt.Errorf("imagebuild: the guest helper %s is a COFF file that is not an executable image (no IMAGE_FILE_EXECUTABLE_IMAGE flag or no optional header); build it with go build for GOOS=windows GOARCH=amd64", path)
	}
	if f.Characteristics&imageFileDLL != 0 {
		return fmt.Errorf("imagebuild: the guest helper %s is a DLL, not an executable; build it with go build for GOOS=windows GOARCH=amd64", path)
	}
	// debug/pe selects the optional header format from its magic alone and
	// does not compare it with the machine. An amd64 image needs PE32+:
	// Windows cannot run one with a PE32 optional header.
	if _, ok := f.OptionalHeader.(*pe.OptionalHeader64); !ok {
		return fmt.Errorf("imagebuild: the guest helper %s has a PE32 optional header, but amd64 executables need PE32+; build it with go build for GOOS=windows GOARCH=amd64", path)
	}
	return nil
}
