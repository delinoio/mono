// SPDX-License-Identifier: FSL-1.1-ALv2

package ops

// WithMaxHeldExecsForTest sets the per-sandbox limit on a test dispatcher.
func WithMaxHeldExecsForTest(opts Options, limit int) Options {
	opts.maxHeldExecs = limit
	return opts
}

// WithMaxHeldFileOpsForTest sets the per-sandbox file operation limit on a test dispatcher.
func WithMaxHeldFileOpsForTest(opts Options, limit int) Options {
	opts.maxHeldFileOps = limit
	return opts
}

// ExecContextErr returns the error of the forwarding context of the exec and
// whether the exec is kept. It is nil while forwarding is still running.
func (d *Dispatcher) ExecContextErr(execID string) (err error, kept bool) {
	d.mu.Lock()
	op, ok := d.execs[execID]
	d.mu.Unlock()
	if !ok {
		return nil, false
	}
	return op.ctx.Err(), true
}

// SetPersistHookForTest installs a hook that runs inside the exec record save,
// after the dispatcher releases the snapshot lock and before the write.
func (d *Dispatcher) SetPersistHookForTest(hook func()) {
	d.persistMu.Lock()
	d.persistHook = hook
	d.persistMu.Unlock()
}

// ExecRecordWriterRunningForTest reports whether the admission writer is
// still running, including after it saved its last pending registration.
func (d *Dispatcher) ExecRecordWriterRunningForTest() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.recording
}
