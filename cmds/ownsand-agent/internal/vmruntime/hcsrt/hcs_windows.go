// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
	"golang.org/x/sys/windows"
)

// This file binds the Host Compute Service API of computecore.dll
// (https://learn.microsoft.com/en-us/virtualization/api/hcs/overview).
// github.com/Microsoft/hcsshim keeps its schema-v2 types and its HCS calls
// in internal packages, and its public API creates schema-v1 containers
// only, so the runtime calls the documented C API directly.

var (
	modComputeCore = windows.NewLazySystemDLL("computecore.dll")

	procHcsGrantVmAccess              = modComputeCore.NewProc("HcsGrantVmAccess")
	procHcsCreateOperation            = modComputeCore.NewProc("HcsCreateOperation")
	procHcsCloseOperation             = modComputeCore.NewProc("HcsCloseOperation")
	procHcsWaitForOperationResult     = modComputeCore.NewProc("HcsWaitForOperationResult")
	procHcsCreateComputeSystem        = modComputeCore.NewProc("HcsCreateComputeSystem")
	procHcsOpenComputeSystem          = modComputeCore.NewProc("HcsOpenComputeSystem")
	procHcsCloseComputeSystem         = modComputeCore.NewProc("HcsCloseComputeSystem")
	procHcsStartComputeSystem         = modComputeCore.NewProc("HcsStartComputeSystem")
	procHcsPauseComputeSystem         = modComputeCore.NewProc("HcsPauseComputeSystem")
	procHcsResumeComputeSystem        = modComputeCore.NewProc("HcsResumeComputeSystem")
	procHcsTerminateComputeSystem     = modComputeCore.NewProc("HcsTerminateComputeSystem")
	procHcsEnumerateComputeSystems    = modComputeCore.NewProc("HcsEnumerateComputeSystems")
	procHcsGetComputeSystemProperties = modComputeCore.NewProc("HcsGetComputeSystemProperties")
	procHcsSetComputeSystemCallback   = modComputeCore.NewProc("HcsSetComputeSystemCallback")
	procHcsSaveComputeSystem          = modComputeCore.NewProc("HcsSaveComputeSystem")
	procHcsCreateEmptyRuntimeState    = modComputeCore.NewProc("HcsCreateEmptyRuntimeStateFile")
)

// HCS_EVENT_TYPE values (ComputeDefs.h).
const (
	hcsEventSystemExited      = 0x00000001
	hcsEventServiceDisconnect = 0x02000000
)

// HRESULTs of the HCS. computecore.dll returns the HCS_E_* values of
// winerror.h (0x8037....); the 0xc037.... forms are the vmcompute.dll
// values that hcsshim internal/hcs/errors.go names, kept in case a Windows
// build returns them.
const (
	hrSystemNotFound          = 0x8037010e // HCS_E_SYSTEM_NOT_FOUND
	hrSystemAlreadyStopped    = 0x80370110 // HCS_E_SYSTEM_ALREADY_STOPPED
	hrVmcomputeNotFound       = 0xc037010e
	hrVmcomputeAlreadyStopped = 0xc0370110
	hrSharingViolation        = 0x80070020 // HRESULT_FROM_WIN32(ERROR_SHARING_VIOLATION)
	// hrOperationTimeout is HCS_E_OPERATION_TIMEOUT, which
	// HcsWaitForOperationResult returns when the operation did not finish in
	// the wait time (HCS HRESULT reference of Microsoft Learn).
	hrOperationTimeout = 0x80370118 // HCS_E_OPERATION_TIMEOUT
)

// hcsOperationTimeout bounds one HCS operation.
const hcsOperationTimeout = 2 * time.Minute

// hcsError is a failed HCS call with its HRESULT and the error document of
// the operation result, if any.
type hcsError struct {
	op     string
	hr     uint32
	result string
	// waited is true when HcsWaitForOperationResult returned the error, so the
	// HCS accepted the call. An error from the call itself means that the HCS
	// rejected it and started nothing.
	waited bool
}

