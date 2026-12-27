// SPDX-License-Identifier: FSL-1.1-ALv2

package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/guestclient"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"github.com/delinoio/mono/go/ownsand/validate"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// checkLimitsLocked checks a create against the stricter of the command's
// limits and the last configuration, as a second check after the
// scheduler.
func (m *Manager) checkLimitsLocked(cmd *ownsandv1.CreateSandboxCommand) error {
	commandLimits, currentLimits := cmd.GetLimits(), m.limits
	if commandLimits == nil {
		commandLimits = currentLimits
	}
	if commandLimits == nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device limits are unknown")
	}
	if currentLimits == nil {
		currentLimits = commandLimits
	}
	res := cmd.GetResources()
	usage, err := m.checkComputeLimitsLocked(commandLimits, currentLimits, res.GetVcpuCount(), res.GetMemoryMib())
	switch {
	case err != nil:
		return err
	case !diskFits(usage.diskGiB, res.GetDiskGib(), min(commandLimits.GetDiskGib(), currentLimits.GetDiskGib())):
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "device disk limit reached")
	case cmd.GetGuestOs() == ownsandv1.GuestOs_GUEST_OS_MACOS && usage.macOSGuests >= MaxMacOSGuests:
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "two macOS guests are already running")
	}
	if free, err := m.freeDisk(); err == nil && free < res.GetDiskGib()<<30 {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "the state directory does not have enough free disk space for the sandbox disk")
	}
	return nil
}

// diskFits reports whether a request of requestGiB fits next to the allocated
// usedGiB under limitGiB. It compares the allocation with the limit minus the
// request, because the sum of the allocation and the request can wrap negative
// near the signed 64-bit maximum and then pass the comparison. A request above
// the limit never fits, which also makes the subtraction safe.
func diskFits(usedGiB, requestGiB, limitGiB int64) bool {
	return requestGiB <= limitGiB && usedGiB <= limitGiB-requestGiB
}

// deviceUsage is the part of the device limits, besides vCPUs and memory, that
// the sandboxes of the device use.
type deviceUsage struct {
	diskGiB     int64
	macOSGuests int
}

// checkComputeLimitsLocked checks that a VM of the given size fits into the free
// vCPUs and memory of the device under the stricter of both limits. A create
// and a resume from a saved memory state share it. The caller holds m.mu.
func (m *Manager) checkComputeLimitsLocked(commandLimits, currentLimits *ownsandv1.DeviceLimits, vcpus int32, memoryMiB int64) (deviceUsage, error) {
	var usage deviceUsage
	if vcpus > min(commandLimits.GetVcpuCount(), currentLimits.GetVcpuCount()) {
		return usage, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox vCPU count exceeds the device vCPU limit")
	}
	kind := m.rt.Kind()
	remainingMemory := uint64(max(0, min(commandLimits.GetMemoryMib(), currentLimits.GetMemoryMib())))
	var vcpu int64
	for _, a := range m.allocationsLocked() {
		vcpu += int64(a.VCPUCount)
		// Clamp the remaining budget to zero. Any positive request will
		// fail the memory check once the existing VMs use the full budget.
		remainingMemory -= min(remainingMemory, vmruntime.EffectiveMemoryMiB(kind, a.MemoryMiB))
		// Saturate at the signed 64-bit maximum. A wrapped sum would look
		// like free capacity, and a saturated one still exceeds any limit
		// that a positive request leaves free.
		usage.diskGiB = saturatingAdd(usage.diskGiB, a.DiskGiB)
		if a.GuestOS == ownsandv1.GuestOs_GUEST_OS_MACOS {
			usage.macOSGuests++
		}
	}
	switch {
	case vcpu+int64(vcpus) > min(validate.EffectiveVCPULimit(commandLimits), validate.EffectiveVCPULimit(currentLimits)):
		return usage, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "device vCPU limit reached")
	case vmruntime.EffectiveMemoryMiB(kind, memoryMiB) > remainingMemory:
		return usage, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, "device memory limit reached")
	}
	return usage, nil
}

