// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"connectrpc.com/connect"
	"golang.org/x/sys/windows"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestVSSFixedVolumes(t *testing.T) {
	t.Parallel()
	api := &fakeVolumes{volumes: []fakeVolume{
		{guid: "system", mounts: []string{"C:"}, kind: driveTypeFixed},
		{guid: "other", mounts: []string{"C:/data", "D:"}, kind: driveTypeFixed},
		{guid: "removable", mounts: []string{"E:"}, kind: 2},
		{guid: "hidden"},
	}}
	if got, err := fixedVolumes(api); err != nil || !slices.Equal(got, []string{"system", "other"}) {
		t.Fatalf("volumes=%v, %v", got, err)
	}
	for _, kind := range []uint32{windows.DRIVE_UNKNOWN, windows.DRIVE_NO_ROOT_DIR} {
		api.volumes[1].kinds = map[string]uint32{"D:": kind}
		if got, err := fixedVolumes(api); err == nil || got != nil {
			t.Fatalf("accepted a partial inventory with drive type %d: %v", kind, got)
		}
	}
	api.volumes[1].kinds = nil
	api.volumes[1].mountErr = errors.New("incomplete inventory")
	if _, err := fixedVolumes(api); err == nil {
		t.Fatal("partial inventory accepted")
	}
	if _, err := fixedVolumes(&fakeVolumes{}); err == nil {
		t.Fatal("empty inventory accepted")
	}
}

// Exercise the requester through the Windows ABI. A failed asynchronous
// operation can return S_OK from Wait and report failure only in QueryStatus.
func TestVSSWriterParticipation(t *testing.T) { //nolint:paralleltest // Uses the process-wide active set.
	if runtime.GOARCH != "amd64" {
		t.Skip("Windows guest images are x64 only")
	}
	initProvider()
	preCommit := unsafe.Slice(createSet.table, 6)[4]
	const (
		prepareSnapshotFailure = 100 + iota
		freezeFailure
		statusUnavailable
		writerChanged
		wrongState
		writerMissing
		statusPending
		duplicateWriter
	)
	checked := []int{9, 14, 16, 19, 38, 16, 19}
	for _, tc := range []struct {
		name string
		fail int
		want []int
	}{
		{"metadata cancelled", 9, []int{9}},
		{"prepare failed", 14, []int{9, 14}},
		{"writer failed", 19, []int{9, 14, 16, 19}},
		{"freeze vetoed", 38, []int{9, 14, 16, 19, 38}},
		{"OnPrepareSnapshot reported failure", prepareSnapshotFailure, checked},
		{"OnFreeze reported failure", freezeFailure, checked},
		{"freeze status unavailable", statusUnavailable, []int{9, 14, 16, 19, 38, 16}},
		{"different writer instance", writerChanged, checked},
		{"writer still waiting for freeze", wrongState, checked},
		{"one of two writers missing", writerMissing, []int{9, 14, 16, 19, 19, 38, 16, 19}},
		{"freeze status pending", statusPending, []int{9, 14, 16, 19, 38, 16}},
		{"duplicate writer after freeze", duplicateWriter, []int{9, 14, 16, 19, 19, 38, 16, 19, 19}},
		{"writers ready", 0, checked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []int
			var backupContext, copyBackup bool
			var duringSnapshot bool
			var preCommitResult uintptr
			var asyncSlot int
			ok := windows.NewCallback(func(uintptr) uintptr { return 0 })
			var async [6]uintptr
			async[2], async[4] = ok, ok
			async[5] = windows.NewCallback(func(_ uintptr, status *uint32, _ uintptr) uintptr {
				*status = 0x4230a // VSS_S_ASYNC_FINISHED
				switch asyncSlot {
				case 9:
					if tc.fail == 9 {
						*status = 0x4230b // VSS_S_ASYNC_CANCELLED
					}
				case 14:
					if tc.fail == 14 {
						*status = vssVeto
					}
				case 16:
					if duringSnapshot && tc.fail == statusPending {
						*status = 0x42309 // VSS_S_ASYNC_PENDING
					}
				case 38:
					*status = vssVeto
				}
				return 0
			})
			var table [39]uintptr
			table[5], table[12], table[15], table[18], table[37] = ok, ok, ok, ok, ok
			table[35] = windows.NewCallback(func(_ uintptr, context uintptr) uintptr {
				backupContext = context == 0
				return 0
			})
			table[6] = windows.NewCallback(func(_ uintptr, components, bootable, kind, partial uintptr) uintptr {
				copyBackup = components == 0 && bootable == 0 && kind == 5 && partial == 0
				return 0
			})
			table[36] = windows.NewCallback(func(_ uintptr, id *windows.GUID) uintptr {
				*id = providerID
				return 0
			})
			for _, slot := range []int{9, 14, 16, 38} {
				table[slot] = windows.NewCallback(func(_ uintptr, out **vssInterface) uintptr {
					calls = append(calls, slot)
					if slot == 16 && duringSnapshot && tc.fail == statusUnavailable {
						return vssVeto
					}
					if slot == 38 && tc.fail != 38 {
						// A writer can set its failure and return TRUE. VSS
						// continues into the provider in that case.
						duringSnapshot = true
						preCommitResult, _, _ = syscall.SyscallN(preCommit, uintptr(unsafe.Pointer(&createSet)), uintptr(unsafe.Pointer(&providerID)))
						if preCommitResult == 0 {
							commitSet(providerID)
						}
					}
					// The precommit status query completes inside DoSnapshotSet.
					asyncSlot = slot
					*out = &vssInterface{table: &async[0]}
					return 0
				})
			}
			table[17] = windows.NewCallback(func(_ uintptr, count *uint32) uintptr {
				*count = 1
				if (!duringSnapshot && tc.fail == writerMissing) || tc.fail == duplicateWriter {
					*count = 2
				}
				return 0
			})
			table[19] = windows.NewCallback(func(_, index uintptr, instance *windows.GUID, _, _ uintptr, state, failure *uint32) uintptr {
				calls = append(calls, 19)
				*instance = providerID
				if index == 1 {
					*instance = providerVersion
				}
				*state = 1
				if tc.fail == 19 {
					*failure = vssVeto
				}
				if duringSnapshot {
					*state = 3 // VSS_WS_WAITING_FOR_THAW
					switch tc.fail {
					case prepareSnapshotFailure:
						*state, *failure = 8, 0x800423f3
					case freezeFailure:
						// Even a healthy-looking state cannot override SetWriterFailure.
						*failure = 0x800423f3
					case writerChanged:
						*instance = providerClass
					case duplicateWriter:
						*instance = providerID
					case wrongState:
						*state = 2
					}
				}
				return 0
			})
			h := &volumeHold{frozen: make(chan struct{}), release: make(chan struct{})}
			h.thaw()
			v := &vssInterface{table: &table[0]}
			err := v.holdVolumes(h, []string{"system"})
			if duringSnapshot && tc.fail != 0 && preCommitResult != vssVeto {
				t.Errorf("provider accepted unconfirmed writers: HRESULT %x", preCommitResult)
			}
			if err == nil || !backupContext || !copyBackup || !slices.Equal(calls, tc.want) || activeSet.Load() != nil {
				t.Fatalf("backup=%t copy=%t calls=%v err=%v", backupContext, copyBackup, calls, err)
			}
			if (tc.fail == prepareSnapshotFailure || tc.fail == freezeFailure) && !strings.Contains(err.Error(), "0x800423f3") {
				t.Errorf("lost writer failure behind provider veto: %v", err)
			}
			frozen := false
			select {
			case <-h.frozen:
				frozen = true
			default:
			}
			if frozen != (tc.fail == 0) {
				t.Fatalf("freeze acknowledged=%t", frozen)
			}
		})
	}
}

