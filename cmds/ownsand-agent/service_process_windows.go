// SPDX-License-Identifier: FSL-1.1-ALv2

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// Assign the job during CreateProcess. AssignProcessToJobObject after
	// creation would leave a process outside the job if the launcher died.
	processAttributeJobList = 0x0002000d
	payloadStopTimeout      = 20 * time.Second
	// After Windows accepts the termination of the job, the payload normally
	// exits at once. The launcher waits this long to observe the exit before it
	// reports that the exit is unconfirmed, so a payload that cannot finish
	// (for example, blocked in uninterruptible I/O) cannot hold the service in
	// StopPending.
	payloadExitTimeout    = 10 * time.Second
	payloadWaitIntervalMS = 1000
)

var (
	kernel32              = windows.NewLazySystemDLL("kernel32.dll")
	attachPayloadConsole  = kernel32.NewProc("AttachConsole")
	freePayloadConsole    = kernel32.NewProc("FreeConsole")
	setConsoleCtrlHandler = kernel32.NewProc("SetConsoleCtrlHandler")

	ignorePayloadConsoleBreak = windows.NewCallback(func(event uint32) uintptr {
		if event == windows.CTRL_BREAK_EVENT {
			return 1
		}
		return 0
	})
)

type payloadProcessOps struct {
	start  func(context.Context, windows.Handle, string, []string, *os.File) (windows.ProcessInformation, error)
	wait   func(windows.Handle, <-chan struct{}) (uint32, error)
	signal func(uint32) error
	// exited reports, without waiting, whether the process already exited.
	exited      func(windows.Handle) (bool, error)
	freeConsole func()
	terminate   func(windows.Handle, uint32) error
	closeHandle func(windows.Handle) error
	stopTimeout time.Duration
	// exitTimeout bounds the wait for the payload to exit after the launcher
	// terminated its job successfully.
	exitTimeout time.Duration
}

func windowsPayloadProcessOps() payloadProcessOps {
	return payloadProcessOps{
		start:       startPayloadProcess,
		wait:        waitPayloadProcess,
		signal:      stopPayloadConsole,
		exited:      payloadProcessExited,
		freeConsole: func() { freePayloadConsole.Call() },
		terminate:   windows.TerminateJobObject,
		closeHandle: windows.CloseHandle,
		stopTimeout: payloadStopTimeout,
		exitTimeout: payloadExitTimeout,
	}
}

func runPayloadProcess(ctx context.Context, exe string, args []string, stderr *os.File) (int, error) {
	return runPayloadProcessWith(ctx, exe, args, stderr, windowsPayloadProcessOps())
}

func runPayloadProcessWith(ctx context.Context, exe string, args []string, stderr *os.File, ops payloadProcessOps) (int, error) {
	if ctx.Err() != nil {
		return exitOK, nil
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create the service payload job: %w", err)
	}
	closeJob := func() error {
		if job == 0 {
			return nil
		}
		err := ops.closeHandle(job)
		job = 0
		return err
	}
	defer closeJob()
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return 0, fmt.Errorf("set the service payload job limits: %w", err)
	}
	if ctx.Err() != nil {
		return exitOK, nil
	}
	child, err := ops.start(ctx, job, exe, args, stderr)
	if err != nil {
		if err == context.Canceled || err == context.DeadlineExceeded {
			return exitOK, nil
		}
		return 0, fmt.Errorf("launch the service payload: %w", err)
	}
	// The process exists inside the job. A service launcher reports Running
	// only from here, so that a failure to create the job or start the process
	// keeps the service StartPending. Contexts without a service handler ignore
	// this signal.
	signalServiceReady(ctx)
	defer ops.closeHandle(child.Process)
	defer ops.closeHandle(child.Thread)
	cancelWait := make(chan struct{})
	done := make(chan struct{})
	var code uint32
	var waitErr error
	go func() {
		defer close(done)
		code, waitErr = ops.wait(child.Process, cancelWait)
	}()
	select {
	case <-done:
		return int(code), waitErr
	case <-ctx.Done():
	}
	forceStop := func(stopErr error) (int, error) {
		if err := ops.terminate(job, 1); err != nil {
			stopErr = fmt.Errorf("%w: terminate the service payload job: %w", stopErr, err)
			// Kill-on-close gives Windows another way to stop the job. Join the
			// waiter even if closing the job does not make the payload exit.
			if err := closeJob(); err != nil {
				stopErr = fmt.Errorf("%w: close the service payload job: %w", stopErr, err)
			}
			close(cancelWait)
			<-done
			return 0, stopErr
		}
		timer := time.NewTimer(ops.exitTimeout)
		defer timer.Stop()
		select {
		case <-done:
			// The waiter also returns when the wait itself fails, before it saw
			// the process handle signal. That is no observed exit. A failed
			// read of the exit code of an exited process is one, and keeps its
			// meaning: the stop error alone.
			if waitErr != nil && !errors.As(waitErr, new(*payloadExitCodeError)) {
				stopErr = fmt.Errorf("%w: wait for the service payload exit: %w: the service payload exit was not confirmed after the job was terminated", stopErr, waitErr)
			}
		case <-timer.C:
			// Windows accepted the termination, but the exit is not observable.
			// Kill-on-close gives Windows another way to end the job. Release
			// the waiter and join it so the launcher can return.
			stopErr = fmt.Errorf("%w: the service payload exit was not confirmed within %s after the job was terminated", stopErr, ops.exitTimeout)
			if err := closeJob(); err != nil {
				stopErr = fmt.Errorf("%w: close the service payload job: %w", stopErr, err)
			}
			close(cancelWait)
			<-done
		}
		return 0, stopErr
	}

	// Keep the console handler registered while stopping the payload.
	defer ops.freeConsole()
	if err := ops.signal(child.ProcessId); err != nil {
		// The process can exit before AttachConsole. The waiter closes done
		// only after it observed the exit, so ask the process handle itself.
		// Terminate the job if the payload is still running.
		exited, exitedErr := ops.exited(child.Process)
		if !exited {
			select {
			case <-done:
			default:
				stopErr := fmt.Errorf("signal the service payload to stop: %w", err)
				if exitedErr != nil {
					stopErr = fmt.Errorf("%w: check the service payload exit: %w", stopErr, exitedErr)
				}
				return forceStop(stopErr)
			}
		}
		<-done
		return int(code), waitErr
	}
	timer := time.NewTimer(ops.stopTimeout)
	defer timer.Stop()
	select {
	case <-done:
		return int(code), waitErr
	case <-timer.C:
		return forceStop(fmt.Errorf("the service payload did not stop within %s", ops.stopTimeout))
	}
}

