// SPDX-License-Identifier: FSL-1.1-ALv2

// Package linuximage installs a signed guest kernel and root file system as
// one generation. A device with a local image does not need the release site.
package linuximage

import (
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/releasekeys"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

const (
	origin      = "https://releases.delino.io/ownsand-agent/images/linux/v1/"
	maxManifest = 16 << 10
	kernelName  = "vmlinux"
	rootName    = "rootfs.ext4"
)

type installer struct {
	prefix         string
	keys           []ed25519.PublicKey
	client         *http.Client
	expectedDevice *string
}

func newInstaller(keys []ed25519.PublicKey) installer {
	return installer{prefix: origin + runtime.GOARCH + "/", keys: keys, client: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func present(path string) bool {
	// Match the VM runtimes when reading an operator-provided image.
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

// Ready is a cheap check for the currently configured files. An operator
// can supply local paths independently of the release workflow.
func Ready(cfg config.Config) bool {
	st, err := store.OpenForRead(cfg.StateDir)
	if err != nil {
		return false
	}
	kernel, root := cfg.LinuxKernel, cfg.LinuxRootfs
	if kernel == "" {
		kernel = st.Path(store.ImagesDir, images.LinuxDir, kernelName)
	}
	if root == "" {
		root = st.Path(store.ImagesDir, images.LinuxDir, rootName)
	}
	return present(kernel) && present(root)
}

// Ensure installs the Linux image for a local administrator.
func Ensure(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	return ensure(ctx, cfg, logger, nil)
}

// EnsureForDevice rechecks the local service authorization under the
// enrollment lock. A request authorized before removal cannot install an
// image after removal or a replacement enrollment.
func EnsureForDevice(ctx context.Context, cfg config.Config, logger *slog.Logger, deviceID string) error {
	return ensure(ctx, cfg, logger, &deviceID)
}

func ensure(ctx context.Context, cfg config.Config, logger *slog.Logger, expectedDevice *string) error {
	keys, err := releasekeys.PublicKeys()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	log := logger.With("arch", runtime.GOARCH)
	i := newInstaller(keys)
	i.expectedDevice = expectedDevice
	if err := i.install(ctx, cfg, log); err != nil {
		log.Error("Linux image installation failed", "error", err)
		return err
	}
	return nil
}

func (i installer) install(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	st, err := store.OpenForRead(cfg.StateDir)
	if err != nil {
		return err
	}
	unlock, err := st.LockImageBuild(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if i.expectedDevice != nil {
		id, err := st.LoadIdentity()
		if errors.Is(err, store.ErrNotFound) {
			id = &store.Identity{}
		} else if err != nil {
			return err
		}
		if id.DeviceID != *i.expectedDevice {
			return errors.New("device registration changed before image installation")
		}
	}
	st, err = store.Open(st.Dir())
	if err != nil {
		return err
	}
	dir := st.Path(store.ImagesDir, images.LinuxDir)
	lock, err := images.TryLock(dir)
	if err != nil {
		return err
	}
	defer func() {
		if err := lock.Release(); err != nil {
			logger.Warn("release Linux image lock failed", "error", err)
		}
	}()
	if Ready(cfg) {
		logger.Info("reusing Linux base image")
		return nil
	}
	if cfg.LinuxKernel != "" || cfg.LinuxRootfs != "" {
		return errors.New("repair the configured Linux kernel or root file system first")
	}
	if info, err := os.Lstat(dir); err == nil {
		if !info.IsDir() {
			return errors.New("Linux image destination is not a directory")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			return errors.New("repair or move the incomplete local Linux image first")
		}
		if err := os.Remove(dir); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	stage := images.BuildDir(dir)
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	if err := os.Mkdir(stage, 0o700); err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(stage); err != nil {
			logger.Warn("clean up Linux image stage failed", "error", err)
		}
	}()
	logger.Info("installing signed Linux base image")
	image, err := i.manifest(ctx)
	if err != nil {
		return err
	}
	if err := i.download(ctx, filepath.Join(stage, kernelName), image.Kernel); err != nil {
		return fmt.Errorf("download Linux kernel: %w", err)
	}
	if err := i.download(ctx, filepath.Join(stage, rootName), image.RootFS); err != nil {
		return fmt.Errorf("download Linux root file system: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(stage, dir); err != nil {
		return fmt.Errorf("publish Linux image: %w", err)
	}
	logger.Info("installed Linux base image", "kernel_sha256", image.Kernel.SHA256, "rootfs_sha256", image.RootFS.SHA256)
	return nil
}

func (i installer) get(ctx context.Context, name string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, i.prefix+name, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	res, err := i.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("Linux image request returned HTTP %d", res.StatusCode)
	}
	return res.Body, nil
}

func (i installer) manifest(ctx context.Context) (releasekeys.LinuxImage, error) {
	body, err := i.get(ctx, "manifest.json")
	if err != nil {
		return releasekeys.LinuxImage{}, err
	}
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, maxManifest+1))
	if err != nil {
		return releasekeys.LinuxImage{}, err
	}
	if len(raw) > maxManifest {
		return releasekeys.LinuxImage{}, errors.New("Linux image manifest is too large")
	}
	return releasekeys.VerifyLinuxImage(raw, runtime.GOARCH, i.keys)
}

func (i installer) download(ctx context.Context, path string, want releasekeys.Asset) error {
	body, err := i.get(ctx, want.SHA256+".gz")
	if err != nil {
		return err
	}
	defer body.Close()
	// Bound both the wire response and the bytes written to disk. Even an
	// incompressible stream needs only a small allowance for gzip framing.
	reader, err := gzip.NewReader(io.LimitReader(body, want.Size+want.Size/10+(1<<20)))
	if err != nil {
		return err
	}
	defer reader.Close()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	got, err := releasekeys.HashAsset(file, reader, want.Size)
	if err == nil && got != want {
		err = errors.New("Linux image asset checksum or size mismatch")
	}
	if err == nil {
		err = file.Sync()
	}
	return errors.Join(err, file.Close())
}