// saturatingAdd returns a+b, or math.MaxInt64 when the sum of a non-negative a
// and a positive b does not fit in a signed 64-bit integer.
func saturatingAdd(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func validateCreate(cmd *ownsandv1.CreateSandboxCommand) error {
	if err := validate.UUIDv7("sandbox_id", cmd.GetSandboxId()); err != nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "%v", err)
	}
	if err := validate.Resources(cmd.GetResources()); err != nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "%v", err)
	}
	if err := validate.TTL(cmd.GetIdleTtl(), cmd.GetMaxTtl()); err != nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "%v", err)
	}
	if cmd.GetMaxTtl() == nil {
		// Without a maximum lifetime there is no deadline to enforce. Reject a
		// command that names one instead of guessing which field is right.
		if cmd.GetMaxDeadline() != nil {
			return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "max_deadline requires max_ttl")
		}
	} else if cmd.GetMaxDeadline() == nil || cmd.GetMaxDeadline().CheckValid() != nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "max_deadline is required")
	}
	switch cmd.GetNetworkMode() {
	case ownsandv1.NetworkMode_NETWORK_MODE_OUTBOUND, ownsandv1.NetworkMode_NETWORK_MODE_NONE:
	default:
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "network_mode is required")
	}
	if cmd.GetGuestOs() == ownsandv1.GuestOs_GUEST_OS_UNSPECIFIED {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "guest_os is required")
	}
	if cmd.GetSource() == nil {
		return cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT, "source is required")
	}
	return nil
}

// existingCreateLocked handles a create for an id that already has a record.
// found is false when the id is unknown. A deleted or terminal record yields a
// failed-precondition error except for a maximum TTL end. A live record
// or maximum TTL end yields its current entry. The caller must hold m.mu.
func (m *Manager) existingCreateLocked(id string) (entry *ownsandv1.SandboxStateEntry, err error, found bool) {
	sb, ok := m.sandboxes[id]
	if !ok {
		if _, pending := m.cleanupPending[id]; pending {
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox cleanup is pending"), true
		}
		return nil, nil, false
	}
	entry = sb.rec.Entry(m.epoch)
	if sb.rec.EndReason == ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED {
		return entry, nil, true
	}
	if sb.rec.DeleteMarker || sb.rec.Terminal() {
		return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "sandbox was deleted before it was created"), true
	}
	return entry, nil, true
}

// Create runs a create command. It returns the sandbox entry and, when the
// create was rejected or failed, an error.
func (m *Manager) Create(ctx context.Context, cmd *ownsandv1.CreateSandboxCommand) (*ownsandv1.SandboxStateEntry, error) {
	return m.ReceiveCreate(cmd)(ctx)
}

// ReceiveCreate records a valid create in receive order and returns its
// worker. The receipt only affects state reports. The worker still checks
// admission before saving a sandbox or starting a VM.
func (m *Manager) ReceiveCreate(cmd *ownsandv1.CreateSandboxCommand) func(context.Context) (*ownsandv1.SandboxStateEntry, error) {
	if err := validateCreate(cmd); err != nil {
		return func(context.Context) (*ownsandv1.SandboxStateEntry, error) { return nil, err }
	}
	id := cmd.GetSandboxId()
	m.mu.Lock()
	var pending *pendingSandboxCreate
	if _, cleanup := m.cleanupPending[id]; !cleanup && !m.removing && m.sandboxes[id] == nil {
		if m.pendingCreates == nil {
			m.pendingCreates = make(map[string]*pendingSandboxCreate)
		}
		pending = m.pendingCreates[id]
		if pending == nil {
			pending = &pendingSandboxCreate{}
			m.pendingCreates[id] = pending
		}
		pending.receipts++
	}
	m.mu.Unlock()
	return func(ctx context.Context) (*ownsandv1.SandboxStateEntry, error) {
		if pending != nil {
			defer m.releaseCreateReceipt(id, pending)
		}
		return m.create(ctx, cmd)
	}
}

