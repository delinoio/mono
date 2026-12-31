// SPDX-License-Identifier: FSL-1.1-ALv2

package work

import (
	"slices"
	"testing"

	"connectrpc.com/connect"

	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestRequestStateFilterCompactsAfterValidatingEveryState(t *testing.T) {
	t.Parallel()
	states := make([]sandrunv1.RequestState, 100_001)
	for i := range states {
		states[i] = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	}
	states[0] = sandrunv1.RequestState_REQUEST_STATE_RUNNING

	got, err := RequestStateFilter(states, false)
	if err != nil {
		t.Fatalf("RequestStateFilter() error = %v", err)
	}
	want := []int16{
		int16(sandrunv1.RequestState_REQUEST_STATE_QUEUED),
		int16(sandrunv1.RequestState_REQUEST_STATE_RUNNING),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("RequestStateFilter() = %v, want %v", got, want)
	}
}

func TestRequestStateFilterValidatesStatesAfterDuplicates(t *testing.T) {
	t.Parallel()
	states := make([]sandrunv1.RequestState, 100_001)
	for i := range states[:100_000] {
		states[i] = sandrunv1.RequestState_REQUEST_STATE_QUEUED
	}
	states[100_000] = sandrunv1.RequestState(999)

	if got, err := RequestStateFilter(states, false); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("RequestStateFilter() = %v, %v; want invalid_argument", got, err)
	}
}

func TestRequestStateFilterKeepsEmptyFilterDefaults(t *testing.T) {
	t.Parallel()
	got, err := RequestStateFilter(nil, false)
	if err != nil {
		t.Fatalf("RequestStateFilter(nil, false) error = %v", err)
	}
	if !slices.Equal(got, openRequestStates) {
		t.Fatalf("RequestStateFilter(nil, false) = %v, want %v", got, openRequestStates)
	}

	got, err = RequestStateFilter(nil, true)
	if err != nil {
		t.Fatalf("RequestStateFilter(nil, true) error = %v", err)
	}
	if got != nil {
		t.Fatalf("RequestStateFilter(nil, true) = %v, want nil", got)
	}
}
