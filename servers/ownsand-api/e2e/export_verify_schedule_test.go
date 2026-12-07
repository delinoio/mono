// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"strings"
	"testing"
	"time"
)

func TestCheckExportVerifySchedule(t *testing.T) {
	t.Parallel()

	at := func(clock string) time.Time {
		parsed, err := time.Parse(time.RFC3339Nano, "2026-01-01T"+clock+"Z")
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	ptr := func(v time.Time) *time.Time { return &v }
	const delay = 15 * time.Minute
	// The first export finished between 15:44:30 and 15:45:00, so its
	// deadline is 16:00 at the latest. The second export finished between
	// 15:50:00 and 15:51:00, more than five minutes after the first window
	// started, so a check against the end of the second export alone would
	// not fit the first deadline.
	first := exportWindow{start: at("15:44:30"), end: at("15:45:00")}
	second := exportWindow{start: at("15:50:00"), end: at("15:51:00")}

	for _, test := range []struct {
		name     string
		verified bool
		after    *time.Time
		window   exportWindow
		wantErr  string
	}{
		{"first inside own window", false, ptr(at("16:00:00")), first, ""},
		{"second inside own window", false, ptr(at("16:06:00")), second, ""},
		{"lower bound is inclusive", false, ptr(at("15:44:30").Add(delay)), first, ""},
		{"upper bound is inclusive", false, ptr(at("15:45:00").Add(delay)), first, ""},
		{"first deadline before its window", false, ptr(at("15:54:00")), first, "export_verify_after"},
		{"first deadline after its window", false, ptr(at("16:01:00")), first, "export_verify_after"},
		{"second deadline of the first export", false, ptr(at("16:06:00")), first, "export_verify_after"},
		{"first deadline of the second export", false, ptr(at("16:00:00")), second, "export_verify_after"},
		{"absent deadline", false, nil, first, "no export_verify_after"},
		{"already verified", true, ptr(at("16:00:00")), first, "already verified"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := checkExportVerifySchedule("snap-1", test.verified, test.after, test.window, delay)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("checkExportVerifySchedule = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) || !strings.Contains(err.Error(), "snap-1") {
				t.Fatalf("checkExportVerifySchedule = %v, want an error that names snap-1 and contains %q", err, test.wantErr)
			}
		})
	}

	t.Run("sub-microsecond window bounds use database precision", func(t *testing.T) {
		t.Parallel()

		window := exportWindow{start: at("15:44:30.0000004"), end: at("15:45:00.0000006")}
		// The database stores microseconds: the truncated lower bound and the
		// rounded-up upper bound are the widest values that it can hold.
		for _, after := range []time.Time{at("15:59:30"), at("16:00:00.000001")} {
			if err := checkExportVerifySchedule("snap-1", false, ptr(after), window, delay); err != nil {
				t.Errorf("deadline %s: %v", after.Format(time.RFC3339Nano), err)
			}
		}
		for _, after := range []time.Time{at("15:59:29.999999"), at("16:00:00.000002")} {
			if err := checkExportVerifySchedule("snap-1", false, ptr(after), window, delay); err == nil {
				t.Errorf("deadline %s outside the microsecond bounds was accepted", after.Format(time.RFC3339Nano))
			}
		}
	})
}

func TestCheckExportObjectSizes(t *testing.T) {
	t.Parallel()

	want := map[string]int{"p/part-1": 4, "p/part-2": 4, "p/manifest": 9}
	for _, test := range []struct {
		name string
		got  map[string]int
		ok   bool
	}{
		{"identical", map[string]int{"p/part-1": 4, "p/part-2": 4, "p/manifest": 9}, true},
		{"missing key", map[string]int{"p/part-1": 4, "p/manifest": 9}, false},
		{"changed size", map[string]int{"p/part-1": 4, "p/part-2": 5, "p/manifest": 9}, false},
		{"extra key", map[string]int{"p/part-1": 4, "p/part-2": 4, "p/manifest": 9, "p/extra": 1}, false},
		{"replaced key", map[string]int{"p/part-1": 4, "p/part-2": 4, "p/other": 9}, false},
		{"empty", map[string]int{}, false},
		{"nil", nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			err := checkExportObjectSizes(want, test.got)
			if test.ok != (err == nil) {
				t.Fatalf("checkExportObjectSizes = %v, want ok %v", err, test.ok)
			}
			if err != nil && (!strings.Contains(err.Error(), "p/part-2=4") || !strings.Contains(err.Error(), "want")) {
				t.Fatalf("error %q does not show the expected objects", err)
			}
		})
	}
}