func (e *hcsError) Error() string {
	msg := fmt.Sprintf("hcsrt: %s: HRESULT %#08x (%v)", e.op, e.hr, windows.Errno(e.hr))
	if e.result != "" {
		var doc struct {
			Error        int32
			ErrorMessage string
		}
		if json.Unmarshal([]byte(e.result), &doc) == nil && doc.ErrorMessage != "" {
			return msg + ": " + doc.ErrorMessage
		}
		return msg + ": " + e.result
	}
	return msg
}

// isNotFoundOrStopped reports an error of a call on a compute system that
// is gone or stopped already.
func isNotFoundOrStopped(err error) bool {
	var he *hcsError
	if !errors.As(err, &he) {
		return false
	}
	switch he.hr {
	case hrSystemNotFound, hrSystemAlreadyStopped, hrVmcomputeNotFound, hrVmcomputeAlreadyStopped:
		return true
	}
	return false
}

// deadlineAfterStartError is the error of an HCS call that the HCS accepted
// but whose caller deadline ended before the wait could start. It matches
// context.DeadlineExceeded, as a deadline that ended before the call does,
// but the operation is running: its outcome is unconfirmed.
type deadlineAfterStartError struct{ op string }

func (e *deadlineAfterStartError) Error() string {
	return fmt.Sprintf("hcsrt: %s: %v after the call started", e.op, context.DeadlineExceeded)
}

func (e *deadlineAfterStartError) Unwrap() error { return context.DeadlineExceeded }

// isOperationTimeout reports that the wait for a submitted HCS operation
// timed out, or that the caller deadline ended after the HCS accepted the
// call. The operation may still finish after the wait ended, because closing
// the operation handle does not cancel it, so its outcome is unconfirmed.
func isOperationTimeout(err error) bool {
	var started *deadlineAfterStartError
	if errors.As(err, &started) {
		return true
	}
	var he *hcsError
	return errors.As(err, &he) && he.waited && he.hr == hrOperationTimeout
}

// transitionError marks the error of a pause or resume whose wait timed out
// as vmruntime.ErrStateUncertain. Any other error is a definite outcome of
// the HCS and stays unchanged. This covers the wait that ends at the caller
// deadline of hcsRunWithin and a deadline that ends after the call started.
// A deadline that ended before the call is definite: the HCS got no call.
func transitionError(err error) error {
	if isOperationTimeout(err) {
		return fmt.Errorf("%w after %w", vmruntime.ErrStateUncertain, err)
	}
	return err
}

func failed(hr uintptr) bool { return int32(uint32(hr)) < 0 }

// takeString converts and frees a result document that the HCS allocated.
func takeString(p *uint16) string {
	if p == nil {
		return ""
	}
	s := windows.UTF16PtrToString(p)
	_, _ = windows.LocalFree(windows.Handle(unsafe.Pointer(p)))
	return s
}

// utf16 converts s for a call; an empty string is a NULL pointer.
func utf16(s string) (*uint16, error) {
	if s == "" {
		return nil, nil
	}
	return windows.UTF16PtrFromString(s)
}

// hcsLoad reports whether computecore.dll and its functions exist.
func hcsLoad() error {
	if err := modComputeCore.Load(); err != nil {
		return err
	}
	return procHcsSetComputeSystemCallback.Find()
}

// hcsLoadMemoryState reports whether computecore.dll has the functions of the
// memory-state pause. Microsoft documents both from Windows 10 version 1809
// and Windows Server 2019.
func hcsLoadMemoryState() error {
	if err := hcsLoad(); err != nil {
		return err
	}
	if err := procHcsSaveComputeSystem.Find(); err != nil {
		return err
	}
	return procHcsCreateEmptyRuntimeState.Find()
}

// hcsRunWithin runs one asynchronous HCS call: call starts it on a new
// operation and hcsRunWithin waits for its result document. A zero deadline
// keeps the default hcsOperationTimeout. A deadline that has passed starts no
// native call and returns context.DeadlineExceeded; otherwise the wait ends at
// the deadline or at hcsOperationTimeout, whichever is first.
func hcsRunWithin(name string, deadline time.Time, call func(op uintptr) uintptr) (string, error) {
	doc, _, err := hcsRunOperation(name, deadline, false, call)
	return doc, err
}

