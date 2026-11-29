// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"io"
	"os"
	"time"
)

// consoleDrain owns the output pipe of one VM attempt.
type consoleDrain struct {
	reader *os.File
	done   chan struct{}
}

// startConsoleDrain copies guest output to the capped log. The log consumes
// bytes above the cap so the guest can continue writing to the pipe.
func startConsoleDrain(reader *os.File, log io.Writer) *consoleDrain {
	drain := &consoleDrain{reader: reader, done: make(chan struct{})}
	go func() {
		defer close(drain.done)
		defer reader.Close()
		_, _ = io.Copy(log, reader)
	}()
	return drain
}

// finish waits for EOF after VM termination. If the framework keeps the write
// end open, closing the reader interrupts its pending read. Join the drain
// before another attempt can write to the shared log.
func (d *consoleDrain) finish(timeout time.Duration) (timedOut bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-d.done:
		return false
	case <-timer.C:
		d.abort()
		return true
	}
}

func (d *consoleDrain) abort() {
	_ = d.reader.Close()
	<-d.done
}
