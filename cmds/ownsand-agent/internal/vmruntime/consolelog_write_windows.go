// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"os"
	"runtime"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// threadTerminate is the thread access right that CancelSynchronousIo needs.
const threadTerminate = 0x0001

// cancelRetryDelay is the wait between two cancel requests for one write.
const cancelRetryDelay = 10 * time.Millisecond

// procCancelSynchronousIo is declared here because x/sys/windows does not
// wrap the call.
var procCancelSynchronousIo = windows.NewLazySystemDLL("kernel32.dll").NewProc("CancelSynchronousIo")

// logFileWriter performs the file writes of one CappedLog so that a stalled
// write can be canceled. The log file is a synchronous handle, and Go closes
// such a handle only after its pending WriteFile returned, so closing the
// file does not end the write and waits for it instead. CancelSynchronousIo
// ends it, and it needs the thread that runs the write.
type logFileWriter struct {
	mu      sync.Mutex
	stopped bool // stop was called; no further write starts
	// thread and done belong to the write in progress; both are zero when no
	// write runs. thread is only used under mu, which the writer takes before
	// it closes the handle.
	thread windows.Handle
	done   chan struct{}
}

// write writes p to f on a locked thread that stop can cancel.
func (w *logFileWriter) write(f *os.File, p []byte) (int, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	thread, err := windows.OpenThread(threadTerminate, false, windows.GetCurrentThreadId())
	if err != nil {
		// The write still runs; stop then cannot cancel it and only waits.
		thread = 0
	} else {
		defer windows.CloseHandle(thread)
	}
	done := make(chan struct{})
	w.mu.Lock()
	if w.stopped {
		w.mu.Unlock()
		return 0, os.ErrClosed
	}
	w.thread, w.done = thread, done
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.thread, w.done = 0, nil
		w.mu.Unlock()
		close(done)
	}()
	return f.Write(p)
}

// stop lets no further write start and cancels the write in progress.
// canceled reports that a write was in progress. ended is false when that
// write did not return within wait, for example because the driver of the
// file system does not support cancellation.
func (w *logFileWriter) stop(wait time.Duration) (canceled, ended bool) {
	deadline := time.After(wait)
	for {
		w.mu.Lock()
		w.stopped = true
		done := w.done
		if done != nil && w.thread != 0 {
			// The request fails with ERROR_NOT_FOUND while the thread has not
			// entered WriteFile yet, so it is repeated until the write ends.
			_, _, _ = procCancelSynchronousIo.Call(uintptr(w.thread))
		}
		w.mu.Unlock()
		if done == nil {
			return canceled, true
		}
		canceled = true
		select {
		case <-done:
			return canceled, true
		case <-deadline:
			return canceled, false
		case <-time.After(cancelRetryDelay):
		}
	}
}
