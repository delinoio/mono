// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build sandcrew_release

package bridgedist

import (
	"embed"
	"io/fs"
)

//go:embed binaries/*
var bundle embed.FS
var embedded fs.FS = bundle
