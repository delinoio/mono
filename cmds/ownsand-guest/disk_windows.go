// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// growScript extends the partition of C: to the largest size that the disk
// allows and prints the sizes as JSON. The agent grows the VHDX of a
// sandbox to the requested disk size before the boot, and the image build
// places the Windows partition last on the disk without a recovery
// partition behind it, so the free space follows C:. Resize-Partition also
// moves the backup GPT header to the new end of the disk.
const growScript = `$ErrorActionPreference = 'Stop'
$p = Get-Partition -DriveLetter C
$max = (Get-PartitionSupportedSize -DriveLetter C).SizeMax
$before = $p.Size
if ($max -gt $before + 16MB) { Resize-Partition -DriveLetter C -Size $max }
[pscustomobject]@{ before = $before; after = (Get-Partition -DriveLetter C).Size; max = $max } | ConvertTo-Json -Compress`

// growSystemDisk extends the Windows partition (C:) to the end of its disk
// with the Storage module of PowerShell, which every Windows edition with
// the guest helper includes. The growth ends when ctx ends or after ten
// minutes; the end of ctx kills the PowerShell process, so a stopped
// service leaves no child behind.
func growSystemDisk(ctx context.Context, logger *slog.Logger) {
	ps := filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`)
	growSystemDiskWith(ctx, logger, ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", growScript)
}

// growCommandWaitDelay bounds the wait for the output of a killed grow
// command: a process that inherited its output pipe could otherwise keep
// the wait open after the kill.
const growCommandWaitDelay = 2 * time.Second

// growSystemDiskWith runs the grow command name with args under ctx and
// logs its result. Tests run a stand-in command here.
func growSystemDiskWith(ctx context.Context, logger *slog.Logger, name string, args ...string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	start := time.Now()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = growCommandWaitDelay
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if err != nil {
		// The output holds sizes and PowerShell error records only.
		logger.Warn("grow the system disk failed", "error", err, "output", text)
		return
	}
	var sizes struct {
		Before int64 `json:"before"`
		After  int64 `json:"after"`
		Max    int64 `json:"max"`
	}
	if err := json.Unmarshal([]byte(text), &sizes); err != nil {
		logger.Warn("grow the system disk: unexpected output", "output", text)
		return
	}
	logger.Info("system disk checked", "before_bytes", sizes.Before, "after_bytes", sizes.After,
		"grown", sizes.After > sizes.Before, "duration_ms", time.Since(start).Milliseconds())
}
