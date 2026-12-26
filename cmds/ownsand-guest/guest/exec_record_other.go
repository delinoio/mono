// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !linux

package guest

import (
	"log/slog"
	"time"
)

// Only Linux guests record exec timeouts for a replacement helper. On the
// other guests the timeout lives only in the helper that started the command.

type execRecords struct{}

type execRecord struct{}

func openExecRecords(string, *slog.Logger) *execRecords { return nil }

func (*execRecords) prepare(string, int, time.Duration, *slog.Logger) *execRecord { return nil }

func (*execRecord) persist() {}

func (*execRecord) terminating() {}

func (*execRecord) remove() {}

func (*execManager) recoverTimeouts() {}
