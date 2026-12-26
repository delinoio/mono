// SPDX-License-Identifier: Apache-2.0

//go:build !gateway_console

package console

import "io/fs"

// Go-only builds support the API and CLI without requiring Node or generated assets.
var files fs.FS
