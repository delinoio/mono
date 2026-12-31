// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package guest

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// stalledRecordFS replaces one file operation of the timeout records with a
// call that blocks until release, and reports when it was entered and when it
// returned.
type stalledRecordFS struct {
	entered chan struct{}
	// returned is closed once a released call finished its file operation.
	returned chan struct{}
	release  func()
	once     sync.Once
}

func stallRecordFS(t *testing.T, ops *recordFS, which string) *stalledRecordFS {
	t.Helper()
	gate := make(chan struct{})
	s := &stalledRecordFS{
		entered:  make(chan struct{}),
		returned: make(chan struct{}),
		release:  sync.OnceFunc(func() { close(gate) }),
	}
	t.Cleanup(s.release)
	block := func() {
		s.once.Do(func() { close(s.entered) })
		<-gate
	}
	finished := sync.OnceFunc(func() { close(s.returned) })
	switch which {
	case "write":
		next := ops.write
		ops.write = func(path string, data []byte) error {
			defer finished()
			block()
			return next(path, data)
		}
	case "rename":
		next := ops.rename
		ops.rename = func(oldPath, newPath string) error {
			defer finished()
			block()
			return next(oldPath, newPath)
		}
	case "remove":
		next := ops.remove
		ops.remove = func(path string) error {
			defer finished()
			block()
			return next(path)
		}
	default:
		t.Fatalf("unknown file operation %q", which)
	}
	return s
}

func (s *stalledRecordFS) waitEntered(t *testing.T, what string) {
	t.Helper()
	select {
	case <-s.entered:
	case <-time.After(execFixtureBound):
		t.Fatalf("%s did not reach the stalled file operation", what)
	}
}

func (s *stalledRecordFS) waitReturned(t *testing.T, what string) {
	t.Helper()
	select {
	case <-s.returned:
	case <-time.After(execFixtureBound):
		t.Fatalf("the released %s did not return", what)
	}
}

const ignoreTermScript = `trap "" TERM; exec sleep 60`

// gatedExitScript ends once the file named by its first argument exists. The
// test creates it after the record reached the disk: a command that ends
// before the write retires the record unwritten, and no removal follows.
const gatedExitScript = `while [ ! -e "$1" ]; do sleep 0.02; done`

// A stalled record rename, unlink or write delays neither the timeout, nor its
// escalation, nor the terminal event of the command. Once the disk answers,
// the record is retired and no late write recreates it.
func TestExecTimeoutIsIndependentOfRecordFilesystem(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		stall    string
		script   string
		timeout  time.Duration
		timedOut bool
		// gated holds the command until the armed record exists on disk.
		gated bool
	}{
		{name: "rename of the fired timeout", stall: "rename", script: ignoreTermScript, timeout: 500 * time.Millisecond, timedOut: true},
		{name: "unlink after completion", stall: "remove", script: gatedExitScript, timeout: time.Minute, gated: true},
		{name: "write of the record", stall: "write", script: ignoreTermScript, timeout: 500 * time.Millisecond, timedOut: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, func(cfg *Config) { cfg.execKillGrace = 300 * time.Millisecond })
			stall := stallRecordFS(t, &h.srv.execs.records.fs, tc.stall)
			gate := filepath.Join(t.TempDir(), "gate")
			req := &ownsandv1.ExecRequest{
				SandboxId: testSandbox, ExecId: newID(t),
				Command: []string{"/bin/sh", "-c", tc.script, "sh", gate},
				Timeout: durationpb.New(tc.timeout),
			}
			collect := h.startExecWithin(req)
			if tc.gated {
				eventually(t, "the armed record", func() bool { return hasExecRecord(t, h.srv.cfg.StateDir, execPhaseArmed) })
				if err := os.WriteFile(gate, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.stall != "rename" {
				stall.waitEntered(t, tc.stall)
			}
			// The disk stays stalled until the terminal event arrived.
			evs := collect()
			exited := evs[len(evs)-1].GetExited()
			if exited == nil || exited.GetTimedOut() != tc.timedOut {
				t.Fatalf("terminal event = %v, want timed_out %v", evs[len(evs)-1], tc.timedOut)
			}
			if tc.timedOut && exited.GetSignal() == 0 {
				t.Fatalf("exited = %v, want the command killed by the escalation", exited)
			}
			if tc.stall == "rename" {
				stall.waitEntered(t, tc.stall)
			}
			stall.release()
			// The record directory is empty until a released write creates its
			// file, so an empty directory shows the retirement only after the
			// stalled operation returned.
			stall.waitReturned(t, tc.stall)
			eventually(t, "the record removal", func() bool { return len(execRecordNames(t, h.srv.cfg.StateDir)) == 0 })
			// A write that was in flight must not leave its file behind.
			time.Sleep(100 * time.Millisecond)
			if names := execRecordNames(t, h.srv.cfg.StateDir); len(names) != 0 {
				t.Fatalf("records after the retirement = %v, want none", names)
			}
		})
	}
}
