// SPDX-License-Identifier: FSL-1.1-ALv2

// Package packaging checks the installed release before privileged setup
// changes files or restarts a Windows agent.
package packaging

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/internal/semver"
)

// CheckVersion checks every available source. The status can still name
// the previous executable after the updater publishes its replacement.
// During preflight the service is live, so setup cannot recover its payload
// or assume that a missing status means a new installation.
func CheckVersion(st *store.Store, candidate string, requireKnown bool, versions ...string) error {
	var status struct {
		Version string `json:"agent_version"`
	}
	if err := st.LoadStatus(&status); err == nil {
		versions = append(versions, status.Version)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	record, err := st.LoadAgent()
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if record != nil && record.PendingUpdate != nil {
		versions = append(versions, record.PendingUpdate.TargetVersion)
	}
	if b, err := os.ReadFile(st.Path("package-version")); err == nil {
		versions = append(versions, strings.TrimSpace(string(b)))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if requireKnown && len(versions) == 0 {
		return errors.New("Unable to verify the installed version. Check the existing service before you repair OwnSand")
	}
	for _, v := range versions {
		cmp, err := semver.CompareStrings(candidate, v)
		if err != nil {
			return err
		}
		if cmp < 0 {
			return fmt.Errorf("download OwnSand %s or later to repair this installation", v)
		}
	}
	return nil
}
