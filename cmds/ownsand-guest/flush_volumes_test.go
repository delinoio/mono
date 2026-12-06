// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

// fakeVolume describes one volume of the fake Windows volume API.
type fakeVolume struct {
	guid   string // `\\?\Volume{...}\`
	mounts []string
	kind   uint32
	// kinds overrides kind for a mount path, so that one volume can list a
	// stale mount path (DRIVE_NO_ROOT_DIR) next to a fixed one.
	kinds    map[string]uint32
	mountErr error
	flushErr error
}

type fakeVolumes struct {
	volumes []fakeVolume
	// enumErr is returned by next after the volume at index enumErrAt.
	enumErr   error
	enumErrAt int

	flushed       []string
	closeCalls    int
	driveTypeArgs []string
}

func (f *fakeVolumes) enumerate() volumeEnumerator { return &fakeEnumerator{f: f} }

func (f *fakeVolumes) mountPaths(guid string) ([]string, error) {
	for _, v := range f.volumes {
		if v.guid == guid {
			return v.mounts, v.mountErr
		}
	}
	return nil, errors.New("unknown volume")
}

func (f *fakeVolumes) driveType(root string) uint32 {
	f.driveTypeArgs = append(f.driveTypeArgs, root)
	for _, v := range f.volumes {
		for _, m := range v.mounts {
			if m == root {
				if k, ok := v.kinds[m]; ok {
					return k
				}
				return v.kind
			}
		}
	}
	return 0
}

