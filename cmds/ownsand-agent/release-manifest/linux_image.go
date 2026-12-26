// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"compress/gzip"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/releasekeys"
)

// Sign only a purpose-built manifest of the two guest files and their source
// archive. None of the builder's files are executed in the signing job.
func runSignLinux(args []string, getenv func(string) string, logger *slog.Logger) error {
	fs := newFlagSet("sign-linux-image")
	arch := fs.String("arch", "", "guest architecture")
	dir := fs.String("artifacts", "", "directory with gzip assets and sources.tar")
	if err := parseFlags(fs, args, "arch", "artifacts"); err != nil {
		return err
	}
	image := releasekeys.LinuxImage{Format: releasekeys.LinuxImageFormat, Arch: *arch}
	for _, item := range []struct {
		name  string
		dst   *releasekeys.Asset
		limit int64
	}{
		{"vmlinux.gz", &image.Kernel, 512 << 20}, {"rootfs.ext4.gz", &image.RootFS, 2 << 30}, {"sources.tar", &image.Sources, 4 << 30},
	} {
		file, err := os.Open(filepath.Join(*dir, item.name))
		if err != nil {
			return err
		}
		defer file.Close()
		var src io.Reader = file
		if item.dst != &image.Sources {
			reader, err := gzip.NewReader(file)
			if err != nil {
				return err
			}
			defer reader.Close()
			src = reader
		}
		*item.dst, err = releasekeys.HashAsset(io.Discard, src, item.limit)
		if err != nil {
			return fmt.Errorf("read %s: %w", item.name, err)
		}
	}
	payload, err := json.Marshal(image)
	if err != nil {
		return err
	}
	keys, err := loadBuiltinKeys()
	if err != nil {
		return err
	}
	private, err := parsePrivateKey([]byte(getenv(EnvSigningKey)))
	if err != nil {
		return err
	}
	envelope, err := json.Marshal(releasekeys.SignedLinuxImage{Payload: payload, Signature: ed25519.Sign(private, payload)})
	if err != nil {
		return err
	}
	if _, err := releasekeys.VerifyLinuxImage(envelope, *arch, keys); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(*dir, "manifest.json"), envelope, 0o644, osFileOps); err != nil {
		return err
	}
	logger.Info("signed Linux guest image", "arch", *arch)
	return nil
}