// Exercise the COM class factory, interface selection and CommitSnapshots
// through the Windows callback ABI without registering a host VSS provider.
func TestVSSCommitHold(t *testing.T) { //nolint:paralleltest // Uses the process-wide COM callback tables.
	if runtime.GOARCH != "amd64" {
		t.Skip("Windows guest images are x64 only")
	}
	initProvider()
	var obj *providerObject
	create := unsafe.Slice(factory.table, 5)[3]
	hr, _, _ := syscall.SyscallN(create, uintptr(unsafe.Pointer(&factory)), 0, uintptr(unsafe.Pointer(&iidCreateSet)), uintptr(unsafe.Pointer(&obj)))
	if hr != 0 || obj != &createSet {
		t.Fatalf("create instance=%x, %p", hr, obj)
	}
	commit := unsafe.Slice(obj.table, 10)[5]
	s := windowsDiskServer{run: func(h *volumeHold) error {
		request := &snapshotRequest{id: providerID, hold: h}
		activeSet.Store(request)
		defer activeSet.Store(nil)
		invoke := func(id *windows.GUID) uintptr {
			hr, _, _ := syscall.SyscallN(commit, uintptr(unsafe.Pointer(obj)), uintptr(unsafe.Pointer(id)))
			return hr
		}
		if invoke(&request.id) != vssVeto || activeSet.Load() != request {
			return errors.New("accepted commit before writer preparation")
		}
		request.mu.Lock()
		request.checkFreeze = func() error { return nil }
		request.mu.Unlock()
		if invoke(&request.id) != vssVeto || activeSet.Load() != request {
			return errors.New("accepted commit without a freeze status check")
		}
		if preCommitSet(providerClass) != vssVeto || preCommitSet(request.id) != 0 {
			return errors.New("unexpected precommit result")
		}
		if invoke(&providerClass) != vssVeto || activeSet.Load() != request {
			return errors.New("accepted unrelated snapshot")
		}
		if invoke(&request.id) != vssVeto || activeSet.Load() != nil {
			return errors.New("unexpected commit result")
		}
		return errors.New("provider veto")
	}}
	freeze := func(g uint64) error {
		_, err := s.FreezeRootFilesystem(t.Context(), connect.NewRequest(&ownsandv1.FreezeRootFilesystemRequest{Generation: g}))
		return err
	}
	thaw := func(g uint64) error {
		_, err := s.ThawRootFilesystem(t.Context(), connect.NewRequest(&ownsandv1.ThawRootFilesystemRequest{Generation: g}))
		return err
	}
	if err := thaw(1); err != nil {
		t.Fatal(err)
	}
	if err := freeze(1); connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("late freeze=%v", err)
	}
	if err := freeze(2); err != nil {
		t.Fatal(err)
	}
	if err := thaw(1); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.active.done:
		t.Fatal("stale thaw released hold")
	default:
	}
	if err := thaw(2); err != nil || s.active != nil {
		t.Fatalf("thaw=%v", err)
	}
	if err := thaw(2); err != nil {
		t.Fatal(err)
	}
	s.run = func(*volumeHold) error { return errors.New("VSS unavailable") }
	if err := freeze(3); connect.CodeOf(err) != connect.CodeInternal {
		t.Fatalf("failed VSS request=%v", err)
	}
	if err := thaw(3); err != nil {
		t.Fatal(err)
	}
}
