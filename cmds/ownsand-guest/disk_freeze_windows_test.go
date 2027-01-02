// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"runtime"
	"slices"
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
