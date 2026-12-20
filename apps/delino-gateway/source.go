// SPDX-License-Identifier: Apache-2.0

//go:build !gateway_console

package console

import "embed"

const indexFile = "src/index.html"
const assetDir = "src/"

var assetNames = []string{"console.css", "console.js", "operations.js"}

//go:embed src/index.html src/console.css src/console.js src/operations.js
var files embed.FS
