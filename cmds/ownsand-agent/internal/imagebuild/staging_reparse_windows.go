// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import "golang.org/x/sys/windows"

// nameSurrogate reports whether the reparse point at path stands for another
// named entity, as a junction does. Other reparse points, such as cloud
// placeholders, keep the meaning of their own path. path must name a reparse
// point. FindFirstFile reads the tag from the parent directory, so it does not
// open the entry.
func nameSurrogate(path string) (bool, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	var data windows.Win32finddata
	handle, err := windows.FindFirstFile(name, &data)
	if err != nil {
		return false, err
	}
	if err := windows.FindClose(handle); err != nil {
		return false, err
	}
	// Bit 29 of a reparse tag marks a name surrogate (IsReparseTagNameSurrogate).
	return data.Reserved0&0x20000000 != 0, nil
}
