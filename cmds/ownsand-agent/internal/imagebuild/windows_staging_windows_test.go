// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/images"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime/hcsrt"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

type buildLogWriter func([]byte) (int, error)

func (f buildLogWriter) Write(p []byte) (int, error) { return f(p) }

func TestWindowsBuildStagingCancellation(t *testing.T) {
	t.Parallel()

	if err := hcsrt.CheckHost(); err != nil {
		t.Skipf("requires an elevated Hyper-V host: %v", err)
	}
	for _, tc := range []struct {
		name            string
		cancelBeforeRun bool
	}{
		{name: "already canceled", cancelBeforeRun: true},
		{name: "live at staging"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			iso := filepath.Join(root, "build.iso")
			if err := os.WriteFile(iso, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			guest := filepath.Join(root, "ownsand-guest.exe")
			if err := os.WriteFile(guest, minimalWindowsAMD64PE(), 0o700); err != nil {
				t.Fatal(err)
			}
			prepared, err := Prepare(Options{
				GuestOS:     ownsandv1.GuestOs_GUEST_OS_WINDOWS,
				ISO:         iso,
				GuestBinary: guest,
			})
			if err != nil {
				t.Fatal(err)
			}

			imagesDir := filepath.Join(root, "images")
			dir, err := images.Dir(imagesDir, ownsandv1.GuestOs_GUEST_OS_WINDOWS)
			if err != nil {
				t.Fatal(err)
			}
			staging := images.BuildDir(dir)
			if err := os.MkdirAll(staging, 0o700); err != nil {
				t.Fatal(err)
			}
			sentinel := filepath.Join(staging, "console.log")
			const diagnostics = "previous build diagnostics"
			if err := os.WriteFile(sentinel, []byte(diagnostics), 0o600); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancelBeforeRun {
				cancel()
			}
			reachedISO := false
			logger := slog.New(slog.NewTextHandler(buildLogWriter(func(p []byte) (int, error) {
				if bytes.Contains(p, []byte("mounting the ISO")) {
					reachedISO = true
					// Stop the live control before opening the disposable ISO.
					cancel()
				}
				return len(p), nil
			}), nil))
			if err := prepared.Build(ctx, imagesDir, logger); !errors.Is(err, context.Canceled) {
				t.Fatalf("build error = %v, want context.Canceled", err)
			}
			if reachedISO == tc.cancelBeforeRun {
				t.Errorf("reached ISO step = %t, want %t", reachedISO, !tc.cancelBeforeRun)
			}
			if tc.cancelBeforeRun {
				if data, err := os.ReadFile(sentinel); err != nil || string(data) != diagnostics {
					t.Fatalf("read previous diagnostics = %q, %v", data, err)
				}
				return
			}
			if entries, err := os.ReadDir(staging); err != nil || len(entries) != 0 {
				t.Fatalf("read reset staging = %v, %v, want an empty directory", entries, err)
			}
		})
	}
}
