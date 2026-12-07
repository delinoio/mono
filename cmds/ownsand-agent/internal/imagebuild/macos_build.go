// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// withMacOSBuildDir owns the staging directory through publication and cleanup.
func withMacOSBuildDir(ctx context.Context, dir string, opts Options, logger *slog.Logger, run hostRunner, mountPoints func() ([]string, error), buildImage func(build string) error) error {
	build := images.BuildDir(dir)
	// Publication removes the installed image, its backup and the invalid
	// directory that recovery leaves behind, so an explicit restore image or
	// guest helper inside any of them would be deleted by a successful build.
	replaced := []string{dir, images.OldDir(dir), images.InvalidDir(dir)}
	if err := protectStagingInputs(build, stagingInput{flag: "--ipsw", path: opts.IPSW, replaced: replaced}, stagingInput{flag: "--guest-binary", path: opts.GuestBinary, replaced: replaced}); err != nil {
		return err
	}
	if err := removeMacOSBuild(ctx, run, mountPoints, build, logger); err != nil {
		return err
	}
	if err := os.MkdirAll(build, 0o700); err != nil {
		return err
	}
	return cleanupFailedMacOSBuild(run, mountPoints, build, logger, buildImage(build))
}

// finishMacOSImage publishes the staged image. remove deletes the downloaded
// restore image (os.Remove outside tests); an empty downloadedIPSW means that
// the operator supplied the restore image, which stays untouched.
func finishMacOSImage(ctx context.Context, dir string, metadata images.Metadata, downloadedIPSW string, remove func(string) error, firstBoot func() (string, error)) error {
	// Skip the expensive first-boot VM when the build was already canceled.
	if err := ctx.Err(); err != nil {
		return err
	}
	helper, err := firstBoot()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	metadata.BuiltAt = time.Now().UTC()
	metadata.GuestVersion = helper
	if err := images.WriteMetadata(images.BuildDir(dir), metadata); err != nil {
		return err
	}
	if downloadedIPSW != "" {
		// Publishing the stage with the download inside would leave a large
		// temporary file in the installed image, so stop before the exchange.
		if err := remove(downloadedIPSW); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("imagebuild: remove the downloaded restore image %q before publication: %w", downloadedIPSW, err)
		}
	}
	return images.Install(ctx, dir, ownsandv1.GuestOs_GUEST_OS_MACOS)
}
