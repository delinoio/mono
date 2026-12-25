// SPDX-License-Identifier: FSL-1.1-ALv2

// Package bridgedist serves only verified binaries from the server build.
package bridgedist

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
)

var targets = []string{"linux-amd64", "linux-arm64", "windows-amd64", "windows-arm64", "darwin-arm64"}

type Distribution struct {
	files    fs.FS
	manifest map[string]string
}

// Open verifies every target before a release accepts traffic. Source-only
// development builds have no distribution and can still serve health checks.
func Open() (*Distribution, error) {
	if embedded == nil {
		return nil, nil
	}
	return load(embedded)
}

func load(files fs.FS) (*Distribution, error) {
	data, err := fs.ReadFile(files, "binaries/manifest.json")
	if err != nil {
		return nil, err
	}
	d := &Distribution{files: files}
	if json.Unmarshal(data, &d.manifest) != nil || len(d.manifest) != len(targets) {
		return nil, errors.New("invalid bridge manifest")
	}
	for _, target := range targets {
		if _, err := d.Binary(target); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (d *Distribution) Binary(target string) ([]byte, error) {
	if d == nil || d.manifest[target] == "" {
		return nil, errors.New("bridge target unavailable")
	}
	data, err := fs.ReadFile(d.files, "binaries/"+target)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(data)
	if len(data) == 0 || hex.EncodeToString(digest[:]) != d.manifest[target] {
		return nil, errors.New("bridge digest mismatch")
	}
	return data, nil
}
