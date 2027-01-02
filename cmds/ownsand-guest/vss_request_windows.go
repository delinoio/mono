// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/guestdisk"
)

var (
	ole32              = windows.NewLazySystemDLL("ole32.dll")
	initializeSecurity = ole32.NewProc("CoInitializeSecurity")
	registerClass      = ole32.NewProc("CoRegisterClassObject")
	revokeClass        = ole32.NewProc("CoRevokeClassObject")
	createInstance     = ole32.NewProc("CoCreateInstance")
	createBackup       = windows.NewLazySystemDLL("vssapi.dll").NewProc("CreateVssBackupComponentsInternal")
	freeString         = windows.NewLazySystemDLL("oleaut32.dll").NewProc("SysFreeString")
	coordinator        = vssGUID("{E579AB5F-1CC4-44b4-BED9-DE0991FF0623}")
	iidAdmin           = vssGUID("{77ED5996-2F63-11d3-8A39-00C04F72D8E3}")
)

func vssResult(op string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("%s: HRESULT 0x%08x", op, uint32(hr))
	}
	return nil
}

var prepareProvider = sync.OnceValue(func() error {
	initProvider()
	// Let COM choose authentication services. Require packet privacy and
	// permit VSS to impersonate this LocalSystem requester.
	hr, _, _ := initializeSecurity.Call(0, 0xffffffff, 0, 0, 6, 3, 0, 0, 0)
	return vssResult("CoInitializeSecurity", hr)
})

type vssInterface struct{ table *uintptr }

func (v *vssInterface) method(index int) uintptr {
	return unsafe.Slice(v.table, index+1)[index]
}

func (v *vssInterface) release() {
	syscall.SyscallN(v.method(2), uintptr(unsafe.Pointer(v)))
}

// Register the provider for this request only. A cold boot can inherit the
// registration from the instant of the pause, before the deferred cleanup.
func registerProvider(admin *vssInterface) error {
	name, _ := windows.UTF16PtrFromString("OwnSand disk capture")
	version, _ := windows.UTF16PtrFromString("1.0")
	const softwareProvider = 2 // VSS_PROV_SOFTWARE
	hr, _, _ := syscall.SyscallN(admin.method(3), uintptr(unsafe.Pointer(admin)),
		uintptr(unsafe.Pointer(&providerID)), uintptr(unsafe.Pointer(&providerClass)),
		uintptr(unsafe.Pointer(name)), softwareProvider, uintptr(unsafe.Pointer(version)), uintptr(unsafe.Pointer(&providerVersion)))
	if uint32(hr) == 0x80042303 {
		return nil
	} // VSS_E_PROVIDER_ALREADY_REGISTERED
	return vssResult("IVssAdmin.RegisterProvider", hr)
}

func unregisterProvider(admin *vssInterface) {
	syscall.SyscallN(admin.method(4), uintptr(unsafe.Pointer(admin)), uintptr(unsafe.Pointer(&providerID)))
}

func runVSS(hold *volumeHold) error {
	if runtime.GOARCH != "amd64" {
		return errors.New("unsupported VSS calling convention")
	}
	volumes, err := fixedVolumes(windowsVolumeAPI{})
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && !errors.Is(err, syscall.Errno(windows.S_FALSE)) {
		return err
	}
	defer windows.CoUninitialize()
	if err := prepareProvider(); err != nil {
		return err
	}
	const localServer = 4 // CLSCTX_LOCAL_SERVER
	var cookie uint32
	hr, _, _ := registerClass.Call(uintptr(unsafe.Pointer(&providerClass)), uintptr(unsafe.Pointer(&factory)), localServer, 1, uintptr(unsafe.Pointer(&cookie)))
	if err := vssResult("CoRegisterClassObject", hr); err != nil {
		return err
	}
	defer revokeClass.Call(uintptr(cookie))
	var admin *vssInterface
	hr, _, _ = createInstance.Call(uintptr(unsafe.Pointer(&coordinator)), 0, localServer, uintptr(unsafe.Pointer(&iidAdmin)), uintptr(unsafe.Pointer(&admin)))
	if err := vssResult("create VSS coordinator", hr); err != nil {
		return err
	}
	defer admin.release()
	if err := registerProvider(admin); err != nil {
		return err
	}
	defer unregisterProvider(admin)
	if err := createBackup.Find(); err != nil {
		return err
	}
	var backup *vssInterface
	hr, _, _ = createBackup.Call(uintptr(unsafe.Pointer(&backup)))
	if err := vssResult("CreateVssBackupComponents", hr); err != nil {
		return err
	}
	defer backup.release()
	return backup.holdVolumes(hold, volumes)
}

