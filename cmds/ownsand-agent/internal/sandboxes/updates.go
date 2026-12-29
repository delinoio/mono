// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"errors"
	"fmt"
	"slices"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// nextRevision persists and returns the next revision counter.
func (m *Manager) nextRevision() (uint64, error) {
	st, err := m.st.UpdateAgent(func(a *store.AgentState) error {
		a.RevisionCounter++
		return nil
	})
	if err != nil {
		return 0, err
	}
	return st.RevisionCounter, nil
}

// commitLocked applies change to the record with a new revision and saves
// it. The caller holds m.mu or has exclusive access.
func (m *Manager) commitLocked(rec *Record, change func(*Record)) error {
	_, err := m.commitRecordLocked(rec, change)
	return err
}

type recordCommitStage string

const (
	recordCommitRevision recordCommitStage = "revision"
	recordCommitSave     recordCommitStage = "save"
)

func (m *Manager) commitRecordLocked(rec *Record, change func(*Record)) (recordCommitStage, error) {
	rev, err := m.nextRevision()
	if err != nil {
		return recordCommitRevision, fmt.Errorf("sandboxes: persist revision: %w", err)
	}
	change(rec)
	rec.Revision = rev
	rec.Acked = false
	if err := m.saveRecordLocked(rec); err != nil {
		return recordCommitSave, err
	}
	return "", nil
}

func (m *Manager) saveRecordLocked(rec *Record) error {
	if err := m.st.SaveSandbox(rec.SandboxID, rec); err != nil {
		return fmt.Errorf("sandboxes: save record: %w", err)
	}
	delete(m.recordRemovals, rec.SandboxID)
	if sb := m.sandboxes[rec.SandboxID]; sb != nil {
		sb.savedIdleDeadline = rec.IdleDeadline
	}
	return nil
}

// errSandboxGone reports that updateIf skipped a stale sandbox: its guard
// rejected the sandbox, so nothing was committed or sent.
var errSandboxGone = errors.New("sandboxes: sandbox is gone or no longer live")

// updateIf commits and sends a sandbox update when the guard accepts under
// m.mu. When the guard rejects, updateIf commits nothing and returns
// errSandboxGone. A caller can use the guard to verify that the sandbox is
// still the one in m.sandboxes, so it cannot recreate a dropped record.
//
// When the record save fails, updateIf restores the previous record, so that
// no report shows the unsaved revision. The revision stays consumed.
func (m *Manager) updateIf(sb *sandbox, guard func() bool, change func(*Record)) (*ownsandv1.SandboxStateEntry, error) {
	return m.updateIfRecheck(sb, guard, false, nil, change)
}

// updateIfRechecked is updateIf for a change to the state of vm that must not
// publish after vm exited or the guard stopped holding while the record was
// saved. The exit watcher waits for the command lock that the caller holds, so
// only this check observes the exit before publication. It is checked before
// and after the save. After an exit, the previous record is restored and saved
// again, so the exit watcher derives the end reason from the state before the
// change and no report shows the rejected state.
//
// The guard depends on the clock, which moves while the store writes under
// m.mu. When the guard no longer accepts after a successful save,
// updateIfRechecked sends no update. The saved record stays unpublished, so
// that the end that took precedence supersedes it with a newer revision.
// Every rejection returns errSandboxGone.
func (m *Manager) updateIfRechecked(sb *sandbox, vm vmruntime.VM, guard func() bool, change func(*Record)) (*ownsandv1.SandboxStateEntry, error) {
	return m.updateIfRecheck(sb, guard, true, vm, change)
}