func (m *Manager) releaseCreateReceipt(id string, pending *pendingSandboxCreate) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// A record may already have replaced this receipt. In that case its
	// worker must leave any newer receipt for the same ID alone.
	if m.pendingCreates[id] == pending {
		pending.receipts--
		if pending.receipts == 0 {
			delete(m.pendingCreates, id)
		}
	}
}

func (m *Manager) create(ctx context.Context, cmd *ownsandv1.CreateSandboxCommand) (*ownsandv1.SandboxStateEntry, error) {
	id := cmd.GetSandboxId()
	// The zero time means that the sandbox has no maximum lifetime.
	var deadline time.Time
	if d := cmd.GetMaxDeadline(); d != nil {
		deadline = d.AsTime()
	}
	m.mu.Lock()
	if entry, err, found := m.existingCreateLocked(id); found {
		m.mu.Unlock()
		return entry, err
	}
	gate := m.gate
	m.mu.Unlock()
	release := func() {}
	expired := deadlinePassed(deadline, m.now())
	if gate != nil && !expired {
		r, err := gate.BeginCreate()
		if err != nil {
			return nil, err
		}
		release = r
	}
	defer release()

	m.mu.Lock()
	// The gate may block with m.mu released, so a concurrent delete (marker or
	// terminal record) or a duplicate create may have recorded this id. Repeat
	// the existence check before any limit check, record write or VM start.
	if entry, err, found := m.existingCreateLocked(id); found {
		m.mu.Unlock()
		return entry, err
	}
	// Removal sets the fence under m.mu before it takes the inventory.
	// Hold the lock through registration so removal can find every create
	// admitted before the fence.
	if m.removing {
		m.mu.Unlock()
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "device removal is in progress")
	}
	expired = expired || deadlinePassed(deadline, m.now())
	if !expired {
		if err := m.checkLimitsLocked(cmd); err != nil {
			m.mu.Unlock()
			return nil, err
		}
	}
	spec := vmruntime.Spec{
		SandboxID:            id,
		Dir:                  m.st.Path(store.VMsDir, id),
		Resources:            cmd.GetResources(),
		NetworkMode:          cmd.GetNetworkMode(),
		GuestOS:              cmd.GetGuestOs(),
		MemoryRestoreAllowed: cmd.GetMemoryRestoreAllowed(),
	}
	var snapshotID string
	switch src := cmd.GetSource().(type) {
	case *ownsandv1.CreateSandboxCommand_BaseImage:
		spec.BaseImage = src.BaseImage
	case *ownsandv1.CreateSandboxCommand_SnapshotId:
		snapshotID = src.SnapshotId
		if expired {
			break
		}
		snap, ok := m.snapshots[src.SnapshotId]
		if !ok || !snap.usable() {
			m.mu.Unlock()
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, "snapshot is not ready on this device")
		}
		spec.Snapshot = &vmruntime.SnapshotSource{SnapshotID: src.SnapshotId, Dir: snap.dir, HasMemoryState: snap.rec.HasMemoryState, Resources: snap.resources()}
		// The create reads the snapshot content; a snapshot delete waits.
		snap.users++
		defer m.snapshotReleaser(snap)()
	}
	now := m.now()
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sb := &sandbox{createCancel: cancel, rec: Record{
		SandboxID:   id,
		State:       ownsandv1.SandboxState_SANDBOX_STATE_CREATING,
		VCPUCount:   cmd.GetResources().GetVcpuCount(),
		MemoryMiB:   cmd.GetResources().GetMemoryMib(),
		DiskGiB:     cmd.GetResources().GetDiskGib(),
		NetworkMode: cmd.GetNetworkMode(),
		GuestOS:     cmd.GetGuestOs(),
		BaseImage:   spec.BaseImage,
		CreateTime:  now,
		MaxDeadline: deadline,
		IdleTTL:     cmd.GetIdleTtl().AsDuration(),
	}}
	// The control plane reserved the sandbox at cmd.create_time with an idle
	// deadline of create_time + idle_ttl. Remember it for the first RUNNING
	// publication without enforcing it while the sandbox is CREATING.
	if ct := cmd.GetCreateTime(); ct.IsValid() && sb.rec.IdleTTL > 0 {
		sb.rec.InitialIdleDeadline = ct.AsTime().Add(sb.rec.IdleTTL)
	}
	sb.rec.SnapshotID = snapshotID
	if expired || deadlinePassed(deadline, now) {
		sb.rec.State = ownsandv1.SandboxState_SANDBOX_STATE_DELETED
		sb.rec.EndReason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	}
	sb.cmdMu.Lock()
	defer sb.cmdMu.Unlock()
	m.sandboxes[id] = sb
	err := m.commitLocked(&sb.rec, func(*Record) {})
	if err != nil {
		// The record was never saved and no VM exists yet. Unpublish the
		// in-memory sandbox so that it does not count against the limits,
		// keep the agent busy or appear in state reports, and so that a
		// retry of the same command can create the sandbox.
		delete(m.sandboxes, id)
	} else {
		delete(m.pendingCreates, id)
	}
	outbox := m.outbox
	entry := sb.rec.Entry(m.epoch)
	m.mu.Unlock()
	if err != nil {
		m.logger.Error("sandbox record failed", "sandbox_id", id, "error", err)
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the sandbox")
	}
	if entry.GetState() == ownsandv1.SandboxState_SANDBOX_STATE_DELETED {
		m.sendUpdate(outbox, ownsandv1.SandboxState_SANDBOX_STATE_UNSPECIFIED, entry)
		return entry, nil
	}
	if outbox != nil {
		outbox.SendSandboxUpdate(entry)
	}
	m.logger.Info("sandbox creating", "sandbox_id", id, "vcpu_count", sb.rec.VCPUCount, "memory_mib", sb.rec.MemoryMiB, "disk_gib", sb.rec.DiskGiB, "network_mode", sb.rec.NetworkMode.String())

	if deadlinePassed(deadline, m.now()) {
		return m.endExpiredCreate(sb, false)
	}
	vm, err := m.rt.Create(cctx, spec)
	if err != nil {
		m.logger.Warn("sandbox create failed", "sandbox_id", id, "error", err)
		m.mu.Lock()
		if m.removing || sb.ending || sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_CREATING {
			// The operation that took over the sandbox handles its end.
			entry, err := m.interruptedCreateLocked(sb)
			m.mu.Unlock()
			return entry, err
		}
		if deadlinePassed(deadline, m.now()) {
			m.mu.Unlock()
			return m.endExpiredCreate(sb, false)
		}
		// The runtime cleans up a failed create itself, but a runtime whose
		// stop failed keeps the VM handle and files. Tick retries the stop
		// until the runtime Delete succeeds.
		m.cleanupPending[id] = cleanupFromFailedCreate
		m.retained[id] = allocationOf(&sb.rec)
		sb.createCleanupTracked = true
		entry, saveErr := m.commitCreateFailureLocked(sb)
		outbox := m.outbox
		m.mu.Unlock()
		if saveErr != nil {
			m.logger.Warn("save failed sandbox create; retrying on a later tick", "sandbox_id", id, "error", saveErr)
			return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the failed create")
		}
		m.sendUpdate(outbox, ownsandv1.SandboxState_SANDBOX_STATE_CREATING, entry)
		code := ownsandv1.ErrorCode_ERROR_CODE_INTERNAL
		if errors.Is(err, vmruntime.ErrUnsupported) {
			code = ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION
		}
		if sizeErr, ok := errors.AsType[*vmruntime.DiskSizeError](err); ok {
			// Only the two sizes are safe to report: the error text of a
			// runtime can carry host paths.
			return entry, cmdErr(code, "the sandbox disk needs at least %d GiB, not the requested %d GiB",
				sizeErr.RequiredGiB, sizeErr.RequestedGiB)
		}
		return entry, cmdErr(code, "sandbox VM could not start")
	}
	guest := guestclient.New(vm.Dial)
	m.mu.Lock()
	sb.vm, sb.guest, sb.createCancel = vm, guest, nil
	m.mu.Unlock()
	// Supervise the VM before the fallible running save: when the save fails,
	// the VM still runs, and its later exit must end the record.
	go m.watchVM(sb, vm)
	return m.publishRunning(ctx, sb, vm)
}

