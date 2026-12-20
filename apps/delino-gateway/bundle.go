// SPDX-License-Identifier: Apache-2.0

//go:build gateway_console

package console

import "embed"

const indexFile = "dist/index.html"
const assetDir = "dist/console/"

var assetNames = []string{"console.css", "console.js"}

//go:embed dist/index.html dist/console/console.css dist/console/console.js
var files embed.FS
