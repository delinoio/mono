// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestFlushFixedVolumes(t *testing.T) {
	t.Parallel()

	const (
		lettered  = `\\?\Volume{e8b123dc-2d46-46f7-a0d3-fc7bf03642c5}`
		mountOnly = `\\?\Volume{b3d6923e-0e31-472e-b12d-ed12320a0fdf}`
		removable = `\\?\Volume{e4d7df67-3f44-4fee-bb86-90064f98d4fd}`
	)
	list := func() ([]guestVolume, error) {
		// C: and C:\data can refer to the same volume GUID. A volume
		// mounted only at C:\extra has its own GUID and no drive letter.
		return []guestVolume{
			{guidPath: lettered + `\`, fixed: true},
			{guidPath: mountOnly + `\`, fixed: true},
			{guidPath: strings.ToUpper(lettered) + `\`, fixed: true},
			{guidPath: removable + `\`},
		}, nil
	}
	var flushed []string
	err := flushFixedVolumes(list, func(path string) error {
		flushed = append(flushed, path)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{lettered, mountOnly}; !slices.Equal(flushed, want) {
		t.Errorf("flushed %q, want %q", flushed, want)
	}
}

func TestFlushFixedVolumesReportsFailures(t *testing.T) {
	t.Parallel()

	const (
		first  = `\\?\Volume{e8b123dc-2d46-46f7-a0d3-fc7bf03642c5}`
		second = `\\?\Volume{b3d6923e-0e31-472e-b12d-ed12320a0fdf}`
	)
	listErr := errors.New("enumeration failed")
	flushErr := errors.New("flush failed")
	list := func() ([]guestVolume, error) {
		return []guestVolume{
			{guidPath: first + `\`, fixed: true},
			{guidPath: second + `\`, fixed: true},
		}, listErr
	}
	var flushed []string
	err := flushFixedVolumes(list, func(path string) error {
		flushed = append(flushed, path)
		if path == first {
			return flushErr
		}
		return nil
	})
	if !errors.Is(err, listErr) || !errors.Is(err, flushErr) || !strings.Contains(err.Error(), first) {
		t.Errorf("got %v, want enumeration error and flush error for %s", err, first)
	}
	if want := []string{first, second}; !slices.Equal(flushed, want) {
		t.Errorf("attempted %q, want %q", flushed, want)
	}
}
