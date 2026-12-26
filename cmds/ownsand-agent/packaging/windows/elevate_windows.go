// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// shellExecuteInfo mirrors SHELLEXECUTEINFOW. ShellExecuteW does not return
// a process handle, so the caller could erase the package and report success
// before the elevated installer even starts.
type shellExecuteInfo struct {
	size, mask                        uint32
	window                            windows.HWND
	verb, file, parameters, directory *uint16
	show                              int32
	instance                          windows.Handle
	idList                            uintptr
	class                             *uint16
	key                               windows.Handle
	hotKey                            uint32
	icon, process                     windows.Handle
}

func elevate(action string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, syscall.Errno(windows.S_FALSE)) {
		return err
	}
	defer windows.CoUninitialize()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	path, err := windows.UTF16PtrFromString(self)
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	args, _ := windows.UTF16PtrFromString(action)
	const noCloseProcess, noAsync = 0x40, 0x100
	info := shellExecuteInfo{size: uint32(unsafe.Sizeof(shellExecuteInfo{})), mask: noCloseProcess | noAsync, verb: verb, file: path, parameters: args, show: windows.SW_NORMAL}
	call := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")
	if ok, _, err := call.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		return err
	}
	if info.process == 0 {
		return errors.New("Could not track the elevated installer")
	}
	defer windows.CloseHandle(info.process)
	if _, err := windows.WaitForSingleObject(info.process, windows.INFINITE); err != nil {
		return err
	}
	var exit uint32
	if err := windows.GetExitCodeProcess(info.process, &exit); err != nil {
		return err
	}
	if exit != 0 {
		// The child already showed a diagnostic or the user canceled setup.
		return canceled
	}
	return nil
}