func (f *fakeVolumes) flush(path string) error {
	f.flushed = append(f.flushed, path)
	for _, v := range f.volumes {
		if strings.TrimSuffix(v.guid, `\`) == path {
			return v.flushErr
		}
	}
	return nil
}

type fakeEnumerator struct {
	f *fakeVolumes
	i int
}

func (e *fakeEnumerator) next() (string, error) {
	if e.f.enumErr != nil && e.i == e.f.enumErrAt {
		return "", e.f.enumErr
	}
	if e.i >= len(e.f.volumes) {
		return "", io.EOF
	}
	e.i++
	return e.f.volumes[e.i-1].guid, nil
}

func (e *fakeEnumerator) close() { e.f.closeCalls++ }

const (
	volC       = `\\?\Volume{11111111-1111-1111-1111-111111111111}\`
	volData    = `\\?\Volume{22222222-2222-2222-2222-222222222222}\`
	volUSB     = `\\?\Volume{33333333-3333-3333-3333-333333333333}\`
	volHidden  = `\\?\Volume{44444444-4444-4444-4444-444444444444}\`
	driveFixed = driveTypeFixed
	driveRemov = 2
)

func TestFlushVolumesFlushesEachFixedMountedVolumeOnce(t *testing.T) {
	t.Parallel()
	f := &fakeVolumes{volumes: []fakeVolume{
		{guid: volC, mounts: []string{`C:\`, `C:\mnt\c-alias\`}, kind: driveFixed},
		{guid: volData, mounts: []string{`C:\mounts\data\`, `C:\mounts\data-alias\`}, kind: driveFixed},
		{guid: volUSB, mounts: []string{`E:\`}, kind: driveRemov},
		{guid: volHidden, kind: driveFixed},
	}}
	var stderr bytes.Buffer
	if code := flushVolumes(f, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	want := []string{strings.TrimSuffix(volC, `\`), strings.TrimSuffix(volData, `\`)}
	if !reflect.DeepEqual(f.flushed, want) {
		t.Fatalf("flushed = %q, want %q", f.flushed, want)
	}
	if f.closeCalls != 1 {
		t.Fatalf("enumeration closed %d times, want 1", f.closeCalls)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected diagnostics %q", stderr.String())
	}
}

func TestFlushVolumesFolderOnlyVolumeIsFlushed(t *testing.T) {
	t.Parallel()
	f := &fakeVolumes{volumes: []fakeVolume{
		{guid: volData, mounts: []string{`C:\mounts\data\`}, kind: driveFixed},
	}}
	if code := flushVolumes(f, io.Discard); code != 0 {
		t.Fatalf("exit code = %d", code)
	}
	if want := []string{strings.TrimSuffix(volData, `\`)}; !reflect.DeepEqual(f.flushed, want) {
		t.Fatalf("flushed = %q, want %q", f.flushed, want)
	}
	if want := []string{`C:\mounts\data\`}; !reflect.DeepEqual(f.driveTypeArgs, want) {
		t.Fatalf("drive type roots = %q, want %q", f.driveTypeArgs, want)
	}
}

func TestFlushVolumesUsesFirstFixedMountPath(t *testing.T) {
	t.Parallel()
	const (
		stale  = `Z:\`
		fixed  = `C:\mounts\data\`
		fixed2 = `D:\`
		noRoot = 1 // DRIVE_NO_ROOT_DIR
	)
	f := &fakeVolumes{volumes: []fakeVolume{
		{guid: volData, mounts: []string{stale, fixed, fixed2}, kinds: map[string]uint32{stale: noRoot, fixed: driveFixed, fixed2: driveFixed}},
		{guid: volUSB, mounts: []string{stale, `E:\`}, kinds: map[string]uint32{stale: noRoot, `E:\`: driveRemov}},
	}}
	var stderr bytes.Buffer
	if code := flushVolumes(f, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	if want := []string{strings.TrimSuffix(volData, `\`)}; !reflect.DeepEqual(f.flushed, want) {
		t.Fatalf("flushed = %q, want %q", f.flushed, want)
	}
	// The first volume stops at its first fixed path; the second checks both paths.
	if want := []string{stale, fixed, stale, `E:\`}; !reflect.DeepEqual(f.driveTypeArgs, want) {
		t.Fatalf("drive type roots = %q, want %q", f.driveTypeArgs, want)
	}
}

func TestFlushVolumesDiagnosticNamesTheFixedMountPath(t *testing.T) {
	t.Parallel()
	f := &fakeVolumes{volumes: []fakeVolume{
		{guid: volData, mounts: []string{`Z:\`, `C:\mounts\data\`}, kinds: map[string]uint32{`Z:\`: 1, `C:\mounts\data\`: driveFixed}, flushErr: errors.New("flush boom")},
	}}
	var stderr bytes.Buffer
	if code := flushVolumes(f, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if got := stderr.String(); !strings.Contains(got, `(C:\mounts\data\)`) || strings.Contains(got, `Z:\`) {
		t.Fatalf("diagnostic %q does not name the fixed mount path only", got)
	}
}

func TestFlushVolumesContinuesAfterPerVolumeErrors(t *testing.T) {
	t.Parallel()
	for name, first := range map[string]fakeVolume{
		"mount path lookup": {guid: volC, mounts: []string{`C:\`}, kind: driveFixed, mountErr: errors.New("lookup boom")},
		"flush":             {guid: volC, mounts: []string{`C:\`}, kind: driveFixed, flushErr: errors.New("flush boom")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &fakeVolumes{volumes: []fakeVolume{
				first,
				{guid: volData, mounts: []string{`C:\mounts\data\`}, kind: driveFixed},
			}}
			var stderr bytes.Buffer
			if code := flushVolumes(f, &stderr); code != 1 {
				t.Fatalf("exit code = %d, want 1", code)
			}
			if !strings.Contains(stderr.String(), "boom") || !strings.Contains(stderr.String(), volC) {
				t.Fatalf("diagnostic %q does not name the failed volume and cause", stderr.String())
			}
			if last := f.flushed[len(f.flushed)-1]; last != strings.TrimSuffix(volData, `\`) {
				t.Fatalf("second volume was not flushed, flushed = %q", f.flushed)
			}
		})
	}
}

func TestFlushVolumesReportsEnumerationFailureAndClosesHandle(t *testing.T) {
	t.Parallel()
	f := &fakeVolumes{
		volumes: []fakeVolume{
			{guid: volC, mounts: []string{`C:\`}, kind: driveFixed},
			{guid: volData, mounts: []string{`C:\mounts\data\`}, kind: driveFixed},
		},
		enumErr:   errors.New("enum boom"),
		enumErrAt: 1,
	}
	var stderr bytes.Buffer
	if code := flushVolumes(f, &stderr); code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "list volumes: enum boom") {
		t.Fatalf("diagnostic %q", stderr.String())
	}
	if want := []string{strings.TrimSuffix(volC, `\`)}; !reflect.DeepEqual(f.flushed, want) {
		t.Fatalf("flushed = %q, want %q", f.flushed, want)
	}
	if f.closeCalls != 1 {
		t.Fatalf("enumeration closed %d times, want 1", f.closeCalls)
	}
}

func TestFlushVolumesWithoutVolumesSucceeds(t *testing.T) {
	t.Parallel()
	f := &fakeVolumes{}
	if code := flushVolumes(f, io.Discard); code != 0 || len(f.flushed) != 0 || f.closeCalls != 1 {
		t.Fatalf("code %d flushed %q closed %d", code, f.flushed, f.closeCalls)
	}
}

func utf16Multi(paths ...string) []uint16 {
	var out []uint16
	for _, p := range paths {
		for _, r := range p {
			out = append(out, uint16(r))
		}
		out = append(out, 0)
	}
	return append(out, 0)
}

func TestQueryMountPathsRetriesWithTheReturnedLength(t *testing.T) {
	t.Parallel()
	want := []string{`C:\`, `C:\mounts\` + strings.Repeat("d", 300) + `\`}
	data := utf16Multi(want...)
	var sizes []int
	got, err := queryMountPaths(func(buf []uint16, n *uint32) error {
		sizes = append(sizes, len(buf))
		if len(buf) < len(data) {
			*n = uint32(len(data))
			return errMoreData
		}
		copy(buf, data)
		*n = uint32(len(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("paths = %q, want %q", got, want)
	}
	if len(sizes) != 2 || sizes[1] != len(data) {
		t.Fatalf("buffer sizes = %v, want a retry with %d", sizes, len(data))
	}
}

func TestQueryMountPathsGrowsWhenTheReturnedLengthDoesNotHelp(t *testing.T) {
	t.Parallel()
	calls := 0
	_, err := queryMountPaths(func(buf []uint16, n *uint32) error {
		calls++
		*n = 1
		if calls < 3 {
			return errMoreData
		}
		copy(buf, utf16Multi())
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
}

func TestQueryMountPathsGivesUpAndReturnsOtherErrors(t *testing.T) {
	t.Parallel()
	calls := 0
	if _, err := queryMountPaths(func([]uint16, *uint32) error { calls++; return errMoreData }); !errors.Is(err, errMoreData) || calls != maxMountPathAttempts {
		t.Fatalf("err %v after %d calls", err, calls)
	}
	boom := errors.New("boom")
	if _, err := queryMountPaths(func([]uint16, *uint32) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestSplitMultiStringHandlesEmptyAndUnterminatedInput(t *testing.T) {
	t.Parallel()
	if got := splitMultiString(utf16Multi()); len(got) != 0 {
		t.Fatalf("empty list = %q", got)
	}
	if got := splitMultiString([]uint16{'C', ':', '\\'}); !reflect.DeepEqual(got, []string{`C:\`}) {
		t.Fatalf("unterminated = %q", got)
	}
}
