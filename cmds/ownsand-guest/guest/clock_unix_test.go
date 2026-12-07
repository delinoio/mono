// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux || darwin

package guest

import (
	"math"
	"reflect"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestSplitTimevalRoundsUpAndCarries(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		in       time.Time
		wantSec  int64
		wantUsec int64
	}{
		{"year 2300 does not overflow", time.Unix(10413792000, 0).UTC(), 10413792000, 0},
		{"year 2300 with microseconds", time.Unix(10413792000, 123456000).UTC(), 10413792000, 123456},
		{"sub-microsecond remainder rounds up", time.Date(2026, 1, 1, 0, 0, 0, 123456001, time.UTC), 1767225600, 123457},
		{"exact microsecond stays", time.Date(2026, 1, 1, 0, 0, 0, 123456000, time.UTC), 1767225600, 123456},
		{"999999999 ns carries into seconds", time.Date(2026, 1, 1, 0, 0, 0, 999999999, time.UTC), 1767225601, 0},
		{"999999001 ns carries into seconds", time.Date(2026, 1, 1, 0, 0, 0, 999999001, time.UTC), 1767225601, 0},
		{"999999000 ns does not carry", time.Date(2026, 1, 1, 0, 0, 0, 999999000, time.UTC), 1767225600, 999999},
		{"before the epoch", time.Unix(-1, 500000000).UTC(), -1, 500000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sec, usec := splitTimeval(tc.in)
			if sec != tc.wantSec || usec != tc.wantUsec {
				t.Fatalf("splitTimeval = (%d, %d), want (%d, %d)", sec, usec, tc.wantSec, tc.wantUsec)
			}
		})
	}
}

func TestTimevalForFillsPlatformStruct(t *testing.T) {
	t.Parallel()
	const seconds int64 = 10413792000
	tv, err := timevalFor(time.Unix(seconds, 0).UTC())
	if reflect.TypeOf(tv.Sec).Bits() == 32 {
		if err == nil {
			t.Fatalf("timevalFor returned no error for %d seconds with a 32-bit seconds field", seconds)
		}
		if tv != (unix.Timeval{}) {
			t.Fatalf("timevalFor = %+v, want a zero timeval on error", tv)
		}
		return
	}
	if err != nil {
		t.Fatalf("timevalFor returned an error for %d seconds: %v", seconds, err)
	}
	if int64(tv.Sec) != seconds || tv.Usec != 0 {
		t.Fatalf("timevalFor = (%d, %d), want (%d, 0)", tv.Sec, tv.Usec, seconds)
	}
}

func TestTimevalForCarryReachesStruct(t *testing.T) {
	t.Parallel()
	tv, err := timevalFor(time.Date(2026, 1, 1, 0, 0, 0, 999999999, time.UTC))
	if err != nil {
		t.Fatalf("timevalFor returned an error: %v", err)
	}
	if int64(tv.Sec) != 1767225601 || int64(tv.Usec) != 0 {
		t.Fatalf("timevalFor = (%d, %d), want (1767225601, 0)", tv.Sec, tv.Usec)
	}
}

// TestTimevalForRoundingCarryAtInt32Limit covers a time whose microseconds
// round up to 1,000,000 at the largest int32 second. The carry moves the
// seconds past math.MaxInt32, so a 32-bit seconds field must reject the value
// while a 64-bit field holds it. The range check must run after the carry.
func TestTimevalForRoundingCarryAtInt32Limit(t *testing.T) {
	t.Parallel()
	wide := reflect.TypeOf(unix.Timeval{}.Sec).Bits() != 32
	tests := []struct {
		name     string
		nsec     int
		wantSec  int64
		wantUsec int64
		wantErr  bool // expected on 32-bit platforms only
	}{
		{name: "rounding carries past int32", nsec: 999999001, wantSec: math.MaxInt32 + 1, wantUsec: 0, wantErr: true},
		{name: "last representable microsecond", nsec: 999999000, wantSec: math.MaxInt32, wantUsec: 999999},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tv, err := timevalFor(time.Unix(math.MaxInt32, int64(tc.nsec)).UTC())
			if tc.wantErr && !wide {
				if err == nil {
					t.Fatalf("timevalFor returned no error for a carry to %d seconds with a 32-bit seconds field", tc.wantSec)
				}
				if tv != (unix.Timeval{}) {
					t.Fatalf("timevalFor = %+v, want a zero timeval on error", tv)
				}
				return
			}
			if err != nil {
				t.Fatalf("timevalFor returned an error: %v", err)
			}
			if int64(tv.Sec) != tc.wantSec || int64(tv.Usec) != tc.wantUsec {
				t.Fatalf("timevalFor = (%d, %d), want (%d, %d)", tv.Sec, tv.Usec, tc.wantSec, tc.wantUsec)
			}
		})
	}
}

func TestFitsIntegerNarrowFields(t *testing.T) {
	t.Parallel()
	var narrow int32 = 7
	if fitsInteger(&narrow, 10413792000) {
		t.Fatal("fitsInteger accepted a value that does not fit int32")
	}
	if narrow != 7 {
		t.Fatalf("fitsInteger changed the destination to %d on failure", narrow)
	}
	if !fitsInteger(&narrow, math.MaxInt32) || narrow != math.MaxInt32 {
		t.Fatalf("fitsInteger rejected math.MaxInt32 or stored %d", narrow)
	}
	if fitsInteger(&narrow, math.MinInt32-1) {
		t.Fatal("fitsInteger accepted a value below int32")
	}
	var wide int64
	if !fitsInteger(&wide, 10413792000) || wide != 10413792000 {
		t.Fatalf("fitsInteger rejected or mis-stored an int64 value: %d", wide)
	}
}