// hcsRunOperation is hcsRunWithin that can keep the operation of a call whose
// outcome is unconfirmed. When keepOnTimeout is true and the HCS accepted the
// call but the wait ended without a result (isOperationTimeout), the operation
// stays open and its handle is returned, so a later hcsWaitOperation can learn
// the result. The caller then owns the handle and closes it with
// HcsCloseOperation. In every other case the returned handle is zero and the
// operation is closed.
func hcsRunOperation(name string, deadline time.Time, keepOnTimeout bool, call func(op uintptr) uintptr) (doc string, kept uintptr, err error) {
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return "", 0, context.DeadlineExceeded
	}
	op, _, e := procHcsCreateOperation.Call(0, 0)
	if op == 0 {
		return "", 0, fmt.Errorf("hcsrt: HcsCreateOperation: %w", e)
	}
	keep := false
	defer func() {
		if !keep {
			procHcsCloseOperation.Call(op)
		}
	}()
	if hr := call(op); failed(hr) {
		return "", 0, &hcsError{op: name, hr: uint32(hr)}
	}
	timeout := hcsOperationTimeout
	if !deadline.IsZero() {
		timeout = min(timeout, time.Until(deadline))
		if timeout <= 0 {
			// The HCS accepted the call above, so the operation can still
			// finish although no wait ran.
			err := &deadlineAfterStartError{op: name}
			keep = keepOnTimeout
			if keep {
				kept = op
			}
			return "", kept, err
		}
	}
	doc, err = hcsWaitOperation(name, op, timeout)
	if err != nil && keepOnTimeout && isOperationTimeout(err) {
		keep, kept = true, op
	}
	return doc, kept, err
}

// hcsWaitOperation waits at most timeout for the result of the operation op
// and returns its result document. The error of a wait that ends without a
// result matches isOperationTimeout.
func hcsWaitOperation(name string, op uintptr, timeout time.Duration) (string, error) {
	var result *uint16
	hr, _, _ := procHcsWaitForOperationResult.Call(op, uintptr(timeout/time.Millisecond), uintptr(unsafe.Pointer(&result)))
	doc := takeString(result)
	if failed(hr) {
		return "", &hcsError{op: name, hr: uint32(hr), result: doc, waited: true}
	}
	return doc, nil
}

// hcsNative groups the native operation calls of hcsRunContext. Tests replace
// nativeOperations to run the wait without an HCS.
type hcsNative struct {
	// create returns a new operation handle.
	create func() (uintptr, error)
	// close releases the operation handle. hcsRunContext calls it once per
	// created operation.
	close func(op uintptr)
	// wait waits at most timeout on op and returns the HRESULT and result
	// document of that wait.
	wait func(op uintptr, timeout time.Duration) opWaitResult
	// now is the clock of the wait budget and of the context deadline check.
	now func() time.Time
}

// nativeOperations is the production hcsNative.
var nativeOperations = hcsNative{
	create: func() (uintptr, error) {
		op, _, e := procHcsCreateOperation.Call(0, 0)
		if op == 0 {
			return 0, fmt.Errorf("hcsrt: HcsCreateOperation: %w", e)
		}
		return op, nil
	},
	close: func(op uintptr) { procHcsCloseOperation.Call(op) },
	wait: func(op uintptr, timeout time.Duration) opWaitResult {
		var result *uint16
		hr, _, _ := procHcsWaitForOperationResult.Call(op, uintptr(timeout/time.Millisecond), uintptr(unsafe.Pointer(&result)))
		return opWaitResult{doc: takeString(result), hr: uint32(hr)}
	},
	now: time.Now,
}

// hcsRunTimeout is hcsRunWithin with its own wait limit, for an operation whose
// duration grows with the VM memory and can exceed hcsOperationTimeout. The
// error of a wait that ends without a result matches isOperationTimeout.
func hcsRunTimeout(name string, timeout time.Duration, call func(op uintptr) uintptr) error {
	native := nativeOperations
	op, err := native.create()
	if err != nil {
		return err
	}
	defer native.close(op)
	if hr := call(op); failed(hr) {
		return &hcsError{op: name, hr: uint32(hr)}
	}
	if res := native.wait(op, timeout); failed(uintptr(res.hr)) {
		return &hcsError{op: name, hr: res.hr, result: res.doc, waited: true}
	}
	return nil
}

