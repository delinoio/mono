// SPDX-License-Identifier: FSL-1.1-ALv2

package guestlisten

import "golang.org/x/sys/windows"

// renameNoReplace renames the entry from to the path to, and fails when to
// already holds an entry. Unlike os.Rename, MoveFile does not replace one.
func renameNoReplace(from, to string) error {
	fromPtr, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	toPtr, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFile(fromPtr, toPtr)
}