// updateIfRecheck applies change. recheck selects the checks that
// updateIfRechecked describes; a nil recheckVM then skips the exit checks, for
// a pause that stopped the VM itself.
func (m *Manager) updateIfRecheck(sb *sandbox, guard func() bool, recheck bool, recheckVM vmruntime.VM, change func(*Record)) (*ownsandv1.SandboxStateEntry, error) {
	m.mu.Lock()
	if recheckVM != nil && vmExited(recheckVM) {
		m.logger.Error("sandbox VM exited before the state change was saved", "sandbox_id", sb.rec.SandboxID)
		m.mu.Unlock()
		return nil, errSandboxGone
	}
	if !guard() {
		m.mu.Unlock()
		return nil, errSandboxGone
	}
	before := sb.rec.State
	previous, uncertain := sb.rec, sb.runtimeStateUncertain
	published := *sb.reportedRecordLocked()
	stage, err := m.commitRecordLocked(&sb.rec, change)
	if recheck {
		if m.afterPauseResumeSave != nil {
			m.afterPauseResumeSave()
		}
		// A failed save also leaves the changed record in memory, so the exit
		// is checked whether or not the save worked.
		if recheckVM != nil && vmExited(recheckVM) {
			m.logger.Error("sandbox VM exited while the state change was saved", "sandbox_id", sb.rec.SandboxID)
			if stage != recordCommitRevision {
				m.restoreRecordLocked(sb, previous, uncertain)
			}
			m.mu.Unlock()
			return nil, errSandboxGone
		}
		if err == nil && !guard() {
			// Keep pauseResumeSavePending as the change set it: the saved
			// record is not published, and the Tick that ends the sandbox
			// does not save it again. Reports to the control plane keep the
			// last published record until that end commits a newer revision.
			sb.withheld = &withheldRecord{revision: sb.rec.Revision, published: published, cause: withholdUnpublishedSave}
			m.mu.Unlock()
			return nil, errSandboxGone
		}
	}
	// A rechecked pause or resume keeps its new state after a failed save,
	// because the VM already changed; see saveCurrentRecordLocked.
	if !recheck && stage == recordCommitSave {
		// Activity moved the idle deadline of the previous record in memory,
		// so reports use the saved deadline until a retry saves the new one.
		saved := previous
		saved.IdleDeadline = sb.savedIdleDeadline
		sb.rec = previous
		sb.withheld = &withheldRecord{revision: previous.Revision, published: saved, cause: withholdFailedIdleSave}
	}
	if err == nil {
		sb.completePauseResumeSaveLocked()
	}
	entry := sb.rec.Entry(m.epoch)
	outbox := m.outbox
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	m.sendUpdate(outbox, before, entry)
	return entry, nil
}

// restoreRecordLocked takes back a pause or resume that was not published. A
// failed save stays pending, so that a later Tick retries it.
func (m *Manager) restoreRecordLocked(sb *sandbox, previous Record, uncertain bool) {
	sb.rec, sb.runtimeStateUncertain = previous, uncertain
	sb.pauseResumeSavePending = true
	if err := m.saveCurrentRecordLocked(sb); err != nil {
		m.logger.Warn("restore of the record before a rejected state change failed", "sandbox_id", sb.rec.SandboxID, "error", err)
	}
}

// vmExited reports whether the runtime confirmed that vm ended.
func vmExited(vm vmruntime.VM) bool {
	select {
	case <-vm.Exited():
		return true
	default:
		return false
	}
}

func (m *Manager) sendUpdate(outbox Outbox, before ownsandv1.SandboxState, entry *ownsandv1.SandboxStateEntry) {
	if before != entry.GetState() {
		m.logger.Info("sandbox state changed", "sandbox_id", entry.GetSandboxId(), "state", entry.GetState().String(), "end_reason", entry.GetEndReason().String(), "revision", entry.GetRevision().GetCounter())
	}
	if outbox != nil {
		outbox.SendSandboxUpdate(entry)
	}
}

// StateEntry returns the current entry of a known sandbox.
func (m *Manager) StateEntry(id string) *ownsandv1.SandboxStateEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sb := m.sandboxes[id]; sb != nil {
		return sb.reportedRecordLocked().Entry(m.epoch)
	}
	return nil
}

// PauseResumeFenceEntry reports the current record for a completed command.
// A known sandbox with an uncertain live VM has no state to confirm. The same
// holds while a confirmed snapshot pause waits for its record to be saved: the
// saved RUNNING record is stale, and the paused revision is not visible yet.
func (m *Manager) PauseResumeFenceEntry(id string) (*ownsandv1.SandboxStateEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sb := m.sandboxes[id]
	if sb == nil {
		return nil, false
	}
	if (sb.runtimeStateUncertain || sb.snapshotPausedVM != nil) && sb.rec.Live() {
		return nil, true
	}
	return sb.reportedRecordLocked().Entry(m.epoch), true
}

