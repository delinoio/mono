// SPDX-License-Identifier: FSL-1.1-ALv2

package claudefake

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"syscall"
	"testing"
)

type faultFile struct {
	*os.File
	writePrefix bool
	writeErr    error
	closeErr    error
	closeCalls  int
}

func (f *faultFile) WriteString(s string) (int, error) {
	if f.writePrefix {
		s = s[:len(s)/2]
	}
	n, err := f.File.WriteString(s)
	if err != nil {
		return n, err
	}
	return n, f.writeErr
}

func (f *faultFile) Close() error {
	f.closeCalls++
	if err := f.File.Close(); err != nil {
		return err
	}
	return f.closeErr
}

// fatalRecorder captures the fixture failure and stops the calling goroutine
// as testing.T.Fatal does.
type fatalRecorder struct {
	testing.TB
	message string
}

func (t *fatalRecorder) Fatalf(format string, args ...any) {
	t.message = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func TestSpawnWorkOrderFileFailure(t *testing.T) {
	const workOrder = "synthetic-work-order"
	for _, tc := range []struct {
		name        string
		writePrefix bool
		writeErr    error
		closeErr    error
		want        string
	}{
		{
			name:        "write error after prefix",
			writePrefix: true,
			writeErr:    &os.PathError{Op: "write", Path: workOrder, Err: syscall.ENOSPC},
			want:        "write temporary work-order file: " + syscall.ENOSPC.Error(),
		},
		{
			name:        "short write without error",
			writePrefix: true,
			want:        "write temporary work-order file: " + io.ErrShortWrite.Error(),
		},
		{
			name:     "close error after full write",
			closeErr: &os.PathError{Op: "close", Path: workOrder, Err: syscall.EIO},
			want:     "close temporary work-order file: " + syscall.EIO.Error(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := os.CreateTemp(t.TempDir(), "work-order-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = file.Close() })
			injected := &faultFile{
				File:        file,
				writePrefix: tc.writePrefix,
				writeErr:    tc.writeErr,
				closeErr:    tc.closeErr,
			}
			recorder := &fatalRecorder{TB: t}
			fake := New(recorder)
			fake.createWorkOrder = func() (workOrderFile, error) { return injected, nil }
			hookCalled := false
			fake.runHook = func(func(string) string, string, io.Writer) int {
				hookCalled = true
				return 0
			}
			p := &Proc{f: fake}
			done := make(chan struct{})
			go func() {
				defer close(done)
				p.Spawn(Spawn{WorkOrder: workOrder})
			}()
			<-done

			if recorder.message != tc.want {
				t.Errorf("fixture diagnostic = %q, want %q", recorder.message, tc.want)
			}
			if hookCalled {
				t.Error("hook ran after fixture setup failed")
			}
			if injected.closeCalls != 1 {
				t.Errorf("close calls = %d, want 1", injected.closeCalls)
			}
			checkWorkOrderRemoved(t, file.Name())
		})
	}
}

// SpawnErr returns the sanitized setup error instead of failing the test, so
// a worker goroutine can hand it to the test goroutine.
func TestSpawnErrReturnsWorkOrderFileFailure(t *testing.T) {
	const workOrder = "synthetic-work-order"
	for _, tc := range []struct {
		name        string
		createErr   error
		writePrefix bool
		writeErr    error
		closeErr    error
		want        string
	}{
		{
			name:      "create error",
			createErr: &os.PathError{Op: "open", Path: workOrder, Err: syscall.EACCES},
			want:      "create temporary work-order file: " + syscall.EACCES.Error(),
		},
		{
			name:        "write error after prefix",
			writePrefix: true,
			writeErr:    &os.PathError{Op: "write", Path: workOrder, Err: syscall.ENOSPC},
			want:        "write temporary work-order file: " + syscall.ENOSPC.Error(),
		},
		{
			name:        "short write without error",
			writePrefix: true,
			want:        "write temporary work-order file: " + io.ErrShortWrite.Error(),
		},
		{
			name:     "close error after full write",
			closeErr: &os.PathError{Op: "close", Path: workOrder, Err: syscall.EIO},
			want:     "close temporary work-order file: " + syscall.EIO.Error(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file, err := os.CreateTemp(t.TempDir(), "work-order-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = file.Close() })
			injected := &faultFile{File: file, writePrefix: tc.writePrefix, writeErr: tc.writeErr, closeErr: tc.closeErr}
			fake := New(t)
			fake.createWorkOrder = func() (workOrderFile, error) {
				if tc.createErr != nil {
					return nil, tc.createErr
				}
				return injected, nil
			}
			hookCalled := false
			fake.runHook = func(func(string) string, string, io.Writer) int {
				hookCalled = true
				return 0
			}
			code, stderr, err := (&Proc{f: fake}).SpawnErr(Spawn{WorkOrder: workOrder})
			if err == nil || err.Error() != tc.want {
				t.Errorf("SpawnErr error = %v, want %q", err, tc.want)
			}
			if code != 0 || stderr != "" {
				t.Errorf("SpawnErr result = %d, %q, want no result", code, stderr)
			}
			if hookCalled {
				t.Error("hook ran after fixture setup failed")
			}
			if tc.createErr == nil {
				if injected.closeCalls != 1 {
					t.Errorf("close calls = %d, want 1", injected.closeCalls)
				}
				checkWorkOrderRemoved(t, file.Name())
			}
		})
	}
}

func TestSpawnRemovesCompleteWorkOrder(t *testing.T) {
	const workOrder = "synthetic-work-order"
	fake := New(t)
	var path string
	fake.runHook = func(getenv func(string) string, _ string, _ io.Writer) int {
		path = getenv("CLAUDE_RUNNER_WORK_ORDER_FILE")
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != workOrder {
			t.Error("hook received an incomplete work order")
		}
		return 0
	}
	p := &Proc{f: fake}
	code, _ := p.Spawn(Spawn{WorkOrder: workOrder})
	if code != 0 || path == "" {
		t.Fatalf("spawn exited %d with work-order path %q", code, path)
	}
	checkWorkOrderRemoved(t, path)
}

func checkWorkOrderRemoved(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temporary work-order file still accessible: stat error = %v", err)
	}
}
