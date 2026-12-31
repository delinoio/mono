// SPDX-License-Identifier: FSL-1.1-ALv2

package prototime

import (
	"testing"
	"time"
)

func TestTimestamp(t *testing.T) {
	t.Parallel()
	if got := Timestamp(time.Time{}); got != nil {
		t.Fatalf("Timestamp(zero) = %v, want nil", got)
	}
	want := time.Date(2026, time.January, 2, 3, 4, 5, 678, time.UTC)
	if got := Timestamp(want); got == nil || !got.AsTime().Equal(want) {
		t.Fatalf("Timestamp(%v) = %v, want %v", want, got, want)
	}
}

func TestTimestampPtr(t *testing.T) {
	t.Parallel()
	if got := TimestampPtr(nil); got != nil {
		t.Fatalf("TimestampPtr(nil) = %v, want nil", got)
	}
	want := time.Date(2026, time.January, 2, 3, 4, 5, 678, time.UTC)
	value := want
	if got := TimestampPtr(&value); got == nil || !got.AsTime().Equal(want) {
		t.Fatalf("TimestampPtr(%v) = %v, want %v", value, got, want)
	}
}