// interruptedCreateLocked returns the reply of a create whose sandbox another
// operation marked as ending first: the current entry with ABORTED. The
// control plane keeps its state for that code, and the end that took over
// reports its result through state updates. The caller holds m.mu.
func (m *Manager) interruptedCreateLocked(sb *sandbox) (*ownsandv1.SandboxStateEntry, error) {
	message := "sandbox was deleted while it was being created"
	if sb.createExpiryClaimed && !m.removing {
		message = "sandbox reached its maximum lifetime while it was being created"
	}
	return sb.rec.Entry(m.epoch), cmdErr(ownsandv1.ErrorCode_ERROR_CODE_ABORTED, "%s", message)
}

// endExpiredCreate ends an expired startup while the caller holds sb.cmdMu.
// savedRunning reports that the caller has already saved an unpublished
// RUNNING record over the last published CREATING record. When the first
// expiry commit then fails, the unpublished record stays on disk, so
// endExpiredCreate saves the published CREATING record again. The durable
// record, the state report and the reply then agree, and a restart before the
// retry cannot use the unpublished revision or idle deadline.
func (m *Manager) endExpiredCreate(sb *sandbox, savedRunning bool) (*ownsandv1.SandboxStateEntry, error) {
	m.mu.Lock()
	if m.removing || sb.ending || m.sandboxes[sb.rec.SandboxID] != sb {
		// The operation that took over owns the record and commits its own end.
		entry, err := m.interruptedCreateLocked(sb)
		m.mu.Unlock()
		return entry, err
	}
	sb.ending = true
	previous := sb.rec.Entry(m.epoch)
	m.mu.Unlock()
	reason := ownsandv1.SandboxEndReason_SANDBOX_END_REASON_MAX_TTL_EXPIRED
	entry, err := m.endLocked(context.Background(), sb, finalStateFor(reason), reason)
	if err != nil {
		m.logger.Error("end expired sandbox create failed; retrying on a later tick", "sandbox_id", sb.rec.SandboxID, "error", err)
		if savedRunning {
			m.mu.Lock()
			m.restorePublishedCreatingLocked(sb, previous.GetRevision().GetCounter())
			m.mu.Unlock()
		}
		// Tick can retry from the last saved state. Report that state so the
		// control plane can still apply the later TTL end.
		return previous, nil
	}
	return entry, nil
}

