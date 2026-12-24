// SPDX-License-Identifier: Apache-2.0

// Package process starts and stops the programs of the agents.
package process

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/delinoio/mono/internal/procgroup"
)

// StopTimeout is the time that a program has to exit after its stdin closed.
const StopTimeout = 5 * time.Second

// drainTimeout is the time to read the remaining output after the program
// exited. A child of the program can keep the output open.
const drainTimeout = 2 * time.Second

// StopReason says why BYOA stopped a process. It is a stable log value.
type StopReason string

const (
	// StopIdle: nothing used the process for the idle time.
	StopIdle StopReason = "idle"
	// StopReplaced: a new process shows the current login or program.
	StopReplaced StopReason = "replaced"
	// StopFinished: the one task of the process ended.
	StopFinished StopReason = "finished"
	// StopCancelTimeout: the agent did not end a cancelled turn.
	StopCancelTimeout StopReason = "cancel_timeout"
	// StopFailed: the agent sent data that BYOA cannot use.
	StopFailed StopReason = "failed"
	// StopShutdown: byoa ends.
	StopShutdown StopReason = "shutdown"
)

// Options describes a program start.
type Options struct {
	Path string
	Args []string
	// Env is the complete environment.
	Env []string
	// Dir is the working directory. Empty uses the directory of byoa.
	Dir string
	// Logger receives the start and the stop. Nil logs nothing.
	Logger *slog.Logger
}

// Process is a running program with a JSON line protocol on its stdio.
type Process struct {
	Stdin  io.WriteCloser
	Stdout io.ReadCloser

	cmd      *exec.Cmd
	logger   *slog.Logger
	started  time.Time
	exited   chan struct{}
	mu       sync.Mutex
	reason   StopReason
	stopping bool
}

// Start starts a program in its own process group. Its stderr is discarded,
// because it can hold prompts and agent output.
func Start(options Options) (*Process, error) {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	cmd := exec.Command(options.Path, options.Args...)
	cmd.Env = options.Env
	cmd.Dir = options.Dir
	procgroup.Set(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	// StdoutPipe is not used: Wait closes that pipe, also when it still holds
	// data that nobody read.
	stdout, output, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	cmd.Stdout = output
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = output.Close()
		return nil, err
	}
	_ = output.Close()
	p := &Process{Stdin: stdin, Stdout: stdout, cmd: cmd, logger: logger, started: time.Now(), exited: make(chan struct{})}
	logger.Info("agent_process_started", "pid", cmd.Process.Pid)
	go p.wait()
	return p, nil
}

func (p *Process) wait() {
	_ = p.cmd.Wait()
	p.mu.Lock()
	reason := p.reason
	p.mu.Unlock()
	if reason == "" {
		reason = "exited"
	}
	p.logger.Info("agent_process_stopped",
		"pid", p.cmd.Process.Pid,
		"reason", string(reason),
		"exit_code", p.cmd.ProcessState.ExitCode(),
		"duration_ms", time.Since(p.started).Milliseconds())
	close(p.exited)
	time.AfterFunc(drainTimeout, func() { _ = p.Stdout.Close() })
}

// Exited is closed when the program exited.
func (p *Process) Exited() <-chan struct{} { return p.exited }

// Stop closes stdin, waits for the exit and kills the process group when the
// program does not exit in StopTimeout. It returns after the exit.
func (p *Process) Stop(reason StopReason) {
	p.mu.Lock()
	first := !p.stopping
	p.stopping = true
	if p.reason == "" {
		p.reason = reason
	}
	p.mu.Unlock()
	if first {
		_ = p.Stdin.Close()
	}
	timer := time.NewTimer(StopTimeout)
	defer timer.Stop()
	select {
	case <-p.exited:
	case <-timer.C:
		killTree(p.cmd.Process)
		<-p.exited
	}
}

// Output runs a program without input and returns at most limit bytes of its
// stdout. The end of ctx kills the program.
func Output(ctx context.Context, options Options, limit int) ([]byte, error) {
	cmd := exec.CommandContext(ctx, options.Path, options.Args...)
	cmd.Env = options.Env
	cmd.Dir = options.Dir
	procgroup.Set(cmd)
	cmd.Cancel = func() error {
		killTree(cmd.Process)
		return nil
	}
	cmd.WaitDelay = drainTimeout
	output := &limitedBuffer{limit: limit}
	cmd.Stdout = output
	err := cmd.Run()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return output.buffer.Bytes(), err
}

type limitedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (b *limitedBuffer) Write(data []byte) (int, error) {
	if rest := b.limit - b.buffer.Len(); rest > 0 {
		b.buffer.Write(data[:min(rest, len(data))])
	}
	return len(data), nil
}
