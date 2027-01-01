// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"slices"
	"testing"

	connectrpc "connectrpc.com/connect"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func TestGuestDiskThawFencesLateFreeze(t *testing.T) {
	t.Parallel()
	var operations []uint
	s := &guestDiskServer{ioctl: func(request uint) error {
		operations = append(operations, request)
		return nil
	}}
	freeze := func(generation uint64) error {
		_, err := s.FreezeRootFilesystem(t.Context(), connectrpc.NewRequest(&ownsandv1.FreezeRootFilesystemRequest{Generation: generation}))
		return err
	}
	thaw := func(generation uint64) error {
		_, err := s.ThawRootFilesystem(t.Context(), connectrpc.NewRequest(&ownsandv1.ThawRootFilesystemRequest{Generation: generation}))
		return err
	}
	if err := thaw(1); err != nil {
		t.Fatal(err)
	}
	if err := freeze(1); connectrpc.CodeOf(err) != connectrpc.CodeFailedPrecondition {
		t.Fatalf("late freeze after successful thaw = %v", err)
	}
	if err := freeze(2); err != nil {
		t.Fatal(err)
	}
	if err := thaw(1); err != nil || !s.frozen {
		t.Fatalf("stale thaw = %v, frozen = %v", err, s.frozen)
	}
	if err := thaw(2); err != nil || s.frozen {
		t.Fatalf("matching thaw = %v, frozen = %v", err, s.frozen)
	}
	if err := thaw(2); err != nil {
		t.Fatalf("repeated thaw = %v", err)
	}
	if want := []uint{freezeFilesystem, thawFilesystem}; !slices.Equal(operations, want) {
		t.Fatalf("file system operations %v, want %v", operations, want)
	}
}

func TestGuestDiskThawRetriesKernelError(t *testing.T) {
	t.Parallel()
	fail := true
	s := &guestDiskServer{generation: 1, frozen: true, ioctl: func(request uint) error {
		if request != thawFilesystem {
			t.Errorf("unexpected file system ioctl %x", request)
		}
		if fail {
			return errors.New("injected kernel failure")
		}
		return nil
	}}
	req := connectrpc.NewRequest(&ownsandv1.ThawRootFilesystemRequest{Generation: 1})
	if _, err := s.ThawRootFilesystem(t.Context(), req); connectrpc.CodeOf(err) != connectrpc.CodeInternal || !s.frozen {
		t.Fatalf("failed thaw = %v, frozen = %v", err, s.frozen)
	}
	fail = false
	if _, err := s.ThawRootFilesystem(t.Context(), req); err != nil || s.frozen {
		t.Fatalf("thaw retry = %v, frozen = %v", err, s.frozen)
	}
}
