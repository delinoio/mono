// SPDX-License-Identifier: Apache-2.0

//go:build gateway_console

package console

import (
	"embed"
	"io/fs"
)

//go:embed dist/index.html dist/console/console.css dist/console/console.js dist/console/icon.svg dist/console/notices.txt dist/console/messages/*.js
var bundle embed.FS

var files fs.FS = bundle