// hcsRunContext is hcsRunWithin that observes ctx. It starts no native call
// when ctx ended before the call or while the operation handle was prepared.
// Otherwise it waits on the one operation in slices of opWaitInterval and
// returns the context error when ctx ends between slices, so a canceled caller
// is held for at most one slice. The operation handle is closed once on every
// exit. The total wait keeps the hcsOperationTimeout of hcsRunWithin, and the
// final timeout is an hcsError that keeps the last HCS diagnostic document.
//
// HcsCancelOperation returns E_NOTIMPL, so the operation itself keeps running
// after the context ends; callers use it only for read-only queries.
func hcsRunContext(ctx context.Context, name string, call func(op uintptr) uintptr) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	native := nativeOperations
	op, err := native.create()
	if err != nil {
		return "", err
	}
	defer native.close(op)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if hr := call(op); failed(hr) {
		return "", &hcsError{op: name, hr: uint32(hr)}
	}
	res, err := waitOperationContext(ctx, func(timeout time.Duration) opWaitResult {
		return native.wait(op, timeout)
	}, native.now, opWaitInterval, hcsOperationTimeout, hrOperationTimeout)
	if err != nil {
		return "", err
	}
	if failed(uintptr(res.hr)) {
		return "", &hcsError{op: name, hr: res.hr, result: res.doc, waited: true}
	}
	return res.doc, nil
}

// pendingCreate is an HcsCreateComputeSystem call that the HCS accepted but
// whose wait ended without a result. Closing the operation handle does not
// cancel the create, so the compute system may still appear. The runtime keeps
// the pending create with the system it tracks and stops treating the VM as
// absent only after settle reports a definite result.
type pendingCreate struct {
	// waitFn waits at most timeout for the result of the create and returns
	// its error. The native binding waits on the operation; tests replace it.
	waitFn func(timeout time.Duration) error
	// releaseFn releases the native operation once the result is definite.
	releaseFn   func()
	releaseOnce sync.Once
}

func newPendingCreate(op uintptr) *pendingCreate {
	return &pendingCreate{
		waitFn: func(timeout time.Duration) error {
			_, err := hcsWaitOperation("HcsCreateComputeSystem", op, timeout)
			return err
		},
		releaseFn: func() { procHcsCloseOperation.Call(op) },
	}
}

func (p *pendingCreate) release() {
	p.releaseOnce.Do(func() {
		if p.releaseFn != nil {
			p.releaseFn()
		}
	})
}

// settle waits at most timeout for the result of the create. created reports
// that the HCS created the compute system. A definite failure of the create
// returns created false and no error: no compute system exists. A wait that
// ends without a result, or any error that is not a failure result of the
// HCS, returns the error and keeps the create pending.
func (p *pendingCreate) settle(timeout time.Duration) (created bool, err error) {
	err = p.waitFn(timeout)
	if err == nil {
		p.release()
		return true, nil
	}
	var he *hcsError
	if errors.As(err, &he) && he.waited && !isOperationTimeout(err) {
		p.release()
		return false, nil
	}
	return false, err
}

// system is an open compute system handle.
type system struct {
	systemExit
	handle         uintptr
	disconnectOnce sync.Once
	closeOnce      sync.Once
	cbKey          uintptr
	terminateFn    func() error
	// pauseFn and resumeFn replace the HCS pause and resume calls in tests,
	// so they need no Hyper-V VM; their errors are classified like the errors
	// of the real calls. They receive the deadline that pause and resume pass
	// to the native wait. They are nil in production.
	pauseFn  func(deadline time.Time) error
	resumeFn func(deadline time.Time) error
	// saveFn replaces HcsSaveComputeSystem in tests. It receives the
	// SaveOptions document and the wait limit. It is nil in production.
	saveFn func(options string, timeout time.Duration) error
	// propertiesFn replaces the HCS property query in tests. It receives the
	// deadline that properties passes to the native wait.
	propertiesFn func(deadline time.Time) (systemProperties, error)
	// pending is set when the wait for the result of the create ended without
	// one, so the compute system may or may not exist. It is nil for a
	// system with a confirmed create and is guarded by the stop lock of the
	// owning VM.
	pending *pendingCreate
}

