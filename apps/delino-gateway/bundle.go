// SPDX-License-Identifier: Apache-2.0

//go:build gateway_console

package console

import (
	"embed"
	"io/fs"
)

//go:embed dist/index.html dist/console/console.css dist/console/console.js dist/console/notices.txt
var bundle embed.FS

var files fs.FS = bundle
