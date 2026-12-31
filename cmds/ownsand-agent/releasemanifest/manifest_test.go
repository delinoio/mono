// SPDX-License-Identifier: FSL-1.1-ALv2

package releasemanifest_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/releasemanifest"
)

func TestSharedReaderAuthenticatesEntireRelease(t *testing.T) {
	t.Parallel()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"schema":1,"sequence":7,"releases":[{"version":"0.4.0","default":true,"artifacts":[],"installers":[{"platform":"darwin-arm64"}]}],"revoked_versions":["0.3.0"]}`)
	sig := ed25519.Sign(key, data)
	keys := []ed25519.PublicKey{nil, pub}
	m, err := releasemanifest.Verify(data, sig, keys)
	if err != nil || m.Sequence != 7 || !m.Revoked("0.3.0") || len(m.Releases) != 1 || !m.Releases[0].Default {
		t.Fatalf("release: %+v, %v", m, err)
	}
	if _, err := releasemanifest.Verify(append(data, ' '), sig, keys); !errors.Is(err, releasemanifest.ErrBadSignature) {
		t.Fatalf("modified bytes: %v", err)
	}
}
