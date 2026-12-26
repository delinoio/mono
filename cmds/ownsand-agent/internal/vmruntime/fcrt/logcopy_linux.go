// SPDX-License-Identifier: FSL-1.1-ALv2

package fcrt

import (
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

// logCopy carries the output of one firecracker child into its console log
// through a pipe that the agent owns.
//
// The child gets the write end as an *os.File, so os/exec starts no copying
// goroutine and exec.Cmd.Wait returns as soon as the child is reaped. With a
// plain io.Writer as Stdout, Wait would wait for exec's own copier, and a copy
// that is stuck in a stalled log write (a failing disk, a hung file system)
// never returns: the exit of the child would stay unpublished and every stop
// would time out. The agent's own copier ends instead after a bounded wait
// (see finish).
type logCopy struct {
	log  *vmruntime.CappedLog
	r, w *os.File
	// done closes when the copy ended: the pipe reached EOF or failed, and
	// the last write to the log returned.
	done chan struct{}
}

// newLogCopy creates the pipe for log. The caller assigns w to the child's
// Stdout and Stderr (one value, so both streams share the pipe), then calls
// started or abort.
func newLogCopy(log *vmruntime.CappedLog) (*logCopy, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	return &logCopy{log: log, r: r, w: w, done: make(chan struct{})}, nil
}

// started runs the copy after the child started. It closes the agent's copy
// of the write end, so that the read side reaches EOF once the child and its
// descendants closed theirs.
func (lc *logCopy) started() {
	lc.w.Close()
	go func() {
		defer close(lc.done)
		// The writer never reports an error, and a read error means that the
		// pipe was closed by finish or failed; the output is lost either way.
		_, _ = io.Copy(lc.log, lc.r)
	}()
}

// abort releases everything when the child did not start. No copy ran.
func (lc *logCopy) abort() {
	lc.w.Close()
	lc.r.Close()
	lc.log.Close()
}

// finish ends the copy and closes the log after the child was reaped. It
// waits up to drain for the buffered output to reach the log. When the copy
// has not ended by then, a descendant that kept the pipe open or a stalled log
// write holds it: finish closes the read end, which ends a blocked read,
// waits up to abandon for a blocked write, and then gives up on the copy
// without waiting further. A copy that is abandoned ends when its write
// returns; the closed log discards that write's remainder and every later
// one. Closing the log never waits for a stalled write.
//
// The diagnostics of finish run on their own goroutine: the sink of logger can
// stall, and the caller publishes the exit of the child only after finish
// returned.
func (lc *logCopy) finish(logger *slog.Logger, sandboxID string, drain, abandon time.Duration) {
	var diagnose func()
	timer := time.NewTimer(drain)
	select {
	case <-lc.done:
		timer.Stop()
	case <-timer.C:
		lc.r.Close()
		timer.Reset(abandon)
		select {
		case <-lc.done:
			diagnose = func() {
				logger.Warn("firecracker output pipe did not reach EOF after the child exit; closed it",
					"sandbox_id", sandboxID, "timeout", drain)
			}
		case <-timer.C:
			diagnose = func() {
				logger.Error("firecracker log write is stalled after the child exit; abandoning the output copy",
					"sandbox_id", sandboxID, "timeout", drain+abandon, "abandoned", true)
			}
		}
		timer.Stop()
	}
	lc.r.Close()
	closeErr := lc.log.Close()
	if diagnose == nil && closeErr == nil {
		return
	}
	go func() {
		if diagnose != nil {
			diagnose()
		}
		if closeErr != nil {
			logger.Warn("close firecracker log failed", "sandbox_id", sandboxID, "error", closeErr)
		}
	}()
}