// Exit callbacks. windows.NewCallback never releases a callback, so one
// callback serves every system and finds it by its context key.
var (
	callbackOnce sync.Once
	callbackPtr  uintptr
	callbackMu   sync.Mutex
	callbackSys  = map[uintptr]*system{}
	callbackNext uintptr
)

// hcsEvent is HCS_EVENT.
type hcsEvent struct {
	Type      uint32
	EventData *uint16
	Operation uintptr
}

func systemCallback(event *hcsEvent, key uintptr) uintptr {
	if event == nil {
		return 0
	}
	if event.Type != hcsEventSystemExited && event.Type != hcsEventServiceDisconnect {
		return 0
	}
	callbackMu.Lock()
	defer callbackMu.Unlock()
	s := callbackSys[key]
	if s != nil {
		switch event.Type {
		case hcsEventSystemExited:
			s.markExited()
		case hcsEventServiceDisconnect:
			s.disconnectOnce.Do(func() { close(s.disconnected) })
		}
	}
	return 0
}

// watch registers the system callback.
func (s *system) watch() error {
	callbackOnce.Do(func() { callbackPtr = windows.NewCallback(systemCallback) })
	callbackMu.Lock()
	callbackNext++
	s.cbKey = callbackNext
	callbackSys[s.cbKey] = s
	callbackMu.Unlock()
	// HcsEventOptionNone (0).
	hr, _, _ := procHcsSetComputeSystemCallback.Call(s.handle, 0, s.cbKey, callbackPtr)
	if failed(hr) {
		callbackMu.Lock()
		delete(callbackSys, s.cbKey)
		callbackMu.Unlock()
		return &hcsError{op: "HcsSetComputeSystemCallback", hr: uint32(hr)}
	}
	return nil
}

func newSystem(id string, handle uintptr) *system {
	return &system{systemExit: newSystemExit(id, verifySystemExit), handle: handle}
}

// createSystem creates (but does not start) a compute system from doc.
//
// A nil system and an error mean that the HCS rejected the create or
// reported that it failed, so no compute system exists and a caller needs no
// stop. A non-nil system together with an error means that a compute system
// may exist although the create did not finish setting it up:
//   - the system was created but registering its exit callback failed. The
//     handle stays open and the system has no callback, so its exit is
//     confirmed by a query by ID;
//   - the wait for the create timed out. The create is pending (the pending
//     field) and the system holds the handle, if the HCS returned one.
//
// The caller tracks such a system and stops it through the confirmation path
// before it releases anything that the system can hold, such as its disk.
func createSystem(id string, doc any) (*system, error) {
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	idp, err := windows.UTF16PtrFromString(id)
	if err != nil {
		return nil, err
	}
	cfg, err := windows.UTF16PtrFromString(string(b))
	if err != nil {
		return nil, err
	}
	handle := new(uintptr)
	_, kept, err := hcsRunOperation("HcsCreateComputeSystem", time.Time{}, true, func(op uintptr) uintptr {
		hr, _, _ := procHcsCreateComputeSystem.Call(uintptr(unsafe.Pointer(idp)), uintptr(unsafe.Pointer(cfg)), op, 0, uintptr(unsafe.Pointer(handle)))
		return hr
	})
	if err != nil {
		if kept == 0 {
			// The HCS rejected the create or reported its failure.
			if *handle != 0 {
				procHcsCloseComputeSystem.Call(*handle)
			}
			return nil, err
		}
		// The create is submitted and its result is unconfirmed. Keep the
		// operation: the system can still appear, so the caller must not treat
		// the VM as absent until settle reports a result.
		s := newSystem(id, *handle)
		s.pending = newPendingCreate(kept)
		s.disconnectOnce.Do(func() { close(s.disconnected) })
		return s, err
	}
	s := newSystem(id, *handle)
	if err := s.watch(); err != nil {
		// The system exists but has no exit callback. A closed disconnect
		// signal makes waitExit confirm the exit with a query by ID.
		s.disconnectOnce.Do(func() { close(s.disconnected) })
		return s, fmt.Errorf("hcsrt: register the exit callback of compute system %s: %w", id, err)
	}
	return s, nil
}

