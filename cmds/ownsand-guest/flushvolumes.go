// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"errors"
	"fmt"
	"strings"
)

type guestVolume struct {
	guidPath string
	fixed    bool
}

func flushFixedVolumes(list func() ([]guestVolume, error), flush func(string) error) error {
	volumes, err := list()
	var failures []error
	if err != nil {
		failures = append(failures, fmt.Errorf("ownsand-guest: list volumes: %w", err))
	}

	seen := make(map[string]struct{})
	for _, volume := range volumes {
		if !volume.fixed {
			continue
		}
		key := strings.ToLower(volume.guidPath)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		// CreateFile opens the volume itself when the GUID path has no trailing backslash.
		if err := flush(strings.TrimSuffix(volume.guidPath, `\`)); err != nil {
			failures = append(failures, fmt.Errorf("ownsand-guest: flush %s: %w", volume.guidPath, err))
		}
	}
	return errors.Join(failures...)
}
