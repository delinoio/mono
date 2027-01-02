// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"sync"
	"sync/atomic"

	"golang.org/x/sys/windows"
)

// VSS freezes file systems before CommitSnapshots and releases writes when
// the providers return. OwnSand copies the disk on the host. Veto the guest
// shadow copy after the hold so VSS never publishes a guest shadow device.
// https://learn.microsoft.com/windows/win32/api/vsprov/nf-vsprov-ivssprovidercreatesnapshotset-commitsnapshots
const (
	vssVeto     = 0x80042306
	noInterface = 0x80004002
)

type snapshotRequest struct {
	id   windows.GUID
	hold *volumeHold
	// AddToSnapshotSet can query volume support before writer preparation.
	// Only precommit calls the requester, which must outlive that callback.
	mu          sync.Mutex
	checkFreeze func() error
	writerErr   error
	verified    atomic.Bool
}

var (
	activeSet        atomic.Pointer[snapshotRequest]
	providerID       = vssGUID("{97434b61-b651-4a0d-b8c7-bac41feb57b5}")
	providerClass    = vssGUID("{62c122ed-02fc-4ceb-8c69-eb96bf399de5}")
	providerVersion  = vssGUID("{a56a79da-9999-4cca-b1cd-5166155fba73}")
	iidUnknown       = vssGUID("{00000000-0000-0000-C000-000000000046}")
	iidFactory       = vssGUID("{00000001-0000-0000-C000-000000000046}")
	iidSoftware      = vssGUID("{609e123e-2c5a-44d3-8f01-0b1d9a47d1ff}")
	iidCreateSet     = vssGUID("{5F894E5B-1E39-4778-8E23-9ABAD9F0E08C}")
	iidNotifications = vssGUID("{E561901F-03A5-4afe-86D0-72BAEECE7004}")
)

func vssGUID(s string) windows.GUID {
	id, err := windows.GUIDFromString(s)
	if err != nil {
		panic(err)
	}
	return id
}

// The COM objects and callbacks have process lifetime. Only the request
// associated with the current VSS set may acknowledge a freeze.
type providerObject struct{ table *uintptr }

var factory, software, createSet, notifications providerObject

func providerQuery(self *providerObject, id *windows.GUID, out **providerObject) uintptr {
	*out = nil
	if self == &factory {
		if *id == iidFactory || *id == iidUnknown {
			*out = &factory
		}
	} else {
		switch *id {
		case iidUnknown, iidSoftware:
			*out = &software
		case iidCreateSet:
			*out = &createSet
		case iidNotifications:
			*out = &notifications
		}
	}
	if *out == nil {
		return noInterface
	}
	return 0
}

func makeProvider(_ uintptr, outer uintptr, id *windows.GUID, out **providerObject) uintptr {
	if outer != 0 {
		return 0x80040110
	} // CLASS_E_NOAGGREGATION
	return providerQuery(&software, id, out)
}

func supportsVolume(_ uintptr, _ uintptr, out *int32) uintptr {
	*out = 0
	if activeSet.Load() != nil {
		*out = 1
	}
	return 0
}

// PreCommitSnapshots runs after OnPrepareSnapshot and OnFreeze, before
// Windows holds disk I/O. A writer can report failure and still return TRUE.
// Do the status query here, never inside the I/O-free CommitSnapshots.
// https://learn.microsoft.com/windows/win32/api/vsprov/nf-vsprov-ivssprovidercreatesnapshotset-precommitsnapshots
func preCommitSet(id windows.GUID) uintptr {
	request := activeSet.Load()
	if request == nil || id != request.id {
		return vssVeto
	}
	request.mu.Lock()
	defer request.mu.Unlock()
	if request.checkFreeze == nil {
		return vssVeto
	}
	request.writerErr = request.checkFreeze()
	request.checkFreeze = nil
	if request.writerErr != nil {
		return vssVeto
	}
	request.verified.Store(true)
	return 0
}

func commitSet(id windows.GUID) uintptr {
	request := activeSet.Load()
	if request != nil && id == request.id && request.verified.Load() && activeSet.CompareAndSwap(request, nil) {
		request.hold.commit()
	}
	return vssVeto
}

// VSS_ID is a GUID passed by value. Windows x64 passes a pointer to a
// temporary copy. OwnSand supports only x64 Windows guests.
func commitCallback(callback func(windows.GUID) uintptr) uintptr {
	return windows.NewCallback(func(_ uintptr, id *windows.GUID) uintptr { return callback(*id) })
}

// The method order follows IClassFactory (unknwn.h) and the three provider
// interfaces in vsprov.h. Unused methods never expose a guest shadow copy.
// On the supported 64-bit platforms the caller owns the argument area.
func providerTable(methods ...uintptr) *uintptr {
	ref := windows.NewCallback(func(uintptr) uintptr { return 1 })
	table := append([]uintptr{windows.NewCallback(providerQuery), ref, ref}, methods...)
	return &table[0]
}

func initProvider() {
	ok := windows.NewCallback(func(uintptr) uintptr { return 0 })
	veto := windows.NewCallback(func(uintptr) uintptr { return vssVeto })
	factory.table = providerTable(windows.NewCallback(makeProvider), ok)
	notifications.table = providerTable(ok, ok)
	software.table = providerTable(
		ok,               // SetContext
		veto, veto, veto, // GetSnapshotProperties, Query, DeleteSnapshots
		ok, windows.NewCallback(supportsVolume), // BeginPrepareSnapshot, IsVolumeSupported
		windows.NewCallback(func(_ uintptr, _ uintptr, present, compatibility *int32) uintptr {
			*present, *compatibility = 0, 0
			return 0
		}),
		veto, veto, veto, // SetSnapshotProperty, RevertToSnapshot, QueryRevertStatus
	)
	createSet.table = providerTable(ok, commitCallback(preCommitSet), commitCallback(commitSet), ok, ok, ok, ok)
}
