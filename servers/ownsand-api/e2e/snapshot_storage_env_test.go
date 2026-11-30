// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"os"
	"slices"
	"strconv"
	"testing"
)

func TestStartAPIIsolatesInheritedSnapshotStorage(t *testing.T) { //nolint:paralleltest // Sets inherited snapshot storage variables.
	// Not parallel: t.Setenv changes the environment for the whole test process.
	requireE2E(t)
	inherited := map[string]string{
		"R2_ENDPOINT":              "http://inherited.invalid",
		"R2_BUCKET":                "inherited-bucket",
		"R2_ACCESS_KEY_ID":         "inherited-access-key",
		"R2_SECRET_ACCESS_KEY":     "inherited-secret-key",
		"SNAPSHOT_PART_SIZE_BYTES": "invalid",
	}
	for key, value := range inherited {
		t.Setenv(key, value)
	}

	t.Run("disabled", func(t *testing.T) {
		s := newStack(t, stackOptions{noSandboxes: true})
		checkDisabled := func() {
			env := s.api.cmd.Environ()
			for key := range inherited {
				if !slices.Contains(env, key+"=") {
					t.Errorf("%s: %s must be empty", s.api.name, key)
				}
			}
		}
		checkDisabled()
		s.killAPI(t)
		s.restartAPI(t)
		checkDisabled()
	})
	t.Run("export", func(t *testing.T) {
		s := newStack(t, stackOptions{noSandboxes: true, objects: true})
		env := s.api.cmd.Environ()
		for key, value := range map[string]string{
			"R2_ENDPOINT":              s.objects.url,
			"R2_BUCKET":                fakeBucket,
			"R2_ACCESS_KEY_ID":         "e2e-access-key",
			"R2_SECRET_ACCESS_KEY":     "e2e-secret-key",
			"SNAPSHOT_PART_SIZE_BYTES": strconv.Itoa(e2ePartSize),
		} {
			if !slices.Contains(env, key+"="+value) {
				t.Errorf("%s: %s must use the export fixture value", s.api.name, key)
			}
		}
	})
	for key, value := range inherited {
		if os.Getenv(key) != value {
			t.Errorf("parent environment changed for %s", key)
		}
	}
}
