// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package vmruntime

import (
	"os"
	"time"
)

// logFileWriter performs the file writes of one CappedLog. Outside Windows,
// closing a log file does not wait for a stalled write, so there is nothing
// to cancel.
type logFileWriter struct{}

func (*logFileWriter) write(f *os.File, p []byte) (int, error) { return f.Write(p) }

func (*logFileWriter) stop(time.Duration) (canceled, ended bool) { return false, true }
