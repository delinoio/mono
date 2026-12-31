// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package processrt

import (
	"errors"
	"log/slog"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/version"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

func TestProcessRuntimeRequiresDevelopmentBuild(t *testing.T) { //nolint:paralleltest // Not parallel: replaces version.Version.
	original := version.Version
	t.Cleanup(func() { version.Version = original })
	for _, v := range []string{"0.5.0", "0.5.0-rc.1", ""} {
		version.Version = v
		rt, err := New(guestBinary, slog.Default())
		if rt != nil || !errors.Is(err, vmruntime.ErrUnsupported) {
			t.Fatalf("version %q: process runtime = %v, %v", v, rt, err)
		}
	}
	version.Version = "0.0.0-dev"
	rt, err := New(guestBinary, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
}
