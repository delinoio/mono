// SPDX-License-Identifier: FSL-1.1-ALv2

package agent

import (
	"errors"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

// NewWorkPaused reports the local admission decision for new sandboxes.
func (a *Agent) NewWorkPaused() bool { return a.newWorkPaused.Load() }

// SetNewWorkPaused applies a durable admission change. Already admitted
// creates, commands on existing sandboxes and transfers remain unaffected.
func (a *Agent) SetNewWorkPaused(paused bool) error {
	// Share the status writer fence so a late desktop request cannot recreate
	// agent.json after a device removal or reverse two concurrent changes.
	a.statusMu.Lock()
	defer a.statusMu.Unlock()
	if a.statusStopped {
		return errors.New("agent: local management stopped")
	}
	_, err := a.st.UpdateAgent(func(st *store.AgentState) error {
		if st.Removal.NoticeReceived {
			return errors.New("agent: removal in progress")
		}
		st.NewWorkPaused = paused
		return nil
	})
	if err != nil {
		return err
	}
	a.newWorkPaused.Store(paused)
	a.logger.Info("local_admission_changed", "new_work_paused", paused)
	return nil
}

// Connected reports the current process's control-plane connection.
func (a *Agent) Connected() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status.Connected
}