func payloadProcessExited(process windows.Handle) (bool, error) {
	state, err := windows.WaitForSingleObject(process, 0)
	if err != nil {
		return false, err
	}
	return state == windows.WAIT_OBJECT_0, nil
}

// payloadExitCodeError reports that the payload exited but its exit code could
// not be read. The exit was observed, unlike a failed wait.
type payloadExitCodeError struct{ err error }

func (e *payloadExitCodeError) Error() string {
	return fmt.Sprintf("read the service payload exit code: %v", e.err)
}

func (e *payloadExitCodeError) Unwrap() error { return e.err }

// waitPayloadProcess waits until the process exits and returns its exit code.
// A failure to read the exit code of an exited process is a payloadExitCodeError;
// any other error means that the wait did not observe the exit.
func waitPayloadProcess(process windows.Handle, cancel <-chan struct{}) (uint32, error) {
	for {
		select {
		case <-cancel:
			return 0, context.Canceled
		default:
		}
		// A bounded wait lets the launcher cancel and join this waiter even
		// if the process is still running and Windows rejected termination.
		state, err := windows.WaitForSingleObject(process, payloadWaitIntervalMS)
		if err != nil {
			return 0, err
		}
		switch state {
		case windows.WAIT_OBJECT_0:
			var code uint32
			if err := windows.GetExitCodeProcess(process, &code); err != nil {
				return code, &payloadExitCodeError{err: err}
			}
			return code, nil
		case uint32(windows.WAIT_TIMEOUT):
			continue
		default:
			return 0, fmt.Errorf("unexpected service payload wait status: %#x", state)
		}
	}
}

func startPayloadProcess(ctx context.Context, job windows.Handle, exe string, args []string, stderr *os.File) (windows.ProcessInformation, error) {
	var child windows.ProcessInformation
	app, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return child, err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		return child, err
	}

	attr, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return child, err
	}
	defer attr.Delete()
	if err := attr.Update(processAttributeJobList, unsafe.Pointer(&job), unsafe.Sizeof(job)); err != nil {
		return child, err
	}
	null, err := os.OpenFile("NUL", os.O_RDWR, 0)
	if err != nil {
		return child, err
	}
	defer null.Close()
	// The SCM process has no standard streams. Give the child the log
	// that the service opened, using NUL if the log could not be opened.
	if stderr == nil {
		stderr = null
	}
	var handles [2]windows.Handle
	for i, f := range []*os.File{null, stderr} {
		current := windows.CurrentProcess()
		if err := windows.DuplicateHandle(current, windows.Handle(f.Fd()), current, &handles[i], 0, true, windows.DUPLICATE_SAME_ACCESS); err != nil {
			return child, err
		}
		defer windows.CloseHandle(handles[i])
	}
	if err := attr.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), unsafe.Sizeof(handles)); err != nil {
		return child, err
	}
	startup := windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Flags: windows.STARTF_USESTDHANDLES | windows.STARTF_USESHOWWINDOW, ShowWindow: windows.SW_HIDE,
			StdInput: handles[0], StdOutput: handles[0], StdErr: handles[1],
		},
		ProcThreadAttributeList: attr.List(),
	}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	if err := ctx.Err(); err != nil {
		return child, err
	}
	err = windows.CreateProcess(app, line, nil, nil, true, windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_NEW_CONSOLE,
		nil, nil, &startup.StartupInfo, &child)
	runtime.KeepAlive(stderr)
	return child, err
}

// The payload uses the interactive run command. A private console lets a stop request
// deliver the same interrupt that the foreground command handles.
func stopPayloadConsole(pid uint32) error {
	// AttachConsole fails if the launcher already has a console.
	freePayloadConsole.Call()
	if ok, _, err := attachPayloadConsole.Call(uintptr(pid)); ok == 0 {
		return err
	}
	// Windows propagates the setting that ignores Ctrl+C to child processes.
	// Ctrl+Break still reaches the payload's interrupt handler. The event also
	// reaches the launcher while it is attached, so consume it here.
	if ok, _, err := setConsoleCtrlHandler.Call(ignorePayloadConsoleBreak, 1); ok == 0 {
		return err
	}
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, 0)
}
