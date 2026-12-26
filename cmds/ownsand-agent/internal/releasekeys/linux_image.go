// SPDX-License-Identifier: FSL-1.1-ALv2

package releasekeys

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// LinuxImageFormat distinguishes these signed payloads from agent updates.
// New incompatible image layouts need their own release prefix and format.
const LinuxImageFormat = "ownsand-linux-image-v1"

type LinuxImage struct {
	Format  string `json:"format"`
	Arch    string `json:"arch"`
	Kernel  Asset  `json:"kernel"`
	RootFS  Asset  `json:"rootfs"`
	Sources Asset  `json:"sources"`
}

type Asset struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type SignedLinuxImage struct {
	Payload   []byte `json:"payload"`
	Signature []byte `json:"signature"`
}

// HashAsset streams the uncompressed bytes into dst. Reading one extra byte
// rejects trailing data, and also makes the gzip reader verify its checksum.
func HashAsset(dst io.Writer, src io.Reader, limit int64) (Asset, error) {
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(h, dst), io.LimitReader(src, limit+1))
	if err != nil {
		return Asset{}, err
	}
	if n < 1 || n > limit {
		return Asset{}, errors.New("invalid Linux image asset length")
	}
	return Asset{Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

func (a Asset) valid(limit int64) bool {
	raw, err := hex.DecodeString(a.SHA256)
	return err == nil && len(raw) == sha256.Size && a.Size > 0 && a.Size <= limit
}

func VerifyLinuxImage(raw []byte, arch string, keys []ed25519.PublicKey) (LinuxImage, error) {
	var envelope SignedLinuxImage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return LinuxImage{}, fmt.Errorf("decode Linux image envelope: %w", err)
	}
	for _, key := range keys {
		if len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, envelope.Payload, envelope.Signature) {
			continue
		}
		var image LinuxImage
		if err := json.Unmarshal(envelope.Payload, &image); err != nil {
			return LinuxImage{}, err
		}
		if image.Format != LinuxImageFormat || image.Arch != arch || (arch != "amd64" && arch != "arm64") ||
			!image.Kernel.valid(512<<20) || !image.RootFS.valid(2<<30) || !image.Sources.valid(4<<30) {
			return LinuxImage{}, errors.New("incompatible Linux image metadata")
		}
		return image, nil
	}
	return LinuxImage{}, errors.New("unverified Linux image signature")
}
