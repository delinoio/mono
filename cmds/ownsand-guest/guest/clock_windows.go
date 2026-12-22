// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"fmt"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procSetSystemTime = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetSystemTime")

// enableSystemtime enables SE_SYSTEMTIME_NAME in the process token until that
// succeeds once. The guest helper service runs as LocalSystem, which holds the
// privilege, but SetSystemTime needs it enabled.
var enableSystemtime = rememberSuccess(adjustSystemtimePrivilege)

// rememberSuccess returns a function that runs setup until it succeeds and
// then returns nil without another run. A failure is not remembered, because
// it can be transient, so the next call runs setup again. The returned function
// is safe for concurrent use.
func rememberSuccess(setup func() error) func() error {
	var mu sync.Mutex
	done := false
	return func() error {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return nil
		}
		if err := setup(); err != nil {
			return err
		}
		done = true
		return nil
	}
}

func adjustSystemtimePrivilege() error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	var luid windows.LUID
	name, err := windows.UTF16PtrFromString("SeSystemtimePrivilege")
	if err != nil {
		return err
	}
	if err := windows.LookupPrivilegeValue(nil, name, &luid); err != nil {
		return err
	}
	tp := windows.Tokenprivileges{PrivilegeCount: 1}
	tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
	// A token without the privilege still succeeds here (with
	// ERROR_NOT_ALL_ASSIGNED); SetSystemTime then fails with
	// ERROR_PRIVILEGE_NOT_HELD.
	return windows.AdjustTokenPrivileges(token, false, &tp, 0, nil, nil)
}

// setSystemClock sets the system clock (UTC) with SetSystemTime.
func setSystemClock(t time.Time) error {
	return setSystemClockWith(t, enableSystemtime, callSetSystemTime)
}

// callSetSystemTime returns the raw result register of SetSystemTime and the
// last Windows error.
func callSetSystemTime(st *windows.Systemtime) (uintptr, error) {
	result, _, err := procSetSystemTime.Call(uintptr(unsafe.Pointer(st)))
	return result, err
}

// setSystemClockWith is setSystemClock with the privilege setup and the native
// call as parameters, so that tests never change the host clock.
func setSystemClockWith(t time.Time, enable func() error, setTime func(*windows.Systemtime) (uintptr, error)) error {
	if err := enable(); err != nil {
		return err
	}
	u := t.UTC()
	st := windows.Systemtime{
		Year: uint16(u.Year()), Month: uint16(u.Month()), DayOfWeek: uint16(u.Weekday()), Day: uint16(u.Day()),
		Hour: uint16(u.Hour()), Minute: uint16(u.Minute()), Second: uint16(u.Second()),
		Milliseconds: uint16(u.Nanosecond() / int(time.Millisecond)),
	}
	// SetSystemTime returns a 32-bit BOOL. The upper bits of the x64 result
	// register are undefined, so only the low 32 bits decide success.
	if result, err := setTime(&st); int32(result) == 0 {
		return fmt.Errorf("SetSystemTime: %w", err)
	}
	return nil
}
