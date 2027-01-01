// SPDX-License-Identifier: FSL-1.1-ALv2

package ops

import (
	"errors"
	"time"
)

type pendingExec struct {
	op        *execOp
	evictedID string
}

var errPersistFenced = errors.New("ops: exec records are fenced for the device removal")

// startExecPersistence starts one writer for all pending registrations. The
// caller still owns its admission's wait group count, so Close can wait for
// the writer even if shutdown started before the caller got here.
func (d *Dispatcher) startExecPersistence() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.recording || len(d.pendingExecs) == 0 {
		return
	}
	d.recording = true
	d.wg.Add(1)
	go d.persistPendingExecs()
}

func (d *Dispatcher) persistPendingExecs() {
	defer d.wg.Done()
	for {
		d.persistMu.Lock()
		d.mu.Lock()
		if len(d.pendingExecs) == 0 {
			d.recording = false
			d.mu.Unlock()
			d.persistMu.Unlock()
			return
		}
		d.mu.Unlock()
		// saveExecRecords logs any failed admissions after rolling them back.
		_ = d.saveExecRecords()
		d.persistMu.Unlock()
	}
}

// FenceForRemoval waits for an in-flight record write and prevents any later
// write from re-creating execs.json after the state directory is wiped. It
// fails registrations that were still waiting for a write.
func (d *Dispatcher) FenceForRemoval() {
	d.persistMu.Lock()
	d.mu.Lock()
	d.persistFenced = true
	count := len(d.pendingExecs)
	for id, pending := range d.pendingExecs {
		d.finishExecRecordLocked(id, pending, errPersistFenced)
	}
	d.mu.Unlock()
	d.persistMu.Unlock()
	if count > 0 {
		d.logger.Warn("pending exec records rejected by device removal fence", "count", count, "error", errPersistFenced)
	}
}

// ResumeAfterFailedRemoval lifts the fence and saves the changes that sweeps
// made in memory while the agent could not write exec records.
func (d *Dispatcher) ResumeAfterFailedRemoval() {
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	d.mu.Lock()
	fenced := d.persistFenced
	d.persistFenced = false
	d.mu.Unlock()
	if fenced {
		if err := d.saveExecRecords(); err != nil {
			d.logger.Warn("persist exec records after a failed removal failed", "error", err)
		}
	}
}

// saveExecRecords snapshots the pending and durable records together. Only
// the pending registrations in this snapshot share the result of the write.
// The caller holds persistMu or has exclusive access during startup.
func (d *Dispatcher) saveExecRecords() error {
	d.mu.Lock()
	if d.persistFenced {
		d.mu.Unlock()
		return nil
	}
	records := make([]persistedExec, 0, len(d.execs)+len(d.lost))
	for id, op := range d.execs {
		// An ended record reserved for eviction keeps its replay protection
		// only if its ID could still pass admission when it was reserved.
		if !op.evictedAt.IsZero() && op.evictedAt.Sub(op.idTime) >= persistedExecRetention {
			continue
		}
		records = append(records, persistedExec{ExecID: id, SandboxID: op.sandboxID, Digest: op.digest, IDTime: op.idTime})
	}
	for _, record := range d.lost {
		records = append(records, record)
	}
	pending := make([]pendingExec, 0, len(d.pendingExecs))
	for _, admission := range d.pendingExecs {
		pending = append(pending, admission)
	}
	d.mu.Unlock()

	if d.persistHook != nil {
		d.persistHook()
	}
	err := d.st.SaveExecs(records)

	d.mu.Lock()
	for _, admission := range pending {
		d.finishExecRecordLocked(admission.op.log.ExecID(), admission, err)
	}
	d.mu.Unlock()
	for _, admission := range pending {
		if err != nil {
			d.logger.Error("persist exec record failed", "exec_id", admission.op.log.ExecID(), "sandbox_id", admission.op.sandboxID, "error", err)
		} else if admission.evictedID != "" {
			d.logger.Debug("evicted ended exec at sandbox capacity", "sandbox_id", admission.op.sandboxID, "exec_id", admission.evictedID)
		}
	}
	return err
}

// finishExecRecordLocked commits or rolls back the pending registration and
// its reserved eviction before waking requests that are waiting for it.
func (d *Dispatcher) finishExecRecordLocked(id string, pending pendingExec, err error) {
	delete(d.pendingExecs, id)
	if evicted := d.execs[pending.evictedID]; evicted != nil {
		at := evicted.evictedAt
		evicted.evictedAt = time.Time{}
		if err == nil {
			d.forgetExecLocked(pending.evictedID, evicted, at)
			d.ended[pending.evictedID] = at
		}
	}
	if err != nil {
		delete(d.execs, id)
		pending.op.cancel()
	}
	pending.op.recordErr = err
	close(pending.op.recorded)
}
