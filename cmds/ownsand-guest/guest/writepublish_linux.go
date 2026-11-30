// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import "golang.org/x/sys/unix"

// Open the parent for relative lookups and rename.
const writeParentAccess = unix.O_PATH