// StateReport returns the full state of the device for a new channel.
func (m *Manager) StateReport(seq uint64, builtImages []ownsandv1.BaseImage) *ownsandv1.StateReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	report := &ownsandv1.StateReport{ReportSequence: seq, StateEpoch: m.epoch, BuiltBaseImages: builtImages}
	revs := map[string]uint64{}
	ids := make([]string, 0, len(m.sandboxes)+len(m.pendingCreates))
	for id := range m.sandboxes {
		ids = append(ids, id)
	}
	if !m.removing {
		for id := range m.pendingCreates {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		if sb := m.sandboxes[id]; sb != nil {
			reported := sb.reportedRecordLocked()
			report.Sandboxes = append(report.Sandboxes, reported.Entry(m.epoch))
			revs[id] = reported.Revision
		} else {
			// Counter zero precedes every saved revision in this epoch.
			// A receipt has no record to acknowledge.
			report.Sandboxes = append(report.Sandboxes, &ownsandv1.SandboxStateEntry{
				SandboxId: id,
				State:     ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
				Revision:  &ownsandv1.SandboxRevision{Epoch: m.epoch},
			})
		}
	}
	for _, snap := range m.snapshots {
		report.Snapshots = append(report.Snapshots, snap.entry())
	}
	m.reports[seq] = revs
	// Keep only the last few unacknowledged reports.
	for s := range m.reports {
		if s+8 < seq {
			delete(m.reports, s)
		}
	}
	return report
}

// AckStateReport applies a state report acknowledgement: it marks the
// acknowledged revisions and drops the records of ended sandboxes that the
// report contained.
func (m *Manager) AckStateReport(ack *ownsandv1.StateReportAck) {
	m.mu.Lock()
	revs := m.reports[ack.GetReportSequence()]
	delete(m.reports, ack.GetReportSequence())
	m.mu.Unlock()
	for _, a := range ack.GetSandboxes() {
		m.AckSandboxUpdate(a)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, rev := range revs {
		sb, ok := m.sandboxes[id]
		if ok && sb.rec.Terminal() && sb.rec.Revision == rev {
			m.dropLocked(id)
		}
	}
}

// AckSandboxUpdate applies a sandbox update acknowledgement. An
// acknowledged terminal record is dropped.
func (m *Manager) AckSandboxUpdate(ack *ownsandv1.SandboxUpdateAck) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sb, ok := m.sandboxes[ack.GetSandboxId()]
	if !ok || ack.GetRevision().GetEpoch() != m.epoch || ack.GetRevision().GetCounter() < sb.rec.Revision {
		return
	}
	sb.rec.Acked = true
	if sb.rec.Terminal() {
		m.dropLocked(ack.GetSandboxId())
		return
	}
	if sb.pauseResumeSavePending && !m.canPublishPauseResumeLocked(sb, m.now()) {
		return
	}
	if err := m.saveCurrentRecordLocked(sb); err != nil {
		m.logger.Warn("save acknowledged record failed", "sandbox_id", sb.rec.SandboxID, "error", err)
	}
}

func (m *Manager) dropLocked(id string) {
	sb := m.sandboxes[id]
	if sb != nil && sb.rec.DeleteMarker {
		// Keep the delete marker so that a late create is still rejected;
		// the record stays acknowledged.
		sb.rec.Acked = true
		_ = m.saveRecordLocked(&sb.rec)
		return
	}
	delete(m.sandboxes, id)
	m.removeRecordLocked(id)
}

func (m *Manager) removeRecordLocked(id string) {
	if err := m.st.DeleteSandbox(id); err != nil {
		m.recordRemovals[id] = struct{}{}
		m.logger.Warn("delete sandbox record failed", "sandbox_id", id, "error", err)
		return
	}
	delete(m.recordRemovals, id)
}

// Entries returns the entries of every sandbox, for status output.
func (m *Manager) Entries() []*ownsandv1.SandboxStateEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*ownsandv1.SandboxStateEntry
	for _, sb := range m.sandboxes {
		out = append(out, sb.reportedRecordLocked().Entry(m.epoch))
	}
	return out
}
