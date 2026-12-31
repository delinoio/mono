// SPDX-License-Identifier: FSL-1.1-ALv2

package linuximage

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/config"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/releasekeys"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

func state(t *testing.T) config.Config {
	t.Helper()
	cfg := config.Config{StateDir: filepath.Join(t.TempDir(), "state")}
	_, err := store.Open(cfg.StateDir)
	if runtime.GOOS == "windows" && errors.Is(err, store.ErrUntrustedStateDir) {
		t.Skip("the Windows state store needs an elevated test account")
	}
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func compressed(t *testing.T, data string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := io.WriteString(w, data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestInstall(t *testing.T) {
	t.Parallel()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	asset := func(data string) releasekeys.Asset {
		a, err := releasekeys.HashAsset(io.Discard, strings.NewReader(data), 1024)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	const kernel = "linux kernel"
	const disk = "ext4 data"
	good := releasekeys.LinuxImage{Arch: runtime.GOARCH, Format: releasekeys.LinuxImageFormat, Kernel: asset(kernel), RootFS: asset(disk), Sources: asset("sources")}
	for _, issue := range []string{"none", "wrong key", "wrong arch", "invalid format", "oversized manifest", "oversized disk", "bad checksum", "truncated gzip", "redirect", "network error"} {
		t.Run(issue, func(t *testing.T) {
			cfg := state(t)
			dir := filepath.Join(cfg.StateDir, store.ImagesDir, images.LinuxDir)
			stage := images.BuildDir(dir)
			if err := os.Mkdir(stage, 0o700); err != nil {
				t.Fatal(err)
			}
			m := good
			if issue == "wrong arch" {
				m.Arch = "incompatible"
			}
			if issue == "invalid format" {
				m.Format = "agent-update"
			}
			payload, err := json.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			signature := ed25519.Sign(key, payload)
			if issue == "wrong key" {
				signature[0] ^= 1
			}
			envelope, err := json.Marshal(releasekeys.SignedLinuxImage{Payload: payload, Signature: signature})
			if err != nil {
				t.Fatal(err)
			}
			if issue == "oversized manifest" {
				envelope = append(envelope, bytes.Repeat([]byte(" "), maxManifest)...)
			}
			kernelFile := compressed(t, kernel)
			diskFile := compressed(t, disk)
			switch issue {
			case "oversized disk":
				diskFile = compressed(t, disk+"!")
			case "bad checksum":
				diskFile = compressed(t, strings.ToUpper(disk))
			case "truncated gzip":
				diskFile = diskFile[:len(diskFile)-2]
			}
			var requests atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				switch r.URL.Path {
				case "/manifest.json":
					w.Write(envelope)
				case "/" + m.Kernel.SHA256 + ".gz":
					w.Write(kernelFile)
				case "/" + m.RootFS.SHA256 + ".gz":
					if issue == "redirect" {
						http.Redirect(w, r, "/other", http.StatusFound)
						return
					}
					if issue == "network error" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					w.Write(diskFile)
				default:
					t.Errorf("unexpected request for %q", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer srv.Close()
			i := newInstaller([]ed25519.PublicKey{pub})
			i.prefix = srv.URL + "/"
			i.client.Transport = srv.Client().Transport
			logger := slog.New(slog.DiscardHandler)
			err = i.install(t.Context(), cfg, logger)
			if _, statErr := os.Lstat(stage); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("stage survived: %v", statErr)
			}
			if issue != "none" {
				if err == nil || Ready(cfg) {
					t.Fatalf("installation should have failed, error %v", err)
				}
				if _, statErr := os.Lstat(dir); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("published partial pair: %v", statErr)
				}
				switch issue {
				case "wrong key", "wrong arch", "invalid format", "oversized manifest":
					if requests.Load() != 1 {
						t.Fatal("downloaded before verifying metadata")
					}
				}
				return
			}
			if err != nil || !Ready(cfg) {
				t.Fatalf("image unavailable: %v", err)
			}
			for name, want := range map[string]string{kernelName: kernel, rootName: disk} {
				raw, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil || string(raw) != want {
					t.Fatalf("%s: %q, %v", name, raw, err)
				}
			}
			if err := i.install(t.Context(), cfg, logger); err != nil || requests.Load() != 3 {
				t.Fatalf("reuse: %v, requests=%d", err, requests.Load())
			}
		})
	}
}

func TestPreserveLocalImageAndRespectBuildLock(t *testing.T) {
	t.Parallel()
	cfg := state(t)
	dir := filepath.Join(cfg.StateDir, store.ImagesDir, images.LinuxDir)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	kernel := filepath.Join(dir, kernelName)
	if err := os.WriteFile(kernel, []byte("custom"), 0o600); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	lock, err := images.TryLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	err = Ensure(t.Context(), cfg, log)
	if releaseErr := lock.Release(); releaseErr != nil {
		t.Fatal(releaseErr)
	}
	if !errors.Is(err, images.ErrLocked) {
		t.Fatalf("lock: %v", err)
	}
	if err := Ensure(t.Context(), cfg, log); err == nil {
		t.Fatal("accepted incomplete local image")
	}
	if raw, err := os.ReadFile(kernel); err != nil || string(raw) != "custom" {
		t.Fatalf("changed local kernel: %q, %v", raw, err)
	}
	cfg.LinuxRootfs = filepath.Join(t.TempDir(), "custom.ext4")
	if err := os.WriteFile(cfg.LinuxRootfs, []byte("local"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(t.Context(), cfg, log); err != nil || !Ready(cfg) {
		t.Fatalf("cannot reuse local image: %v", err)
	}
}

func TestReuseLinkedOperatorImage(t *testing.T) {
	t.Parallel()
	cfg := state(t)
	dir := t.TempDir()
	cfg.LinuxKernel = filepath.Join(dir, kernelName)
	cfg.LinuxRootfs = filepath.Join(dir, rootName)
	for _, path := range []string{cfg.LinuxKernel, cfg.LinuxRootfs} {
		if err := os.WriteFile(path+".local", []byte("local"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Base(path)+".local", path); err != nil {
			if runtime.GOOS == "windows" && errors.Is(err, os.ErrPermission) {
				t.Skip("creating symbolic links requires permission on Windows")
			}
			t.Fatal(err)
		}
	}
	log := slog.New(slog.DiscardHandler)
	if err := Ensure(t.Context(), cfg, log); err != nil || !Ready(cfg) {
		t.Fatalf("cannot reuse linked image: %v", err)
	}
	if err := os.Remove(cfg.LinuxRootfs + ".local"); err != nil {
		t.Fatal(err)
	}
	if Ready(cfg) || Ensure(t.Context(), cfg, log) == nil {
		t.Fatal("accepted a dangling root file system link")
	}
	for _, path := range []string{cfg.LinuxKernel, cfg.LinuxRootfs} {
		if target, err := os.Readlink(path); err != nil || target != filepath.Base(path)+".local" {
			t.Fatalf("changed operator link %s: %q, %v", path, target, err)
		}
	}
}

func TestCheckDeviceUnderEnrollmentLock(t *testing.T) {
	t.Parallel()
	cfg := state(t)
	st, err := store.Open(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	cfg.LinuxKernel = filepath.Join(t.TempDir(), "kernel")
	cfg.LinuxRootfs = filepath.Join(t.TempDir(), "rootfs")
	for _, path := range []string{cfg.LinuxKernel, cfg.LinuxRootfs} {
		if err := os.WriteFile(path, []byte("local"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(id string, accepted bool) {
		t.Helper()
		err := EnsureForDevice(t.Context(), cfg, slog.New(slog.DiscardHandler), id)
		if (err == nil) != accepted {
			t.Fatalf("expected device %q: accepted %v, error %v", id, accepted, err)
		}
	}
	check("", true)
	check("former", false)
	if err := st.SaveIdentity(&store.Identity{DeviceID: "current"}); err != nil {
		t.Fatal(err)
	}
	check("current", true)
	check("", false)
	check("former", false)
}