// restorePublishedCreatingLocked saves the published CREATING record again
// after a create saved an unpublished RUNNING record that it could not
// publish. It does nothing when the record has moved on from the published
// revision, because a later commit has then replaced the unpublished one. The
// caller holds m.mu. When the save fails, the unpublished record stays on disk
// until the retry of the expiry commit replaces it with DELETING.
func (m *Manager) restorePublishedCreatingLocked(sb *sandbox, publishedRevision uint64) {
	if m.removing || m.sandboxes[sb.rec.SandboxID] != sb ||
		sb.rec.State != ownsandv1.SandboxState_SANDBOX_STATE_CREATING || sb.rec.Revision != publishedRevision {
		return
	}
	if err := m.saveRecordLocked(&sb.rec); err != nil {
		m.logger.Error("restore published creating record after expired create failed; the unpublished running record stays saved until the expiry retry", "sandbox_id", sb.rec.SandboxID, "revision", sb.rec.Revision, "error", err)
	}
}

// commitCreateFailureLocked keeps the saved CREATING record visible until
// the cleanup marker and failed-create transition commit. The caller holds
// m.mu and checks that the failed create still owns the sandbox.
func (m *Manager) commitCreateFailureLocked(sb *sandbox) (*ownsandv1.SandboxStateEntry, error) {
	rec := sb.rec
	if err := m.st.SaveSandboxCleanup(rec.SandboxID, allocationOf(&rec)); err != nil {
		return nil, fmt.Errorf("save sandbox cleanup marker: %w", err)
	}
	if err := m.commitLocked(&rec, func(r *Record) {
		r.State = ownsandv1.SandboxState_SANDBOX_STATE_FAILED
		r.EndReason = ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED
	}); err != nil {
		return nil, err
	}
	sb.rec.State, sb.rec.EndReason = rec.State, rec.EndReason
	sb.rec.Revision, sb.rec.Acked = rec.Revision, rec.Acked
	return sb.rec.Entry(m.epoch), nil
}

