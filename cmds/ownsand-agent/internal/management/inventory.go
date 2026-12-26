// SPDX-License-Identifier: FSL-1.1-ALv2

// Package management exposes the local administrative operations approved
// during installation. It never accepts a command, a path or a service URL.
package management

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

// Inventory identifies the work and local data affected by an uninstall.
type Inventory struct {
	Sandboxes  int      `json:"sandboxes"`
	Snapshots  int      `json:"snapshots"`
	Images     int      `json:"images"`
	SandboxIDs []string `json:"sandbox_ids"`
}

// Impact returns no partial inventory if any existing record is unreadable.
func Impact(st *store.Store) (Inventory, error) {
	inv := Inventory{SandboxIDs: []string{}}
	if _, err := os.Lstat(st.Path(store.SandboxesDir)); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return Inventory{}, err
		}
		if err := st.LoadSandboxes(func(b []byte) error {
			var r sandboxes.Record
			if err := json.Unmarshal(b, &r); err != nil {
				return err
			}
			if r.SandboxID == "" || (!r.Live() && !r.Terminal()) {
				return errors.New("invalid sandbox identity or state")
			}
			if r.Live() {
				inv.SandboxIDs = append(inv.SandboxIDs, r.SandboxID)
			}
			return nil
		}); err != nil {
			return Inventory{}, err
		}
	}
	slices.Sort(inv.SandboxIDs)
	inv.Sandboxes = len(inv.SandboxIDs)
	for _, dir := range []string{store.SnapshotsDir, store.ImagesDir} {
		entries, err := os.ReadDir(st.Path(dir))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return Inventory{}, err
		}
		for _, e := range entries {
			if e.Type()&os.ModeSymlink != 0 {
				return Inventory{}, fmt.Errorf("unexpected link in %s", dir)
			}
			if !e.IsDir() {
				continue
			}
			if dir == store.SnapshotsDir {
				inv.Snapshots++
			} else {
				inv.Images++
			}
		}
	}
	return inv, nil
}
