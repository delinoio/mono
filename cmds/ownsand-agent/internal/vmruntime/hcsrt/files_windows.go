// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
	"github.com/delinoio/mono/cmds/ownsand-agent/internal/vmruntime"
)

var procCopyFileExW = windows.NewLazySystemDLL("kernel32.dll").NewProc("CopyFileExW")

// copyFileFailIfExists is COPY_FILE_FAIL_IF_EXISTS of CopyFileExW.
const copyFileFailIfExists = 0x1

// copyFile copies src to dst with CopyFileExW, which clones blocks on ReFS
// volumes, and makes dst writable. The copy ends early with the error of ctx
// once ctx ends: CopyFileExW polls a cancel flag that a goroutine sets when
// ctx ends, and the system deletes the partial destination file when the
// copy is canceled. A caller whose copy must not be interrupted passes
// context.Background().
func copyFile(ctx context.Context, src, dst string) error {
	return copyFileWithProgress(ctx, src, dst, nil)
}

// copyFileWithProgress lets tests attach a native progress routine to this call
// and observe the cancellation flag and watcher's completion.
func copyFileWithProgress(ctx context.Context, src, dst string, progress func(*int32, <-chan struct{}) (uintptr, unsafe.Pointer)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = os.Remove(dst)
	// CopyFileExW calls made directly do not get the extended-length paths
	// that os uses, so a long state path needs the prefix without Win32
	// long-path opt-in. Errors still name the original src.
	s, err := windows.UTF16PtrFromString(store.Win32StatePath(src))
	if err != nil {
		return err
	}
	d, err := windows.UTF16PtrFromString(store.Win32StatePath(dst))
	if err != nil {
		return err
	}
	// cancel is the BOOL that CopyFileExW polls. It lives on the heap, because
	// the goroutine below writes it while the call runs.
	cancel := new(int32)
	copying := make(chan struct{})
	watcherDone := make(chan struct{})
	var progressRoutine uintptr
	var progressData unsafe.Pointer
	if progress != nil {
		progressRoutine, progressData = progress(cancel, watcherDone)
	}
	go func() {
		defer close(watcherDone)
		select {
		case <-ctx.Done():
			atomic.StoreInt32(cancel, 1)
		case <-copying:
		}
	}()
	ok, _, e := procCopyFileExW.Call(uintptr(unsafe.Pointer(s)), uintptr(unsafe.Pointer(d)), progressRoutine, uintptr(progressData), uintptr(unsafe.Pointer(cancel)), copyFileFailIfExists)
	close(copying)
	<-watcherDone
	runtime.KeepAlive(cancel)
	if ok == 0 {
		if errors.Is(e, windows.ERROR_REQUEST_ABORTED) && ctx.Err() != nil {
			// The system removes the partial file; remove it again in case
			// the abort left it behind.
			_ = os.Remove(dst)
			return ctx.Err()
		}
		return fmt.Errorf("hcsrt: copy %s: %w", src, e)
	}
	// A copy that completed after ctx ended is kept: the caller checks ctx
	// at its own publication boundary.
	return os.Chmod(dst, 0o600)
}

// removeAll removes a VM directory. The Hyper-V worker process can hold the
// disk open for a moment after the compute system ended, so the removal
// retries sharing violations for up to removeTimeout.
func removeAll(dir string) error {
	deadline := time.Now().Add(removeTimeout)
	for {
		err := os.RemoveAll(dir)
		if err == nil || time.Now().After(deadline) {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// removeVMFiles removes a VM directory after its VM stopped and its console
// copy ended. Only after the removal succeeded does it release the cap-event
// entry of console.log: a directory that stays keeps its log and its entry.
func removeVMFiles(dir string) error {
	if err := removeAll(dir); err != nil {
		return err
	}
	vmruntime.ForgetCappedLog(filepath.Join(dir, consoleFile))
	return nil
}

// resetRemoveAllFunc removes the VM directory in resetVMDir. It is a variable
// only so that a test can observe the first removal attempt and check that the
// stop of a leftover compute system finished before it, without a Hyper-V
// host; it does not change behavior. Remove it when the HCS calls sit behind
// an interface and a fake system can hold the disk open.
var resetRemoveAllFunc = removeAll

// resetVMDir prepares an empty VM directory for a new create. A compute system
// with the sandbox ID can be left from a failed earlier attempt and hold its
// disk open, so the system is stopped before the directory is removed.
// Removing the directory first would fail with a sharing violation until
// removeTimeout. An unknown stop outcome is only logged: the create goes on,
// and the compute system creation reports the conflict if the system is still
// there.
func (r *Runtime) resetVMDir(sandboxID, dir string) error {
	if err := r.stopOrphan(sandboxID); err != nil {
		r.logger.Warn("create goes on although the stop of a leftover compute system is not confirmed", "sandbox_id", sandboxID, "error", err)
	}
	if err := resetRemoveAllFunc(dir); err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o700)
}