// publishRunning records and reports RUNNING for a sandbox whose VM started.
// The caller holds sb.cmdMu. A failed commit is recoverable, because the VM
// runs and a repeated create command would only get the existing creating
// record: it tries the commit up to m.runningAttempts times with a growing
// wait. On failure, the last saved CREATING record stays visible until a
// retry saves RUNNING with a new revision.
//
// Device removal, a delete or a TTL end that took over keeps control of
// teardown. The create releases sb.cmdMu without publishing RUNNING.
// If the maximum deadline passes, the create ends the sandbox as expired.
// If the VM has exited before an attempt or during a successful save (the
// saved RUNNING record then stays unpublished), the attempts run out, or the
// context ends before a retry, the create claims teardown if it still owns
// the sandbox and cleans it up as CREATE_FAILED. If teardown fails, the manager
// clears sb.ending and keeps tracking the sandbox and its VM so that a TTL
// tick, a delete or the VM exit can end it later.
func (m *Manager) publishRunning(ctx context.Context, sb *sandbox, vm vmruntime.VM) (*ownsandv1.SandboxStateEntry, error) {
	id := sb.rec.SandboxID
	attempts := max(m.runningAttempts, 1)
	ownsCreateLocked := func() bool {
		return !m.removing && m.sandboxes[id] == sb && !sb.ending &&
			sb.rec.State == ownsandv1.SandboxState_SANDBOX_STATE_CREATING
	}
	var lastErr error
	// savedUnpublished reports that a RUNNING record was saved but not
	// published: the VM exited during the save, or the save that renews an
	// expired idle deadline failed.
	savedUnpublished := false
	publishedRevision := sb.rec.Revision
publish:
	for attempt := 1; attempt <= attempts; attempt++ {
		m.mu.Lock()
		if !ownsCreateLocked() {
			m.mu.Unlock()
			lastErr = errSandboxGone
			break
		}
		if deadlinePassed(sb.rec.MaxDeadline, m.now()) {
			m.mu.Unlock()
			return m.endExpiredCreate(sb, savedUnpublished)
		}
		if attempt > 1 && ctx.Err() != nil {
			m.mu.Unlock()
			break
		}
		// The exit watcher cannot end the sandbox while Create holds sb.cmdMu.
		select {
		case <-vm.Exited():
			m.mu.Unlock()
			lastErr = errors.New("sandbox VM exited before the running record was published")
			break publish
		default:
		}
		rec := sb.rec
		stage, err := m.commitRecordLocked(&rec, func(r *Record) {
			r.State = ownsandv1.SandboxState_SANDBOX_STATE_RUNNING
			r.RestorePath = vm.RestorePath()
			r.IdleDeadline = m.now().Add(r.IdleTTL)
			// The first RUNNING report keeps the reservation-based
			// deadline while it is still in the future. A passed
			// deadline, or one beyond now + IdleTTL because of clock skew,
			// keeps the now + IdleTTL behavior.
			if initial := r.InitialIdleDeadline; !initial.IsZero() && m.now().Before(initial) && !initial.After(r.IdleDeadline) {
				r.IdleDeadline = initial
			}
			r.InitialIdleDeadline = time.Time{}
		})
		if err == nil {
			if m.afterRunningSave != nil {
				m.afterRunningSave()
			}
			// A slow save can cross a deadline, so keep RUNNING private until
			// the checks below allow publication. The saved RUNNING record is
			// not published, so a failed expiry commit restores the published
			// CREATING record.
			for renewed := false; ; renewed = true {
				if deadlinePassed(sb.rec.MaxDeadline, m.now()) {
					m.mu.Unlock()
					return m.endExpiredCreate(sb, true)
				}
				// The exit watcher waits for sb.cmdMu, which Create holds, so a
				// VM that exited during the save is still unreported. Do not
				// publish RUNNING for it: fail the create through the normal
				// create-failure path below. The saved RUNNING record stays
				// unpublished, and a failed teardown restores the published
				// CREATING record.
				select {
				case <-vm.Exited():
					m.mu.Unlock()
					lastErr = errors.New("sandbox VM exited while the running record was saved")
					savedUnpublished = true
					break publish
				default:
				}
				// The idle deadline passed during the save, so the next tick
				// would end the sandbox before it had any idle time. Save the
				// same revision again with an idle TTL from now. Only once:
				// an idle TTL that is shorter than a save must not loop.
				if renewed || !deadlinePassed(rec.IdleDeadline, m.now()) {
					break
				}
				rec.IdleDeadline = m.now().Add(rec.IdleTTL)
				if err = m.saveRecordLocked(&rec); err != nil {
					stage, savedUnpublished = recordCommitSave, true
					break
				}
			}
		}
		if err == nil {
			sb.rec.State, sb.rec.RestorePath, sb.rec.IdleDeadline = rec.State, rec.RestorePath, rec.IdleDeadline
			sb.rec.InitialIdleDeadline = rec.InitialIdleDeadline
			sb.rec.Revision, sb.rec.Acked = rec.Revision, rec.Acked
			entry := sb.rec.Entry(m.epoch)
			// Queue the update before removal can take ownership.
			m.sendUpdate(m.outbox, ownsandv1.SandboxState_SANDBOX_STATE_CREATING, entry)
			m.mu.Unlock()
			return entry, nil
		}
		m.mu.Unlock()
		lastErr = err
		willRetry := attempt < attempts && ctx.Err() == nil
		m.logger.Error("sandbox running record failed", "sandbox_id", id, "failed_stage", stage, "attempt", attempt, "max_attempts", attempts, "will_retry", willRetry, "error", err)
		if m.onRunningCommitFailed != nil {
			m.onRunningCommitFailed(attempt, willRetry)
		}
		if !willRetry {
			break
		}
		select {
		case <-time.After(m.runningBackoff * time.Duration(attempt)):
		case <-ctx.Done():
		case <-m.removalStarted:
		}
	}
	// Removal or Tick can claim teardown while the create holds sb.cmdMu.
	m.mu.Lock()
	if errors.Is(lastErr, errSandboxGone) || !ownsCreateLocked() {
		entry, err := m.interruptedCreateLocked(sb)
		m.mu.Unlock()
		m.logger.Warn("sandbox ended during its create; the end stops the VM", "sandbox_id", id)
		return entry, err
	}
	if deadlinePassed(sb.rec.MaxDeadline, m.now()) {
		m.mu.Unlock()
		return m.endExpiredCreate(sb, savedUnpublished)
	}
	sb.ending = true
	m.mu.Unlock()
	m.logger.Error("sandbox running record could not be published; ending the sandbox", "sandbox_id", id, "error", lastErr)
	entry, err := m.endLocked(context.Background(), sb, ownsandv1.SandboxState_SANDBOX_STATE_FAILED, ownsandv1.SandboxEndReason_SANDBOX_END_REASON_CREATE_FAILED)
	if err != nil {
		// endLocked cleared sb.ending: the sandbox and its VM stay tracked.
		m.logger.Error("end of the sandbox after a failed running record failed; the sandbox stays tracked for a retry", "sandbox_id", id, "error", err)
		if savedUnpublished {
			// Keep the durable record equal to the published CREATING record,
			// so a restart cannot use the unpublished RUNNING revision.
			m.mu.Lock()
			m.restorePublishedCreatingLocked(sb, publishedRevision)
			m.mu.Unlock()
		}
		return nil, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the sandbox")
	}
	return entry, cmdErr(ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "agent could not record the sandbox; the sandbox was stopped")
}
