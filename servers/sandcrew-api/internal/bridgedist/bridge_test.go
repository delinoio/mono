// SPDX-License-Identifier: FSL-1.1-ALv2

package bridgedist

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
	"testing/fstest"
)

func TestVerify(t *testing.T) {
	t.Parallel()
	files := fstest.MapFS{}
	sums := map[string]string{}
	for _, target := range targets {
		data := []byte(target)
		files["binaries/"+target] = &fstest.MapFile{Data: data}
		sums[target] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	manifest, _ := json.Marshal(sums)
	files["binaries/manifest.json"] = &fstest.MapFile{Data: manifest}
	d, err := load(files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = d.Binary("../other"); err == nil {
		t.Fatal("unknown target")
	}
	files["binaries/linux-amd64"].Data = []byte("changed")
	if _, err = load(files); err == nil {
		t.Fatal("invalid digest accepted")
	}
	delete(files, "binaries/linux-amd64")
	if _, err = load(files); err == nil {
		t.Fatal("missing binary accepted")
	}
	files["binaries/manifest.json"].Data = []byte("{}")
	if _, err = load(files); err == nil {
		t.Fatal("empty manifest accepted")
	}
}

func TestEmbedded(t *testing.T) {
	t.Parallel()
	d, err := Open()
	if err != nil || (d == nil) != (embedded == nil) {
		t.Fatal("distribution", err)
	}
}