// IVssBackupComponents slots follow vsbackup.h. Use a non-component copy
// backup so writers participate without advancing incremental backup history.
func (v *vssInterface) holdVolumes(hold *volumeHold, volumes []string) error {
	self := uintptr(unsafe.Pointer(v))
	hr, _, _ := syscall.SyscallN(v.method(5), self, 0)
	if err := vssResult("InitializeForBackup", hr); err != nil {
		return err
	}
	const backupContext = 0 // VSS_CTX_BACKUP
	hr, _, _ = syscall.SyscallN(v.method(35), self, backupContext)
	if err := vssResult("SetContext", hr); err != nil {
		return err
	}
	const copyBackup = 5 // VSS_BT_COPY
	hr, _, _ = syscall.SyscallN(v.method(6), self, 0, 0, copyBackup, 0)
	if err := vssResult("SetBackupState", hr); err != nil {
		return err
	}
	if err := v.runAsync(9, "GatherWriterMetadata"); err != nil {
		return err
	}
	defer syscall.SyscallN(v.method(12), self) // FreeWriterMetadata
	request := &snapshotRequest{hold: hold}
	hr, _, _ = syscall.SyscallN(v.method(36), self, uintptr(unsafe.Pointer(&request.id)))
	if err := vssResult("StartSnapshotSet", hr); err != nil {
		return err
	}
	defer syscall.SyscallN(v.method(15), self) // AbortBackup
	activeSet.Store(request)
	defer activeSet.CompareAndSwap(request, nil)
	for _, volume := range volumes {
		name, err := windows.UTF16PtrFromString(volume)
		if err != nil {
			return err
		}
		var id windows.GUID
		hr, _, _ = syscall.SyscallN(v.method(37), self, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&providerID)), uintptr(unsafe.Pointer(&id)))
		if err := vssResult("AddToSnapshotSet", hr); err != nil {
			return err
		}
	}
	if err := v.runAsync(14, "PrepareForBackup"); err != nil {
		return err
	}
	writers := make(map[windows.GUID]struct{})
	if err := v.checkWriters(writers, writersPrepared); err != nil {
		return err
	}
	// Publish the prepared writer roster to the provider callback. A
	// successful PrepareForBackup says nothing about later writer events.
	request.mu.Lock()
	request.checkFreeze = func() error { return v.checkWriters(writers, writersFrozen) }
	request.mu.Unlock()
	err := v.runAsync(38, "DoSnapshotSet")
	// Retire the callback before releasing the COM object, including on a
	// VSS timeout. Keep the writer error behind the provider's generic veto.
	request.mu.Lock()
	request.checkFreeze = nil
	err = errors.Join(err, request.writerErr)
	request.mu.Unlock()
	if err != nil {
		return err
	}
	return errors.New("VSS completed without the expected provider veto")
}

func (v *vssInterface) runAsync(slot int, op string) error {
	var async *vssInterface
	hr, _, _ := syscall.SyscallN(v.method(slot), uintptr(unsafe.Pointer(v)), uintptr(unsafe.Pointer(&async)))
	if err := vssResult(op, hr); err != nil {
		return err
	}
	defer async.release()
	wait := uintptr(windows.INFINITE)
	if slot == 16 { // GatherWriterStatus can run while applications are frozen.
		wait = uintptr(guestdisk.WindowsPauseBudget / time.Millisecond)
	}
	hr, _, _ = syscall.SyscallN(async.method(4), uintptr(unsafe.Pointer(async)), wait)
	if err := vssResult("IVssAsync.Wait", hr); err != nil {
		return err
	}
	var status uint32
	hr, _, _ = syscall.SyscallN(async.method(5), uintptr(unsafe.Pointer(async)), uintptr(unsafe.Pointer(&status)), 0)
	if err := vssResult("IVssAsync.QueryStatus", hr); err != nil {
		return err
	}
	const finished = 0x4230a // VSS_S_ASYNC_FINISHED
	if status != finished {
		return fmt.Errorf("%s ended with HRESULT 0x%08x", op, status)
	}
	return nil
}

type writerPhase int

const (
	writersPrepared writerPhase = iota
	writersFrozen
)

// Record every prepared instance, then consume that set once on precommit.
// A replacement, duplicate or missing writer cannot confirm the freeze.
func (v *vssInterface) checkWriters(prepared map[windows.GUID]struct{}, phase writerPhase) error {
	if err := v.runAsync(16, "GatherWriterStatus"); err != nil {
		return err
	}
	self := uintptr(unsafe.Pointer(v))
	defer syscall.SyscallN(v.method(18), self) // FreeWriterStatus
	var count uint32
	hr, _, _ := syscall.SyscallN(v.method(17), self, uintptr(unsafe.Pointer(&count)))
	if err := vssResult("GetWriterStatusCount", hr); err != nil {
		return err
	}
	if count == 0 {
		return errors.New("no VSS writer reported status")
	}
	for i := range count {
		var instance, writer windows.GUID
		var name uintptr
		var state, failure uint32
		hr, _, _ = syscall.SyscallN(v.method(19), self, uintptr(i), uintptr(unsafe.Pointer(&instance)),
			uintptr(unsafe.Pointer(&writer)), uintptr(unsafe.Pointer(&name)), uintptr(unsafe.Pointer(&state)), uintptr(unsafe.Pointer(&failure)))
		if err := vssResult("GetWriterStatus", hr); err != nil {
			return err
		}
		freeString.Call(name)
		const (
			stable           = 1 // VSS_WS_STABLE
			waitingForFreeze = 2 // VSS_WS_WAITING_FOR_FREEZE
			waitingForThaw   = 3 // VSS_WS_WAITING_FOR_THAW
		)
		if failure != 0 || (phase == writersPrepared && state != stable && state != waitingForFreeze) ||
			(phase == writersFrozen && state != waitingForThaw) {
			return fmt.Errorf("VSS writer %v in state %d returned HRESULT 0x%08x", writer, state, failure)
		}
		_, known := prepared[instance]
		if phase == writersPrepared {
			if known {
				return fmt.Errorf("duplicate VSS writer instance %v", instance)
			}
			prepared[instance] = struct{}{}
		} else {
			if !known {
				return fmt.Errorf("unexpected VSS writer instance %v", instance)
			}
			delete(prepared, instance)
		}
	}
	if phase == writersFrozen && len(prepared) != 0 {
		return errors.New("missing VSS writer freeze status")
	}
	return nil
}
