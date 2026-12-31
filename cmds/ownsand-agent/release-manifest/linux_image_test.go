// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"compress/gzip"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/releasekeys"
)

func TestSignLinuxImage(t *testing.T) { //nolint:paralleltest // Not parallel: replaces builtinKeys.
	f := newFixture(t)
	for _, name := range []string{"vmlinux.gz", "rootfs.ext4.gz"} {
		file, err := os.Create(filepath.Join(f.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		w := gzip.NewWriter(file)
		if _, err := w.Write([]byte(name)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	sign := func(arch string) error { return f.run(t, "sign-linux-image", "--arch", arch, "--artifacts", f.dir) }
	if err := sign("arm64"); err == nil {
		t.Fatal("signed image without sources")
	}
	if err := os.WriteFile(filepath.Join(f.dir, "sources.tar"), []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sign("unsupported"); err == nil {
		t.Fatal("signed unsupported architecture")
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if err := sign(arch); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(f.dir, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		image, err := releasekeys.VerifyLinuxImage(raw, arch, []ed25519.PublicKey{f.pub})
		if err != nil || image.Kernel.Size != int64(len("vmlinux.gz")) || image.RootFS.Size != int64(len("rootfs.ext4.gz")) || image.Sources.Size != 6 {
			t.Fatalf("verify: %+v, %v", image, err)
		}
	}
	setBuiltinKeys(t, make(ed25519.PublicKey, ed25519.PublicKeySize))
	if err := sign("amd64"); err == nil {
		t.Fatal("signed image with unknown key")
	}
}
