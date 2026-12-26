// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/imagebuild"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/linuximage"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

type imageBuildFlags struct {
	os          string
	ipsw        string
	iso         string
	edition     string
	diskGiB     int64
	cpus        int
	memoryMiB   int64
	guestBinary string
}

// validateImageResources checks --disk-gib, --cpus and --memory-mib before the
// build creates any state, so that a value that would overflow the conversion
// to bytes or to a 32-bit vCPU count is a usage error and never wraps into a
// smaller image or VM. It returns the vCPU count for the build options.
func validateImageResources(f imageBuildFlags) (int32, error) {
	if err := imagebuild.ValidateResources(f.diskGiB, int64(f.cpus), f.memoryMiB); err != nil {
		return 0, err
	}
	return int32(f.cpus), nil
}

// buildOSName is the product name of a guest OS that `image build` can build.
func buildOSName(guestOS ownsandv1.GuestOs) string {
	switch guestOS {
	case ownsandv1.GuestOs_GUEST_OS_MACOS:
		return "macOS"
	case ownsandv1.GuestOs_GUEST_OS_WINDOWS:
		return "Windows"
	default:
		return guestOS.String()
	}
}

// imageBuild runs `ownsand-agent image build`. The running agent sees the
// new image at its next capability report.
func imageBuild(cfg config.Config, f imageBuildFlags, stdout, stderr io.Writer, c colors) int {
	guestOS, err := imagebuild.ParseGuestOS(f.os)
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitUsage
	}
	cpus, err := validateImageResources(f)
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitUsage
	}
	prepared, err := imagebuild.Prepare(imagebuild.Options{
		GuestOS:     guestOS,
		IPSW:        f.ipsw,
		ISO:         f.iso,
		Edition:     f.edition,
		DiskGiB:     f.diskGiB,
		CPUCount:    cpus,
		MemoryMiB:   f.memoryMiB,
		GuestBinary: f.guestBinary,
	})
	if err != nil {
		fmt.Fprintln(stderr, c.bad("image build failed:"), err)
		if _, ok := errors.AsType[*imagebuild.UsageError](err); ok || errors.Is(err, imagebuild.ErrUnsupported) {
			return exitUsage
		}
		return exitError
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	st, err := store.OpenForRead(cfg.StateDir)
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitError
	}
	unlock, err := st.LockImageBuild(ctx)
	if err != nil {
		fmt.Fprintln(stderr, c.bad("image build failed:"), err)
		return exitError
	}
	defer unlock()
	st, err = store.Open(st.Dir())
	if err != nil {
		fmt.Fprintln(stderr, "ownsand-agent:", err)
		return exitError
	}
	err = prepared.Build(ctx, st.Path(store.ImagesDir), newLogger(cfg))
	if err != nil {
		fmt.Fprintln(stderr, c.bad("image build failed:"), err)
		if errors.Is(err, imagebuild.ErrUnsupported) {
			return exitUsage
		}
		return exitError
	}
	fmt.Fprintln(stdout, c.ok("Built"), "the", buildOSName(guestOS), "base image")
	return exitOK
}

func installLinuxImage(cfg config.Config, stdout, stderr io.Writer, c colors) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := linuximage.Ensure(ctx, cfg, newLogger(cfg)); err != nil {
		fmt.Fprintln(stderr, c.bad("Linux image install failed:"), err)
		return exitError
	}
	if _, err := fmt.Fprintln(stdout, c.ok("Linux base image ready")); err != nil {
		fmt.Fprintln(stderr, "ownsand-agent: write image status:", err)
		return exitError
	}
	return exitOK
}
