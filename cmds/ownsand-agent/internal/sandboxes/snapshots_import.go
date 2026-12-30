// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// PrepareSnapshotImport finishes the removal of a copy that a delete marked
// before an import replaces its content, so the import never overwrites a
// copy that is being removed or that a reader still reads. It fails with
// INTERNAL when the removal fails, with FAILED_PRECONDITION while a reader
// still uses the copy, and does nothing when the device holds no copy. The
// caller holds the import lock of id (LockSnapshotImport).
func (m *Manager) PrepareSnapshotImport(id string) error {
	m.mu.Lock()
	snap, ok := m.snapshots[id]
	if !ok {
		m.mu.Unlock()
		return nil
	}
	if snap.usable() {
		m.mu.Unlock()
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "snapshot is already ready on this device")
	}
	if snap.users > 0 {
		m.mu.Unlock()
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "snapshot is being deleted and still read")
	}
	m.mu.Unlock()
	return m.removeSnapshotEntry(snap)
}

// importLock is the lock of one snapshot ID. held is a one-slot semaphore, so
// that a waiting import can give up when its context ends. refs counts the
// imports that hold or wait for the lock and is guarded by Manager.mu; the
// entry leaves Manager.importLocks when it reaches zero.
type importLock struct {
	held chan struct{}
	refs int
}

// LockSnapshotImport serializes the imports of one snapshot ID on the
// device: it blocks until no other import of that ID holds the lock, and the
// returned function releases it. Imports of different IDs do not block each
// other. The caller holds the lock from its check for a ready copy until the
// copy is published with AddImportedSnapshot or its partial content is
// removed, so that a second import of the same ID sees the published copy
// (and reuses it) or the cleaned destination, and never deletes or rewrites
// content that another import publishes. The wait ends with an
// ABORTED error when ctx ends first, and a ctx that already ended returns
// ABORTED even when the lock is free.
func (m *Manager) LockSnapshotImport(ctx context.Context, id string) (func(), error) {
	m.mu.Lock()
	l := m.importLocks[id]
	if l == nil {
		l = &importLock{held: make(chan struct{}, 1)}
		m.importLocks[id] = l
	}
	l.refs++
	held := len(l.held) != 0
	m.mu.Unlock()
	if held {
		m.hookMu.Lock()
		hook := m.importWaiterHook
		m.hookMu.Unlock()
		if hook != nil {
			hook(id)
		}
	}
	drop := func() {
		m.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(m.importLocks, id)
		}
		m.mu.Unlock()
	}
	select {
	case l.held <- struct{}{}:
		// select picks a ready case at random, so a free lock and a context
		// that already ended can both be ready and the lock can win. An import
		// whose context ended must not proceed: give the token back and abort.
		if ctx.Err() != nil {
			<-l.held
			drop()
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "snapshot import was canceled before it acquired the snapshot lock")
		}
	case <-ctx.Done():
		drop()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "snapshot import was canceled while it waited for another import of the same snapshot")
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			<-l.held
			drop()
		})
	}, nil
}

// errImportRefusedRemoving is the refusal of a snapshot import once the
// device removal started.
func errImportRefusedRemoving() *CommandError {
	return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "the device is being removed; snapshot imports are refused")
}

// BeginSnapshotImport registers a snapshot import with the device-removal
// fence before the import changes any snapshot directory. It refuses with
// FAILED_PRECONDITION once RemoveAll started. The caller calls the returned
// function after its last snapshot write, including the removal of partial
// content. RemoveAll waits for every registered import, so that an import
// either published before the removal (and the removal deletes it) or is
// refused and writes nothing.
func (m *Manager) BeginSnapshotImport() (func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.removing {
		return nil, errImportRefusedRemoving()
	}
	m.imports++
	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.imports--
			if m.imports == 0 && m.importsDrained != nil {
				close(m.importsDrained)
				m.importsDrained = nil
			}
		})
	}, nil
}

// fenceSnapshotImports sets the device-removal fence and waits until the
// registered snapshot imports ended. The wait ends with ctx; the fence stays
// set then, and the retry of the removal waits again. The imports end
// promptly because the removal cancels the channel context of their
// commands.
func (m *Manager) fenceSnapshotImports(ctx context.Context) error {
	m.mu.Lock()
	if !m.removing {
		m.removing = true
		close(m.removalStarted)
	}
	if m.imports == 0 {
		m.mu.Unlock()
		return nil
	}
	if m.importsDrained == nil {
		m.importsDrained = make(chan struct{})
	}
	drained := m.importsDrained
	m.mu.Unlock()
	select {
	case <-drained:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ImportDir returns the snapshot directory that an import fills; its
// content goes into the "content" subdirectory.
func (m *Manager) ImportDir(id string) (string, error) {
	return m.st.SnapshotDir(id)
}

// AddImportedSnapshot records an imported snapshot as ready after its
// content was verified, flushed and extracted into ImportDir(id)/content.
// It flushes the directories before it locks mu for the removal check, staging and
// publication. Startup ignores abandoned staging even if the caller cannot
// remove the directory. Once promoted, the record is also installed in memory.
func (m *Manager) AddImportedSnapshot(ctx context.Context, entry *ownsandv1.SnapshotStateEntry) (*ownsandv1.SnapshotStateEntry, error) {
	dir, err := m.st.SnapshotDir(entry.GetSnapshotId())
	if err != nil {
		return nil, err
	}
	snap := &snapshot{dir: filepath.Join(dir, contentDir), rec: SnapshotRecord{
		SnapshotID:         entry.GetSnapshotId(),
		SourceSandboxID:    entry.GetSourceSandboxId(),
		State:              ownsandv1.SnapshotState_SNAPSHOT_STATE_READY,
		GuestOS:            entry.GetGuestOs(),
		VCPUCount:          entry.GetResources().GetVcpuCount(),
		MemoryMiB:          entry.GetResources().GetMemoryMib(),
		DiskGiB:            entry.GetResources().GetDiskGib(),
		NetworkMode:        entry.GetNetworkMode(),
		HasMemoryState:     entry.GetHasMemoryState(),
		SizeBytes:          entry.GetSizeBytes(),
		MacOSHardwareModel: entry.GetMacosHardwareModel(),
	}}
	flushErr := m.syncSnapshotContent(ctx, snap.dir, true)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.removing {
		return nil, errImportRefusedRemoving()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if flushErr != nil {
		return nil, fmt.Errorf("sandboxes: flush imported snapshot: %w", flushErr)
	}
	if err := m.st.StageSnapshot(snap.rec.SnapshotID, snap.rec); err != nil {
		return nil, fmt.Errorf("sandboxes: stage imported snapshot: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := m.st.PublishSnapshot(ctx, snap.rec.SnapshotID); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("sandboxes: publish imported snapshot: %w", err)
	}
	m.snapshots[snap.rec.SnapshotID] = snap
	return snap.entry(), nil
}
