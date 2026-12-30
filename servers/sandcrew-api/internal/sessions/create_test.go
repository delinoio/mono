// SPDX-License-Identifier: FSL-1.1-ALv2

package sessions

import (
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/delinoio/mono/protos/delino/sandcrew/v1"
	sandrunv1 "github.com/delinoio/mono/protos/delino/sandrun/v1"
)

func TestProfileIneligibilityCoversAllDeclaredReasons(t *testing.T) {
	t.Parallel()
	// A Windows profile with a maximum lifetime fails both eligibility checks.
	got := Ineligibility(&sandrunv1.DevSessionProfile{
		GuestOs: sandrunv1.GuestOs_GUEST_OS_WINDOWS,
		MaxTtl:  durationpb.New(time.Hour),
	})
	want := []pb.ProfileIneligibility{
		pb.ProfileIneligibility_PROFILE_INELIGIBILITY_HAS_MAXIMUM_LIFETIME,
		pb.ProfileIneligibility_PROFILE_INELIGIBILITY_GUEST_OS_UNSUPPORTED,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Ineligibility = %v, want %v", got, want)
	}
	for number, name := range pb.ProfileIneligibility_name {
		if number != 0 && !slices.Contains(got, pb.ProfileIneligibility(number)) {
			t.Errorf("schema declares an unused reason %s", name)
		}
	}
}