// openSystem opens an existing compute system with full access.
func openSystem(id string) (*system, error) {
	idp, err := windows.UTF16PtrFromString(id)
	if err != nil {
		return nil, err
	}
	var handle uintptr
	hr, _, _ := procHcsOpenComputeSystem.Call(uintptr(unsafe.Pointer(idp)), windows.GENERIC_ALL, uintptr(unsafe.Pointer(&handle)))
	if failed(hr) {
		return nil, &hcsError{op: "HcsOpenComputeSystem", hr: uint32(hr)}
	}
	s := newSystem(id, handle)
	if err := s.watch(); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

// call runs an HCS operation on s with an optional options document.
func (s *system) call(name string, proc *windows.LazyProc, options string) (string, error) {
	return s.callWithin(name, proc, options, time.Time{})
}

// callWithin is call with a wait deadline; see hcsRunWithin.
func (s *system) callWithin(name string, proc *windows.LazyProc, options string, deadline time.Time) (string, error) {
	opts, err := utf16(options)
	if err != nil {
		return "", err
	}
	return hcsRunWithin(name, deadline, func(op uintptr) uintptr {
		hr, _, _ := proc.Call(s.handle, op, uintptr(unsafe.Pointer(opts)))
		return hr
	})
}

// start starts s. timeout bounds the native wait: the start of a system with
// a RestoreState reads the saved memory, so it takes longer than a boot.
func (s *system) start(timeout time.Duration) error {
	return hcsRunTimeout("HcsStartComputeSystem", timeout, func(op uintptr) uintptr {
		hr, _, _ := procHcsStartComputeSystem.Call(s.handle, op, 0)
		return hr
	})
}

// saveType is SaveType of the HCS schema.
type saveType string

// saveTypeToFile saves the memory and the device state of the system to the
// runtime state file.
const saveTypeToFile saveType = "ToFile"

// saveOptionsDoc is SaveOptions of the HCS schema.
type saveOptionsDoc struct {
	SaveType          saveType
	SaveStateFilePath string
}

// save writes the memory and the device state of the paused system s to the
// runtime state file at path. The HCS rejects the save of a running system.
// The system stays paused afterwards.
func (s *system) save(path string, timeout time.Duration) error {
	b, err := json.Marshal(saveOptionsDoc{SaveType: saveTypeToFile, SaveStateFilePath: path})
	if err != nil {
		return err
	}
	if s.saveFn != nil {
		return s.saveFn(string(b), timeout)
	}
	opts, err := utf16(string(b))
	if err != nil {
		return err
	}
	return hcsRunTimeout("HcsSaveComputeSystem", timeout, func(op uintptr) uintptr {
		hr, _, _ := procHcsSaveComputeSystem.Call(s.handle, op, uintptr(unsafe.Pointer(opts)))
		return hr
	})
}

// createRuntimeStateFile creates the empty runtime state file (.vmrs) that
// HcsSaveComputeSystem writes.
func createRuntimeStateFile(path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if hr, _, _ := procHcsCreateEmptyRuntimeState.Call(uintptr(unsafe.Pointer(p))); failed(hr) {
		return &hcsError{op: "HcsCreateEmptyRuntimeStateFile", hr: uint32(hr)}
	}
	return nil
}

// pause stops the vCPUs. A non-zero deadline bounds the native wait, so a
// caller with a time budget (a rollback, for example) is not held for the
// default hcsOperationTimeout. The compute system state is unknown after a
// wait that ended at the deadline: HCS can still complete the operation.
func (s *system) pause(deadline time.Time) error {
	if s.pauseFn != nil {
		return transitionError(s.pauseFn(deadline))
	}
	_, err := s.callWithin("HcsPauseComputeSystem", procHcsPauseComputeSystem, "", deadline)
	return transitionError(err)
}

// resume continues the vCPUs. deadline bounds the native wait as in pause.
func (s *system) resume(deadline time.Time) error {
	if s.resumeFn != nil {
		return transitionError(s.resumeFn(deadline))
	}
	_, err := s.callWithin("HcsResumeComputeSystem", procHcsResumeComputeSystem, "", deadline)
	return transitionError(err)
}

// terminate stops s at once; a system that is stopped already is no error.
func (s *system) terminate() error {
	var err error
	if s.terminateFn != nil {
		err = s.terminateFn()
	} else {
		_, err = s.call("HcsTerminateComputeSystem", procHcsTerminateComputeSystem, "")
	}
	if err != nil && isNotFoundOrStopped(err) {
		s.markExited()
		return nil
	}
	return err
}

// properties reads the compute system properties. A non-zero deadline bounds
// the native wait as in pause, so a caller with a time budget is not held for
// the default hcsOperationTimeout; a zero deadline keeps that default.
func (s *system) properties(deadline time.Time) (systemProperties, error) {
	if s.propertiesFn != nil {
		return s.propertiesFn(deadline)
	}
	doc, err := s.callWithin("HcsGetComputeSystemProperties", procHcsGetComputeSystemProperties, "", deadline)
	if err != nil {
		return systemProperties{}, err
	}
	var p systemProperties
	if err := json.Unmarshal([]byte(doc), &p); err != nil {
		return systemProperties{}, fmt.Errorf("hcsrt: compute system properties: %w", err)
	}
	return p, nil
}

// close closes the handle of s. With ShouldTerminateOnLastHandleClosed the
// HCS terminates the system when this is its last handle.
func (s *system) close() {
	s.closeOnce.Do(func() {
		if s.handle != 0 {
			procHcsCloseComputeSystem.Call(s.handle)
		}
		callbackMu.Lock()
		delete(callbackSys, s.cbKey)
		callbackMu.Unlock()
		close(s.closed)
	})
}

// verifySystemExit queries HCS by ID without using the disconnected handle.
func verifySystemExit(id string, deadline time.Time) (bool, error) {
	list, err := querySystems(map[string][]string{"Ids": {id}}, deadline)
	if isNotFoundOrStopped(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return confirmedSystemExit(id, list)
}

func confirmedSystemExit(id string, list []systemProperties) (bool, error) {
	switch {
	case list == nil:
		return false, errors.New("hcsrt: status query returned no compute system list")
	case len(list) == 0:
		return true, nil
	case len(list) == 1 && strings.EqualFold(list[0].ID, id):
		const stoppedState = "Stopped"
		return list[0].State == stoppedState || (list[0].State == "" && list[0].Stopped), nil
	default:
		return false, errors.New("hcsrt: status query returned unexpected compute system IDs")
	}
}

// enumerateSystems lists the compute systems of owner. ctx ends the wait: see
// hcsRunContext.
func enumerateSystems(ctx context.Context, owner string) ([]systemProperties, error) {
	call, err := systemQueryCall(map[string][]string{"Owners": {owner}})
	if err != nil {
		return nil, err
	}
	doc, err := hcsRunContext(ctx, hcsEnumerateName, call)
	if err != nil {
		return nil, err
	}
	return decodeSystemList(doc)
}

const hcsEnumerateName = "HcsEnumerateComputeSystems"

func querySystems(query map[string][]string, deadline time.Time) ([]systemProperties, error) {
	call, err := systemQueryCall(query)
	if err != nil {
		return nil, err
	}
	doc, err := hcsRunWithin(hcsEnumerateName, deadline, call)
	if err != nil {
		return nil, err
	}
	return decodeSystemList(doc)
}

// systemQueryCall returns the native call that starts the enumeration of
// query on an operation.
func systemQueryCall(query map[string][]string) (func(op uintptr) uintptr, error) {
	q, err := json.Marshal(query)
	if err != nil {
		return nil, err
	}
	qp, err := windows.UTF16PtrFromString(string(q))
	if err != nil {
		return nil, err
	}
	return func(op uintptr) uintptr {
		hr, _, _ := procHcsEnumerateComputeSystems.Call(uintptr(unsafe.Pointer(qp)), op)
		return hr
	}, nil
}
